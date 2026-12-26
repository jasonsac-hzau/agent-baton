# Baton

把 WorkBuddy、dsh、CaDt-DataLens 三个工具的活动，收进一个桌面控制台；工作区可选、可以并行看；
发消息走「复制 → 切窗口 → Ctrl+V」，不接管执行。

**单进程、单文件**：`baton.exe` 自带前端与数据服务，双击即开，不需要装 Node / Python / Rust。

## 当前状态

| 能力 | 状态 |
| --- | --- |
| 读三工具会话（workbuddy / dsh / datalens） | ✅ Go 版已与 Node 基准逐字段对拍一致 |
| 工作区：自动发现、纳管、切换、多工作区并行 | ✅ |
| 聊天界面：好友列表 / 群聊 / 定位轨 / `since` 增量 | ✅ 稳态增量 ≈ 450 B / 8 ms |
| 界面：侧栏（文件树 / 消息传递 / 功能模块 / 工作区与会话）+ 消息互动区 + 右侧文件面板 | ✅ ChatGPT 风格新布局（`.ts` 源码 → `tsc`） |
| 本软件 Harness 工作区与会话 | ✅ 本地持久化 `~/.baton/harness/sessions/`，`/harness/sessions*` |
| 桌面端 Harness 事件流 | ✅ 本地 loopback WebSocket（随机 token + Host/Origin 校验，按 `since` 重连续传）；浏览器 serve 仍走 SSE |
| Harness 过程流 | ✅ 思考过程、工具调用、模型正在响应占位与结论全部推送渲染；结论前过程流默认展开、可手动折叠 |
| 外部工作区 | ✅ 按 Harness 分类，`/external/workspaces` 提供工作区→会话摘要 |
| 时间线 / 轮次 | 前端不单列页面（信息在群聊中体现）；后端 `/timeline` `/turns` 保留 |
| 文件读写（含 `ifMtime` 冲突检测） | ✅ |
| 窗口聚焦：双击好友把目标工具切到前台 | ✅ 原生 Win32（原 Python 插件已退役） |
| 发送 | ⚠️ 仅剪贴板（目标应用丢弃一切合成输入，见 ADR-016/030） |
| 跨智能体投递（ACP / dsh Web） | ⏸ 代码保留在 `experiments/node-legacy`，默认关闭 |
| 桌面壳：托盘、`Ctrl+Shift+B`、关窗隐藏、单实例 | ✅ Wails v3 |

## 环境要求

- **跑**：Windows 10/11 + WebView2 运行时（Win11 自带）
- **构建前端资源**：Node.js 22.5+
- **构建二进制**：Go 1.26+

## 快速开始

```bash
npm install
npm run build:desktop        # tsc 产出前端 + 复制资源 + Go 编译 → dist/baton.exe（≈14 MB）
./dist/baton.exe             # 双击等价：开窗口、托盘常驻
```

开发：前端是 `.ts` 源码（`apps/ui/js`），`tsc` 产出到 `apps/ui/dist`，改完由 watch 自动重编：

```bash
npm run watch:ui             # 另开一个终端持续编译前端（tsc -w → apps/ui/dist）
# 后端：在 apps/desktop-go 模块里跑 serve，--ui-dir 指向 tsc 产物
go run -C apps/desktop-go ./cmd/baton serve --port 7788 --ui-dir ../ui/dist
# 或直接用已构建的二进制
./dist/baton.exe serve --port 7788 --ui-dir apps/ui/dist

# 启动输出形如
#   BATON_READY port=7788
#   地址：http://127.0.0.1:7788/?token=xxxxxxxx
```

## 命令

| 命令 | 作用 |
| --- | --- |
| `baton.exe` | 无参数 = 桌面模式（窗口 + 托盘） |
| `baton.exe serve [--port 0] [--root <目录>] [--ui-dir <目录>]` | 只起服务，浏览器访问 |
| `baton.exe --help` | 用法 |

> 成品用 `-H windowsgui` 链接（双击不弹黑框），CLI 模式会自动 `AttachConsole`
> 接回调用它的终端。

## 开发

```bash
npm run check         # 前端 tsc 产出 + 编辑器断言（138）
npm run verify:go     # go vet + go test（32 项，含 golden 对拍）
npm run verify        # 含 Node 遗留测试（171，仅 golden 对照用）
npm run golden        # 用合成 fixture 重新导出 testdata/golden/
```

数据与风险边界：

- 只读三个工具的会话文件，**不上传、不调用模型**
- 发送只有剪贴板一条路径，**零跨进程投递**
- 本地状态：`~/.baton/workspaces.json`（工作区注册表）+ `.baton/`、`.cadt/`（均不入库）

## 目录

```
apps/ui/                 前端（TypeScript 源码 → tsc 产出到 dist/，不打包）
apps/desktop-go/         Go 后端 + Wails v3 壳
  internal/{server,adapters,domain,workspace,winfocus,assets,wire,shared}
  cmd/baton/             入口（桌面模式 / CLI）
experiments/node-legacy/ 已退役的 Node 版：golden 生成器 + ACP 参考实现
testdata/                合成会话 fixture 与 golden 快照
docs/                    文档（唯一事实来源，从 docs/README.md 开始）
prototype/               早期静态原型，视觉基准
```

## 文档入口

从 [`docs/README.md`](docs/README.md) 看文档地图。关键几份：

- [`docs/01-plan/PROJECT-PLAN.md`](docs/01-plan/PROJECT-PLAN.md) — 定位、已定决策、语言分工
- [`docs/10-architecture/ARCHITECTURE.md`](docs/10-architecture/ARCHITECTURE.md) — 单进程架构、数据流
- [`docs/20-spec/API.md`](docs/20-spec/API.md) — 21 个方法-路由对（含 `since` 增量契约、Harness 会话与外部工作区摘要）
- [`docs/40-decisions/DECISIONS.md`](docs/40-decisions/DECISIONS.md) — 30 条 ADR，含已否决方案
- [`docs/50-design/EDITOR-CORE.md`](docs/50-design/EDITOR-CORE.md) — 编辑器内核（P0–P10 全部完成）
