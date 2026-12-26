# Baton 架构（单进程：Go + WebView2）

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-001 |
| 版本 | **V3.4**（单进程架构 + Harness agent 运行时 + 多来源模型配置 + 桌面端本地 WebSocket 事件流） |
| 状态 | 生效 |
| 最后更新 | 2026-12-23 |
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
│  │        harness/sessions（~/.baton/harness/*.json）  │  │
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

桌面模式另有 Harness 事件流：`desktop_windows.go` 启动 `server.StartHarnessStream(svc)`，只绑定
`127.0.0.1:0` 的本地 WebSocket 服务（见 §9.1 / ADR-046），通过 `OnShutdown` 与 `defer` 关闭；
Wails bindings、静态资源与 `/api/v1/harness/*` 同源 HTTP 不经过该端口。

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

**外部工作区与会话摘要**：`GET /api/v1/external/workspaces?harness=` 在工作区发现（注册表 ∪
`workspace.Discover()`）之上，按 harness 列出工作区及最近会话摘要（标题/更新时间）；
适配器补 `ListSessions` / 标题提取，服务层按 `path+mtime+size` 缓存摘要，单工作区最多 50 条（ADR-034）。

**本软件 Harness 会话**：`GET/POST /api/v1/harness/sessions` 与 `/harness/sessions/messages`
读写 `~/.baton/harness/sessions/<id>.json`（原子写）；会话按工作区分组，跨工作区点击会话走
`POST /workspaces/active` 切换后再读消息与文件树（ADR-033）。

**前端不单列时间线/轮次页面**：其信息在「消息传递 · 群聊」中体现；`/timeline`、`/turns` 接口保留。

## 5 写入路径

**只剩剪贴板**（ADR-030）：

1. 输入框发送 → `navigator.clipboard.writeText`。
2. 双击左侧好友 → `POST /api/v1/focus` → Go 原生 Win32 把目标窗口切到前台（失败则闪任务栏）。
3. 用户 Ctrl+V。

目标应用丢弃合成输入的实测结论见 ADR-016。ACP / dsh Web 两条投递通道的代码保留在
`experiments/node-legacy`（默认关闭，`BATON_ENABLE_ACP=1` 才启用），作为将来编排层的参考实现。

本软件 Harness 会话页的发送同样只复制剪贴板：`POST /api/v1/harness/sessions/messages` 只把用户
消息写入本地会话文件（用于界面展示与持久化），不调用模型、不生成助手回复。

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

## 9 Harness agent 运行时（V3.2，2026-12-21）

本软件 Harness 在单进程内新增 agent 运行时（`internal/agent/*`），由 `server.Service.Agent`（`*loop.Runner`）持有：

| 包 | 职责 |
| --- | --- |
| `agent/event` | append-only JSONL 事件日志（`<sessionId>.events.jsonl`）、schema 校验、用量汇总 |
| `agent/provider` | ModelProvider 抽象 + OpenAI-compatible `/chat/completions` 流式实现（重试/错误分类/usage） |
| `agent/context` | L0–L7 分层装配（AGENTS.md 层级 + override、记忆 pin/索引/selector、技能目录、动态状态、历史派生）与 token 估算 |
| `agent/loop` | Turn/Step 状态机、输入队列（followup/steer/inject）、取消、预算、压缩钩子、订阅广播、审批事件、Explore 子代理调度 |
| `agent/tool` / `agent/tools` | 工具 schema 校验、规范化输出/错误、截断+spill、并行调度；13 个工具（10 首版 + skill/memory_recall/explore） |
| `agent/compact` | 微压缩/剪枝、摘要检查点（epoch）、溢出阶梯（prune→summary→trim→fresh reset→fail）、熔断 |
| `agent/policy` / `agent/sandbox` | 权限模式、exec policy（可执行文件身份 + argv 前缀 + 项目只收紧）、审批 broker、沙箱路径检查与提权重试 |
| `agent/memory` / `agent/skills` / `agent/subagent` | 记忆加载/选择/召回、技能目录/按需加载、只读 Explore |
| `agent/eval` + `testdata/agent/eval/tasks.json` | 20 个评估任务 schema（离线校验；真实 provider 评测待跑） |

数据流：前端 `harness-agent.ts` 调用 `POST /harness/sessions/run` 启动 turn → loop 写入事件日志、调用 provider、按 Gate 执行工具并广播事件 → 浏览器端通过 `GET /harness/sessions/events?follow=1`（SSE，失败降级 `since` 轮询），桌面端通过本地 loopback WebSocket（`/api/v1/harness/events/ws`，`subscribe{sessionId,since}` + 事件重放，ADR-046）接收事件并渲染流式文本/工具卡片/审批/状态；旧会话投影继续写回 `<id>.json` 供列表与旧接口使用。桌面端：旧会话/消息接口走 Wails bindings，新 agent 接口由 `NewAssetHandler` 同源 HTTP 分发（无 token，与 `/fs/*` 同级信任边界）；浏览器（`baton serve`）全部走 Bearer 鉴权 HTTP；桌面本地事件流为独立 loopback 端口 + 随机 token（经 WebSocket subprotocol 传递）。

模型配置：`BATON_HARNESS_MODEL`、`BATON_HARNESS_BASE_URL`、`BATON_HARNESS_API_KEY`（本地 base URL 可免 key），未配置时 `/run` 返回 400 并提示；`BATON_HARNESS_MODE` 可设默认权限模式（默认 `guarded`）。

### 9.1 多来源模型配置与账户信息（V3.5，2026-12-22 Codex 风格分层 + 模型发现）

- `internal/agent/providers.Manager` 管理 14 个内置预设（新增 `opencode-go`：`https://opencode.ai/zen/go/v1`，支持 OpenAI-compatible/Anthropic 与 `/usage` 订阅额度）+ 自定义提供商：传输/模型配置写入 `~/.baton/harness/providers.json` v2（`envKey/envKeyInstructions/headers/envHeaders/timeoutMs/modelMeta`，0600，不含明文 key）；本地 API Key 独立写入 `~/.baton/harness/auth.json`（v1，0600，原子写）；旧版 `providers.json` 的 `apiKey` 读取兼容并在下一次更新迁移。
- 凭据优先级：`auth.json` 保存（`keySource=settings`）> 显式 `envKey`（替代预设环境变量列表）> 预设环境变量（`OPENAI_API_KEY`/`ANTHROPIC_API_KEY`/`DEEPSEEK_API_KEY`/`OPENCODE_API_KEY` 等）> 外部 CLI 配置（`~/.codex/auth.json`、`~/.claude/settings.json`）；HTTP 仅返回脱敏 `keyMasked/keySource/credentialSaved`。
- `Provider` 路由：OpenAI-compatible（`provider.OpenAI`）与 Anthropic Messages（`provider.Anthropic`），支持每提供商静态/环境请求头、超时与 OpenCode Go 会话头；`/harness/sessions/run` 接受 `provider`/`model`，loop 在 turn 启动时按模型目录解析并固化 `contextWindow/maxOutputTokens`（用于可用窗口、压缩阈值与请求 `max_tokens`），运行中改配置只影响后续 turn。
- 模型目录与发现：`ProviderState.modelCatalog` 由 `models` + `modelMeta` 覆盖生成；`POST /harness/config/discover` 用候选配置/Key 请求 provider `/models`，过滤非聊天类型、返回 `ModelInfo`（含 contextWindow/maxOutputTokens）并完成连通测试；`ModelLimitsProvider` 让 loop 无需依赖具体 provider 包。
- 新接口 `GET/PUT /harness/config`（`credential` 块独立；兼容旧 `provider.apiKey/clearKey`）、`POST /harness/config/discover`、`GET /harness/account`（API key 余额；订阅计划返回 `subscription.quotas` 各窗口剩余/重置时间；OpenCode Go 来自 `/usage`，x-codex 来自响应头）。
- 前端：设置改为模态弹窗（`dropdown.ts` 统一原生 select 升级与自定义多选；左侧「模型与提供商」+ 通用分组，右侧详情，×/遮罩/Esc 关闭）；模型输入框自动检测模型目录、多选启用、当前模型下拉、连通测试；移除顶部标题栏（Wails 窗口改为 frameless，使用顶部拖拽条与侧栏头部拖动），输入区底部右侧依次为「余额/订阅已用额度 pill → 上下文回环 → 模型选择」+ 发送，最底部显示 `tok/s`。
- 新会话草稿页（ADR-044/045）：左下模块标题简化为「工作区」（直接列 Baton Harness 工作区及其会话），`+` 进入 ZCode 风格草稿页：居中问候 + 输入框，左下工作区选择 chip（搜索弹层 + 选择本地文件夹），右侧模型选择器；草稿态隐藏上下文回环/余额/速率，工作区选择跟随文件树，发送时创建 Harness 会话并以所选模型启动首轮。常用模型按 `localStorage` 运行次数排序并默认选中，可在菜单中改选任意已启用模型。
- 工作区分离（ADR-045）：Harness 拥有独立工作区注册表 `~/.baton/harness/workspaces.json` 与接口 `GET/POST /harness/workspaces`、`POST /harness/workspaces/pick`；选择任意本地文件夹即可建立/切换 Harness 工作区，无需外部工作区纳管；外部工作区模块继续只使用 `~/.baton/workspaces.json`，纳管/切换不影响 Harness 工作区、会话与侧栏列表。桌面壳注入原生文件夹选择器（Wails `Dialog.OpenFile`）。
- 事件传输修正（ADR-045/046）：Wails v3.1 Windows WebView 的 AssetHandler 将响应缓冲到 `Finish`（无可用 Flush），`follow=1` SSE 在桌面端永远无法增量到达；桌面端在 Wails 壳内启动本地 loopback WebSocket 服务（`server.StartHarnessStream`，只监听 `127.0.0.1:0`），通过同源 `GET /harness/stream-info` 把 `ws://127.0.0.1:<port>/api/v1/harness/events/ws` 与随机 token 交给前端；handshake 校验 token（`baton.token.<hex>` subprotocol）+ Host + Origin 白名单。前端发送 `subscribe{sessionId,since}`，服务端先订阅 `Runner.Subscribe` 再重放 `events.jsonl` 中 `seq > since` 的事件并推送实时事件；断线/异常后前端带最新 `since` 重连重放，队列溢出断开以保证有界背压；浏览器 `baton serve` 仍走 SSE；`ask_user` 工具消息直接渲染为可见的 Harness 提问消息。

### 9.2 记忆写入、提取与 dream（2026-12-22）

- `internal/agent/memory` 新增 `store.go`（SaveEntry 原子写/密钥拦截/去重/AGENTS 去重/上限/索引）、`extract.go`（规则+可选 LLM 提取、`memory_save` 工具、ProcessTurn）、`dream.go`（确定性合并/过期/跨作用域去重/上限/索引重建 + 可选模型提案 `LLMDreamProposer` + `MaybeDream` 间隔节流）。
- loop 在 turn 完成且用户消息命中长期记忆提示词时异步执行提取与自动 dream，发 `memory.saved` / `memory.dreamed`；新增 `Runner.WaitBackground()`。
- 新接口 `POST /harness/memory/dream`（可选 useModel）；`memory_save` 工具按非只读工具走 plan/guarded/yolo 策略。
