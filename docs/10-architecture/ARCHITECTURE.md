# Baton 架构（单进程：Go + WebView2）

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-001 |
| 版本 | **V3.0**（单进程架构，取代 V2.0 三进程） |
| 状态 | 生效 |
| 最后更新 | 2026-12-14 |
| 依赖文档 | `../01-plan/PROJECT-PLAN.md`、`../20-spec/API.md`、`../40-decisions/DECISIONS.md` |

> V2.0 描述的是「Tauri 壳 + Node sidecar + 适配器插件」三进程模型。ADR-029 之后
> 后端与壳合并为一个 Go 进程，适配器变成同进程的包，插件协议随 UIA 写入一起退役。
> V1/V2 的内容已作废，只在 git 历史里。

## 1 设计目标

| 目标 | 技术含义 |
| --- | --- |
| 统一读 | 三工具会话产物读进一处，按工作区投影成消息 / 时间线 / 轮次 |
| 不接管执行逻辑 | 不决定 agent 怎么做，只展示与传话 |
| 单文件分发 | 一个 exe 自带前端与数据服务，用户侧零运行时前置 |
| 默认安全 | 只监听回环、Host 白名单、Bearer 常量时间比较、路径双重沙箱 |
| 可降级 | 发送只剩剪贴板一条路径，永不依赖合成输入（ADR-016/030） |

## 2 进程模型

```
┌──────────────────────────────────────────────────────────┐
│ baton.exe（Go，Wails v3）                                 │
│                                                          │
│  ┌────────────────────────┐   ┌───────────────────────┐  │
│  │ net/http（127.0.0.1:N） │   │ Wails 壳               │  │
│  │  /            前端资源  │◀──│  窗口 URL = 服务地址   │  │
│  │  /api/v1/*    数据面    │   │  托盘 / 全局快捷键      │  │
│  └───────────┬────────────┘   │  单实例 / 关窗隐藏      │  │
│              │                └───────────────────────┘  │
│  ┌───────────▼────────────────────────────────────────┐  │
│  │ 读取层  adapters/{workbuddy,dsh,datalens}           │  │
│  │ 投影层  domain/{messages,timeline,turns,route}      │  │
│  │ 状态层  workspace/{registry,discover,markers}       │  │
│  │ 文件层  server/fs（沙箱 + ifMtime）                  │  │
│  │ 系统层  winfocus（EnumWindows / SetForegroundWindow）│  │
│  └────────────────────────────────────────────────────┘  │
└──────────────────────────────────────────────────────────┘
                        ▲
                        │ 同一 origin，相对路径 fetch
                  ┌─────┴──────┐
                  │  WebView2  │  前端：原生 ESM + JSDoc 类型（checkJs）
                  └────────────┘
```

三条铁律：

1. **界面只通过 HTTP 访问数据**，不直接读文件系统；同源因此不需要 CORS，也不解析 token。
2. **适配器只做「读输出」**，不写库、不调模型。
3. **主进程是唯一状态持有者**；重启后一切可从会话产物重建（注册表是唯一持久状态）。

## 3 启动顺序

1. `net.Listen("tcp", "127.0.0.1:0")` → 系统分配端口；`crypto/rand` 生成 32 字节 token。
2. 起 HTTP 服务：`/health` 免鉴权（壳判断就绪），`/api/*` 校验 Bearer + Host，其余走前端资源。
3. `application.New` 建 Wails 应用 → 建窗口，URL = `http://127.0.0.1:<port>/?token=…`。
4. 托盘、`Ctrl+Shift+B`、单实例注册；关窗拦截为隐藏。
5. 退出：托盘「退出」置位 → `app.Quit()` → `OnShutdown` 关服务。

**关窗隐藏的落地方式（实测踩过）**：不能在 `WindowClosing` 事件里 `Cancel() + Hide()` ——
Wails v3 的窗口会进入「已请求关闭」状态，之后 `Show()` 不生效（`IsVisible()` 恒 false），
表现是「关到托盘后快捷键和重复启动都拉不回来」。正确做法是在
`WindowsOptions.WndProcInterceptor` 里吞掉 `WM_CLOSE`（异步 `Hide()` 后 `return 0, true`），
再用一个显式的 `hidden` 标志驱动 托盘 / 快捷键 / 重复启动 三个入口的 toggle。

**为什么不固定端口、不硬编码 token**：V1/V2 的 Tauri 壳把窗口 URL 写进配置，被迫固定
`7788` 与写死的 token（ADR-024/025 的补救都由此而来）。先起服务再建窗口就没有这个约束。

## 4 数据流（读）

```
会话文件 ──► adapter 解析 ──► domain 纯函数投影 ──► JSON
            （增量游标）      （消息/时间线/轮次）
```

| 工具 | 产物 | 解析要点 |
| --- | --- | --- |
| WorkBuddy | `~/.workbuddy/projects/<enc>/<session>.jsonl` | 按字节游标增量；用户消息里的 `system-reminder` 等注入块剥掉 |
| dsh | `~/.dsh/sessions/<enc>/<session>/session.v4.jsonl.zstd` | **多帧 zstd**：按 magic 拆帧逐帧解；末帧未写完（error 或 0 字节）不推进游标 |
| CaDt-DataLens | `%APPDATA%\CandySweet\CaDt-DataLens\ai-sessions\…` | `msg` 三类角色；`header/truncate/tool/approval` 等结构记录丢弃 |

三者都做进程内缓存（最多 4 个文件，按 mtime+size 失效），未变化时零解析；
`/messages?since=` 稳态 ≈ 450 B / 8 ms。

**保真手段**：`scripts/dump-golden.mjs` 用合成 fixture（`testdata/sessions/`）生成
10 个端点的 golden 快照（时间戳/路径/游标/mtime 归一），Go 侧 `golden_test.go` 逐字段对拍。

## 5 写入路径

**只剩剪贴板**（ADR-030）：

1. 输入框发送 → `navigator.clipboard.writeText`。
2. 双击左侧好友 → `POST /api/v1/focus` → Go 原生 Win32 把目标窗口切到前台（失败则闪任务栏）。
3. 用户 Ctrl+V。

目标应用丢弃合成输入的实测结论见 ADR-016。ACP / dsh Web 两条投递通道的代码保留在
`experiments/node-legacy`（默认关闭，`BATON_ENABLE_ACP=1` 才启用），作为将来编排层的参考实现。

## 6 文件面与安全边界

| 边界 | 做法 |
| --- | --- |
| 路径逃逸 | 字面 `resolve` + `realpath` 双重校验；目标不存在时校验父目录；越界 403 |
| DNS rebinding | `Host` 必须是 `127.0.0.1:<port>` / `localhost:<port>`，否则 403 |
| 鉴权 | `Authorization: Bearer <token>`，常量时间比较；`/health` 例外 |
| 静默覆盖 | 已存在文件写入必须带 `ifMtime`（缺失也 409），容差 ±1ms，409 带回磁盘当前内容 |
| 体积 | 读 2 MB / 写 4 MB / 二进制回流 32 MB，超限显式报错 |
| SVG 注入 | `/fs/raw` 带 `nosniff` + `CSP: default-src 'none'` |

## 7 依赖与构建

| 依赖 | 用途 | 备注 |
| --- | --- | --- |
| `github.com/wailsapp/wails/v3` | 壳：窗口/托盘/快捷键/单实例 | v3.1.0 |
| `github.com/klauspost/compress/zstd` | dsh 多帧解压 | 纯 Go |
| `golang.org/x/sys/windows` | 窗口枚举与前台化 | 纯 Go |

前端是 **`.ts` 源码**（`apps/ui/js/**/*.ts`），由 `tsc -p tsconfig.ui.json` 逐文件产出 ESM 到
`apps/ui/dist/`（不打包）。`npm run build:desktop` = `npm run assets`（tsc → 拷
index.html/style.css/vendor 进 dist → 整份 dist 复制到 `apps/desktop-go/internal/assets/ui`，
gitignore）+ `go build -tags assets`。不带 tag 的 `go build` 走桩实现（页面提示「前端未打包」），
保证干净克隆可直接编译。开发时 `npm run watch:ui` 配 `BATON_UI_DIR=apps/ui/dist`。
详见 ADR-031。

## 8 与 V2 文档的关系

| V2 内容 | 处置 |
| --- | --- |
| 三进程 / sidecar 生命周期 / 父进程看护 | 作废（单进程后不存在） |
| 适配器插件协议（stdio JSON Lines） | 作废；`ADAPTER-PROTOCOL.md` 仅历史参考 |
| SQLite Board / 事实层 | 作废（控制台从未使用，ADR-029 删除） |
| 读取层字段映射（`EVENT-MODEL.md`） | **继续有效**，Go 侧逐条移植 |
| 工作区三级判定（`WORKSPACE.md`） | **继续有效** |
