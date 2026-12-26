# Baton 架构决策记录

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-004 |
| 版本 | V0.1 |
| 状态 | 生效 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../README.md`、`../10-architecture/` 下全部文档 |

本文件只追加，不修改历史条目。推翻某条决策时，新增一条并标注 `supersedes: ADR-00X`，旧条目状态改为「已废弃」。

状态取值：`已采纳` / `已废弃` / `已取代`。

## ADR-001 Board 是唯一写入口

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD §5.2、DATA-MODEL §6 |

**背景**：事实有两份载体——SQLite 的 Board 与可进 git 的 Artifact。两份都可写会产生双写冲突，且无法判断哪份更新。

**决策**：Board 是唯一写入口，Artifact 永远由 Board 单向派生。禁止编辑 Artifact 后反向覆盖 Board。

**后果**：正面——不存在合并冲突，审计链完整，任意时刻可由 Board 重建 Artifact。负面——手工修 Artifact 的改动会被下次派生覆盖，用户需要学习「改 Board 而不是改文件」。

**替代方案**：双向同步（否决，冲突解决成本高且无可靠依据）；只保留 Artifact 不要 Board（否决，无法做去重、状态机与增量采集）。

## ADR-002 采集只产候选，不直接入账

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD FR-C06、ARCHITECTURE §4.2 |

**背景**：规则从会话里提炼的事实准确率有限，直接入账会污染注入集，而注入集直接影响 agent 的行为。

**决策**：采集产出 `pending` 状态候选，必须经确认才转 `active` 并参与注入。

**后果**：正面——错误事实不会自动扩散，用户保留最终裁决权。负面——增加一次人工确认成本，这直接违背「零维护」的理想，长期需要靠提高采集准确率来降低确认负担。

**替代方案**：全自动入账（否决，一次错误会被反复注入）；按 confidence 自动放行高置信项（暂缓，M2 用真实数据评估阈值后再定）。

## ADR-003 冲突不自动合并

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD FR-G01、DATA-MODEL §4 |

**背景**：同一 `key` 出现不同 `value` 时，自动取「最新」或「置信度高」都可能选错——项目约束的变更往往需要人确认。

**决策**：标 `conflicted`，从注入集移除，等待 `resolve` 裁决。裁决支持 keep / replace / both。

**后果**：正面——不会带着矛盾事实去执行；冲突本身成为有价值的信息。负面——冲突未裁决期间该约束失效，agent 可能违背它。

**替代方案**：last-write-wins（否决，静默丢失信息）；取并集都注入（否决，自相矛盾会误导 agent）。

## ADR-004 注入走托管区块

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD FR-C04、API §4.1 |

**背景**：注入目标是工具已使用的配置文件（`CLAUDE.md`、`AGENTS.md`、记忆文件），用户在这些文件里有手写内容。

**决策**：只改写带起止标记的区块，区块外一个字节都不动；相同输入产生字节级一致的输出。

**后果**：正面——可与手写内容共存，重复注入不产生重复段落。负面——需要工具侧支持标记语法（Markdown 注释），部分工具若不保留注释则失效。

**替代方案**：整文件接管（否决，会覆盖用户内容）；独立文件 + 工具侧 include（否决，多数工具不支持）。

## ADR-005 保留 Board + Artifact 双载体

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD §5.1 |

**背景**：有人会问「为什么不用一个文件搞定」。

**决策**：Board 承担可变状态与审计（SQLite，不进 git），Artifact 承担可读与可提交（YAML + Markdown，进 git）。

**后果**：正面——查询、去重、状态机需要数据库能力；code review、离线阅读需要纯文本。负面——多一份存储，需要派生步骤与一致性校验（`baton verify`）。

**替代方案**：全部用 YAML（否决，无事务、并发写会损坏、查询靠全量加载）；全部用 SQLite（否决，二进制文件无法进 git 评审）。

## ADR-006 桌面端用 Tauri，透镜为屏幕侧挂窗

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | `../50-design/FRONTEND.md` §3.3 |

**背景**：原设想把窄栏嵌进 WorkBuddy / dsh 的界面内部。Tauri 开的是操作系统级窗口，无法嵌入其他进程的 UI。

**决策**：改用屏幕右缘侧挂窗——无边框、置顶、可折叠，视觉上贴着工具。作用域跟随从「读宿主当前文件」降级为「按项目根过滤」。

**后果**：正面——三平台行为一致，实现可控。负面——不是真正的内嵌，视觉上有独立边框；Linux 下 `always_on_top` 可能不稳定，需降级处理。

**替代方案**：宿主 webview 扩展点（否决，三个工具均未提供）；UI 自动化吸附（否决，脆弱且抢焦点）。

## ADR-007 不做 agent 启动器，不做内嵌终端

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | PRD §3.1/§3.2、`../50-design/FRONTEND.md` §3.5 |

**背景**：用户提出在 Baton 里加输入框，把内容发进正在运行的 agent。要做到「输入即送达」，只能由 Baton 启动并持有 agent 进程（`baton run`），或做 UI 自动化注入。

**决策**：输入框止步于「草稿 + 剪贴板桥」。Baton 不 spawn agent 进程，不持有其 stdin，不做内嵌终端。

**理由**（三条，任一条都足以否决）：

1. **定位**：一旦 Baton 启动 agent，它就从「事实层」变成「多 agent 启动器」，PRD §3.1 的核心命题失效，与 tmux、Claude Code 原生 CLI 直接竞争，差异化消失。
2. **形态**：agent 输出是 TUI（光标定位、整屏重绘），塞进 320px 窄栏会换行错乱；且 TUI 无结构化输出，信息流面板那套「一行摘要」能力全部失效。
3. **成本**：`node-pty` 解包 61MB（六平台预编译），裁剪后虽只增 0.8MB，但会引入原生模块，破坏单文件分发；加上进程生命周期管理、Windows ConPTY 差异，至少 3 人周。

**后果**：正面——包体不变，无原生依赖，定位清晰。负面——用户仍需一次手动粘贴。

**替代方案**：完整内嵌终端（否决，见上述三条）；单轮派发 `agent -p "..."`（暂不，无多轮上下文，且已脱离 Baton 定位）。

**什么情况下应重新评估**：若三个工具中的两个提供了「外部追加消息」的官方 API，则无需持有进程即可送达，本 ADR 应被取代。

## ADR-008 数据访问优先用 node:sqlite

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | `../10-architecture/TECH-STACK.md` §5 |

**背景**：better-sqlite3 成熟稳定，但是原生模块，会破坏单文件分发；`node:sqlite` 是 Node 22 内置，零依赖，但标注 Experimental 且启动有警告。

**决策**：用 `node:sqlite`，所有访问收敛在 `core/db/driver.ts` 的 `DbDriver` 接口后，保留 better-sqlite3 的回退实现。

**后果**：正面——sidecar 无任何原生依赖，`bun compile` / Node SEA 单文件分发可行，包体少 10MB 以上。负面——实验特性可能变更 API；启动输出 `ExperimentalWarning`，CLI 需要 `--no-warnings` 或仅过滤该条。

**风险控制**：CI 检查 `DatabaseSync` 只出现在 `driver.ts`；`DbDriver` 接口保持最小（query / execute / transaction / close），便于替换。

**替代方案**：better-sqlite3（保留为回退）；纯 JSON 文件存储（否决，无事务与索引，1000 条以上会退化）。

## ADR-009 服务层用内置 http 与 parseArgs

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | `../10-architecture/TECH-STACK.md` §2.1 |

**背景**：Express / Fastify 成熟，但 Fastify 解包 3MB，且 Baton 只有 13 个端点、无中间件需求。

**决策**：`node:http` + 30 行路由表；参数解析用 `node:util.parseArgs`；SSE 手写；静态文件用 `node:fs` + MIME 白名单。

**后果**：正面——零依赖，启动快，无版本升级风险。负面——需要自己处理路由匹配、404、请求体大小限制、静态文件路径穿越防护（必须做，否则是安全漏洞）。

**替代方案**：Fastify（否决，为一个本地 13 端点服务引入框架不划算）；express（同上）。

## ADR-010 桌面端分两阶段：先浏览器后套壳

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-04 |
| 关联 | `../50-design/FRONTEND.md` §8 |

**背景**：Tauri 壳与三平台打包需要 3 人周，但这部分不产生产品价值，只产生「像桌面应用」的观感。

**决策**：M1.5a 用 `baton ui` + 浏览器把交互全部跑通（8 人周）；M1.5b 再套 Tauri 壳（3 人周），前端代码零改动。

**后果**：正面——M1.5a 结束就能判断界面是否有用，若无用可省下 3 人周转投采集质量。负面——浏览器形态下侧挂窗只能用独立浏览器窗口凑合，观感打折。

**Go/No-Go 判据**：M1.5a 结束时若「查一条约束」无法在 2 次点击内完成，则暂停 b 阶段。

**替代方案**：直接做 Tauri（否决，风险前置且无法快速验证价值）。

## ADR-011 定位从「只读同步」转向「双向控制台」

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-07 |
| 关联 | `../01-plan/PROJECT-PLAN.md` §1 |

**背景**：原定位「不接管执行的事实同步层」在串行使用场景下不成立——同步需求低频，且会话检索/交接已有 4+ 开源项目（ContextGO、omnihist、agent-history-mcp、handover.sh）占满。

**决策**：转向**双向控制台**——读各工具输出到统一界面，从界面发消息回去。**接管输入，但不接管执行逻辑**。

**后果**：正面——解决真实高频痛点（切窗口 + 复述）。负面——推翻 ADR-007（不做 launcher）中「不持有输入」的部分，该 ADR 的其余结论（不做内嵌终端、不 spawn agent 进程）仍然有效。

**替代方案**：交接包生成器（否决，低频且与 handover.sh 重叠）；放弃项目（否决，用户选择继续）。

## ADR-012 写入默认 UIA，CDP 默认关闭

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-07 |
| 关联 | `../01-plan/PROJECT-PLAN.md` §6 |

**背景**：两条可行的写入路径——CDP（稳定、不抢焦点）与 UIA（安全、可能不稳）。实测 WorkBuddy 未开调试端口。

**决策**：默认走 UIA；CDP 作为**用户显式开启**的高级模式，默认关闭。

**理由**：`--remote-debugging-port` 是未认证的本地后门，任何本机进程可连上并冒充用户向 agent 发指令，而 agent 有文件与命令执行权限——等价于间接 RCE。**这种能力不能是默认路径。**

**后果**：正面——默认配置无可利用攻击面。负面——UIA 稳定性依赖控件树，Electron 可能暴露不全；需 P0 验证。

**替代方案**：默认 CDP（否决，默认不安全）；只做剪贴板桥（否决，体验差一次粘贴，但保留为 L3 兜底）。

## ADR-013 适配器采用进程隔离

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-07 |
| 关联 | `../20-spec/ADAPTER-PROTOCOL.md` |

**背景**：适配器需要访问 Windows 原生能力，而主程序是 Node。动态库方案要求 ABI 兼容，且崩溃会带崩主进程。

**决策**：每个适配器是**独立可执行文件**，通过 stdin/stdout 的 JSON Lines 通信，主进程 spawn 并监督。

**后果**：正面——语言自由（Go/Node/Python 皆可）、崩溃隔离、可独立发布。负面——每插件一个进程（5–15MB）、需要协议与生命周期管理。

**替代方案**：Node 原生模块（否决，Node 的 UIA/COM 绑定不可靠）；子进程调 PowerShell（否决，启动慢且解析输出脆弱）。

## ADR-014 Go 只承担 Windows 原生能力

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-07 |
| 关联 | `../01-plan/PROJECT-PLAN.md` §3 |

**背景**：引入第二语言会带来双份工具链与测试成本，必须严格限定范围才有收益。

**决策**：Go **只做三件事**——UIA 写入、窗口枚举、剪贴板。总量控制在 500 行内，编译为单文件 exe。**其余全部逻辑留在 TypeScript**。

**理由**：Node 缺乏可靠的 Windows UIA 绑定；Go 有 `go-ole` 可直调 COM，且编译产物无运行时依赖。

**后果**：正面——补上 Node 的空白，且不污染主逻辑（现有 92 个测试不受影响）。负面——构建链路多一步 Go 编译；CGO 需要 Windows 工具链。

**替代方案**：全 TS + 调 PowerShell（否决，每次调用约 300ms 且输出解析脆弱）；全 Go 重写（否决，1276 行 TS 与 92 测试作废）。

## ADR-015 适配器插件降级为 Python，UIA 定位按「进程名 + 面积 + 文档排除」

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳（同时部分取代 ADR-014） |
| 日期 | 2026-12-07 |
| 关联 | `../20-spec/ADAPTER-PROTOCOL.md` §4.1.1 |

**背景**：ADR-014 原定用 Go 实现 UIA 写入。P2 实测发现 Python 的 `uiautomation` 已能完成 `ValuePattern.SetValue` 与按键投递，实现不足 250 行；Go 走 COM 需手写 vtable，收益不足。同时，第一次真实点击「发送」暴露了定位逻辑的三个缺陷。

**决策**：

1. **插件改用 Python**，Go 保留为「可选实现」而非默认。协议语言无关，两者可互换。
2. 目标定位必须按序处理三类冲突：同名窗口（浏览器标题含 `WorkBuddy`）→ 按进程名 `WorkBuddy-app.exe` 匹配；自引用（WorkBuddy 内嵌预览面板渲染 Baton 控制台）→ 按文档名 `Baton 控制台` 排除；多输入框 → 宽度 ≥400、高度 ≥40、非 offscreen、面积最大。
3. **提交前必须校验前台进程**。`SendKeys` 是全局按键，前台不是目标应用时，回车会打进 Baton 控制台自己的输入框并触发递归发送。
4. 错误码细分：`BATON_E_ADAPTER_TARGET`（窗口在但无输入框，409）与 `BATON_E_ADAPTER_WRITE`（写入/提交失败，502），替代原先一律映射成 `INTERNAL` / `UNAVAILABLE`。

**理由**：这三类冲突不是假设，全部在真实环境中复现过。定位逻辑若按「第一个匹配」实现，会随用户界面状态随机失效。

**后果**：正面——定位从「碰运气」变成可解释，失败时 `detail` 能直接指出是哪一类冲突。负面——插件依赖系统 Python（可用 `BATON_PYTHON` 覆盖）；用户若把控制台嵌在 WorkBuddy 内预览，排除规则必须持续维护。

**替代方案**：CDP 注入 DOM（否决，未认证调试端口，见 ADR-012）；只在控制台独立开浏览器时工作（否决，用户会把它塞进任意窗口）。

## ADR-016 目标应用忽略合成输入，写入降级为剪贴板桥；面板改增量解析

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳（取代 ADR-015 的写入路径部分） |
| 日期 | 2026-12-07 |
| 关联 | `../10-architecture/ARCHITECTURE.md` §5.3、`../20-spec/ADAPTER-PROTOCOL.md` §4.2 |

**背景**：P2 上线后用户反馈两个症状——写入后 WorkBuddy 输入框无法删除文字、点击发送卡顿数秒。实测定位到两个独立原因。

**原因一：程序写入会破坏目标编辑器状态。**

| 尝试 | 结果 |
| --- | --- |
| `SendInput` 键盘注入 | 字符不出现（同进程向 Edge 地址栏注入正常，排除环境问题） |
| `PostMessage` WM_CHAR / WM_KEYDOWN | 无效 |
| `WM_PASTE` | 无效 |
| UIA `ValuePattern.SetValue` | 无障碍值改变，但编辑器内部模型不变 |

`SetValue` 是唯一能改到可见文字的路径，但它绕过了编辑器的输入事件：内容进入了 DOM/无障碍层，编辑器的模型仍是空的。后果是用户此后无法编辑或删除，回车也不触发提交，插件只能重试并等待两次超时——**这就是「卡住」和「卡顿几秒」**。

**原因二：面板轮询成本随会话增长压垮单线程服务。**

会话文件从 2.2MB 涨到 10MB 后，`GET /api/v1/turns` 每次全量解析耗时 **1.7–3.5 秒**。前端每 3 秒轮询一次，Node 单线程因此长期被占满，`/health` 都要排队 1.67 秒。控制台预览嵌在 WorkBuddy 里时，这部分开销直接和宿主应用抢 CPU。

**决策**：

1. **插件声明 `write: false`**，`write` 一律返回 `ADAPTER_WRITE_UNSUPPORTED`；`/api/v1/send` 在能力不可写时直接返回 `{ mode: 'clipboard' }`，由前端复制到剪贴板并提示粘贴。**不再有任何代码路径会调用 `SetValue`。**
2. **更正 ADR-015 的假设**：当时认为 UIA 可写且安全，实测表明它破坏状态。插件能力必须如实声明 `write: false`，不得为了「功能完整」保留一条会损坏用户数据的路径。
3. **面板改增量解析**：按字节游标只读新增行，文件未变化时零解析成本。暖态从 3.5s 降到 **2ms**。
4. 真正的自动送达需要 CDP（`Input.insertText` + 点击发送按钮），但需目标应用带 `--remote-debugging-port` 启动，属 ADR-012 的「显式开启的高风险能力」，本轮不做。

**后果**：正面——彻底消除状态损坏与卡顿，用户多一次 Ctrl+V。负面——「一键直达」退化为一次粘贴，产品叙事需按此调整。

**替代方案**：右侧菜单「粘贴」（需要按坐标点菜单项，实测失败且极脆）；重启 WorkBuddy 走 CDP（会中断当前会话，留给下一里程碑验证）。

## ADR-017 适配器新增 CLI 派发后端，任务与插话分离

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-07 |
| 关联 | `../90-research/INPUT-SYNC-SURVEY.md` §6 |

**背景**：目标应用忽略一切合成输入（ADR-016），剪贴板只能覆盖「往当前窗口插话」。要实现「自动分发任务、软件间自动交接信息」，需要一个能真正执行任务的后端。

**决策**：新增 `codebuddy-cli` 适配器，提供 `POST /api/v1/dispatch`：

1. **定位双来源**：优先 npm 全局 `@tencent-ai/codebuddy-code`，其次 WorkBuddy 自带的 lite 构建（需 `CODEBUDDY_FORCE_LITE_WB_BUNDLE=1`）。两者都只是 JS 入口，统一用当前 Node 拉起，避开 Windows `.cmd` 需要 shell 的问题。
2. **必须清空继承环境**：宿主向子进程注入 180+ 个 `CODEBUDDY_*` 变量，其中若干会让 `-p` 直接返回 `Authentication required`。适配器只保留系统变量并注入自己需要的。
3. **一任务一会话**：`sessionId = baton-<taskId>`。同一任务追问命中同一上下文，不同任务互不干扰。实测并发共用同一 session 时文件不损坏但上下文会串。
4. **默认关闭工具**：传 `--tools ""`，派发只做文本往返，不碰仓库。需要执行时显式传 `allowTools: true`（会加 `-y`），属高风险选项。
5. **失败不阻塞**：CLI 缺失、未登录、超时、输出不可解析，全部返回结构化错误，由前端提示并允许退回剪贴板。

**理由**：`-p` 是唯一能「让目标工具真的干活」的通路，而 UI 注入已被证明不可行；同时它与剪贴板是两个不同语义的动作，混在一起会让用户误以为「发一句话」很贵。

**后果**：正面——Baton 从「只读看板」变成「可派发」。负面——每次派发固定约 6.1k input tokens（工具禁用时），且随会话历史线性增长；免费档只够验证。**因此 UI 必须默认关闭派发开关，让用户显式选择**。

**替代方案**：`--resume` 桌面会话（否决，目录编码不一致 + 重放 11.8MB transcript）；`--serve` REST（Web UI 未构建，且仍需登录态）；CDP 注入（否决，见 ADR-012）。

## ADR-018 dsh 适配器：多帧 zstd 增量解析，事件模型比 WorkBuddy 更规整

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../10-architecture/ARCHITECTURE.md` §4 |

**背景**：P1 原计划同时接 WorkBuddy 与 dsh，实际只做了前者。dsh 的会话产物与 WorkBuddy 结构差异很大，需要独立适配。

**关键事实（实测）**：

1. **路径编码**：`C:\sac\sac-sheep` → `--C-sac-sac-sheep--`，空格转 `~0020`。规则与 WorkBuddy 的 `C-sac-agent-baton` 不同，不能复用。
2. **文件是多帧拼接的 zstd**：每次追加新增一个独立帧。一次性解压只能拿到第一帧——9.8MB 的文件只解出 1 行。必须按 magic 拆分逐帧解压（实测 9321 帧 → 32MB / 15083 行）。
3. **截断帧不抛错**：Node 对不完整帧返回 0 字节而不异常。若不特判，游标会越过未写完的末帧，那批事件永久丢失。
4. **事件模型更规整**：有显式 `turn/start`、`turn/end`、`workspace/changes`、`usage`，不像 WorkBuddy 需要靠 `ask` 猜轮次边界。

**决策**：新增 `adapters/dsh/{locator,frames,mapping,parser}`。按帧做增量（缓存 offset），未变化时零解析。工具映射：`read/grep/glob → read`、`edit/write → mod`、shell 类工具 → `cmd`，`present/job_*/skill/subagent` 丢弃。

**后果**：正面——实时数据实测 2315 事件（命令 1020 / 修改 487 / 读取 418 / 提问 200 / 回复 190），冷读 671ms。负面——多一层帧解析；dsh 的 `usage` 暂未入库，成本分析仍需补。

**替代方案**：全量解压每次重算（否决，32MB 解压 + 解析不可用于 3 秒轮询）。

## ADR-019 P3 路由采用可解释打分，不做黑箱推荐

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../20-spec/API.md` §2.9 |

**决策**：`GET /api/v1/route?task=` 返回按工具统计的历史表现打分，**每条建议必须附带支撑数字**（轮数、每轮改文件数、失败率、回复占比），样本少于 5 轮时明确标注「仅供参考」。

**理由**：路由推荐一旦不可解释，用户无法判断该不该信；错误推荐造成的返工成本远高于推荐本身的价值。宁可给「无偏好」，也不给一个说不清理由的分数。

**负面**：权重是按任务关键词硬编码的启发式，不是学习出来的；任务描述为空时退化为综合权重。

## ADR-020 暂时废弃 CLI 派发，回到剪贴板为唯一写入路径

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳（ADR-017 暂停生效，代码保留） |
| 日期 | 2026-12-08 |
| 关联 | `../90-research/INPUT-SYNC-SURVEY.md` §6 |

**决策**：

1. UI 移除「派发」开关，发送按钮只走剪贴板，**默认路径不含任何模型调用**。
2. `POST /api/v1/dispatch` 默认返回 **410**，需显式设置 `BATON_ENABLE_DISPATCH=1` 才放行；`/health` 的 `dispatch.enabled` 如实反映。
3. `adapters/codebuddy-cli` 代码**保留不删**，因为它已验证可用（10s / 6.1k tokens），恢复成本远低于重写。

**理由**：派发每次固定 6.1k input tokens 且会话与桌面端不共享，现阶段产品主路径是「看 + 插话」，不是「派活」。把它留在默认路径上会误导用户，也会把免费额度烧在验证上。

**恢复条件**：当「派发结果入面板」与「任务台账」补齐、且额度方案确定后，设 `BATON_ENABLE_DISPATCH=1` 即恢复，无需改代码。

## ADR-021 接入 CaDt-DataLens：消息式日志，比前两者都简单

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../10-architecture/ARCHITECTURE.md` §4 |

**背景**：用户日常还使用 CaDt-DataLens（Wails + Go 的本地 AI Agent 宿主）。需要把它纳入面板，而不是只支持 WorkBuddy 与 dsh。

**源码事实（`internal/sessionstore` + `internal/appdata`）**：

| 项 | 值 |
| --- | --- |
| 数据根 | `%APPDATA%\CandySweet\CaDt-DataLens` |
| 会话目录 | `ai-sessions\<ws8>\session-xxxx\`，桶内 `ws.json` 记录 `{"workspace":"C:/..."}` |
| 正文 | `session.v1.jsonl`，追加式；`meta.json` 存标题与工作区 |
| 记录类型 | `header`（首行）、`msg`（`m.role` ∈ user / assistant / tool）、`truncate`（压缩标记）；新版还有 `turn` / `tool` / `approval` / `meta` |

**决策**：

1. 定位**按 `ws.json` 的工作区路径精确匹配**，不做「最近一条」回退——串项目的日志比没有日志更糟。匹配失败时把已存在会话的工作区列进错误信息，便于用户改正。
2. 记录映射：`user → ask`、`assistant → reply`（带全文）、`tool → cmd/mod/read`（按工具名）。`header/truncate/turn/tool/approval/meta` 一律按结构丢弃——正文已经包含在 `msg` 里，重复映射会造成双计数。
3. `truncate` 只影响模型上下文重建，不影响只读展示；忽略的代价是可能看到已被压缩的历史消息。
4. 增量读取按字节游标，与 WorkBuddy 一致；实测 5.5MB 会话冷读 **57ms**、二次 **1ms**。

**后果**：正面——第三个工具接入，`/route` 的候选从 2 个变 3 个。负面——DataLens 的 `usage` 与 `reasoning` 暂未入库；工具参数在部分记录里缺失，命令目标只能从 `arguments.command` 取。

**替代方案**：解析 `ai-groups` 群聊编排（暂不做，单会话已足够验证面板）。

## ADR-022 工作区按「目录标记 + 会话内 cwd」两级识别，服务改为多工作区并存

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../10-architecture/WORKSPACE.md` |

**背景**：`serve` 启动时按 cwd 向上找 `.baton` 得到单一 `projectRoot`，用户无法切换，也无法同时看多个目录。用户要求保留并行能力：选目录即成为多智能体的共同工作目录，且已有工作痕迹要能直接读到。

**关键实测**：

1. 三个工具的会话里都带 `cwd`（WorkBuddy 第 3 行即出现，前 20 行中 18 行带它；dsh 首帧可解出）。路径编码有损：`C:/a-b` 与 `C:/a/b` 编码相同。
2. 目录标记覆盖率不足：`Desktop/sheep_d` 有会话但零标记；`sac/Catlink` 同理。因此标记只能做展示信号。
3. 全量扫描 17 个目录耗时 **435ms**，暖态接口 **5–7ms**。

**决策**：

1. **三级归属**：L0 目录标记（快路径、展示）、L1 会话内 `cwd`（唯一准确判据）、L2 用户显式绑定（兜底）。编码只作快路径且必须用 `cwd` 校验。
2. **注册表** `~/.baton/workspaces.json`，路径归一化 + 大小写不敏感比较；只从注册表移除，不动磁盘。
3. **单进程多工作区**：`workspace` 成为请求参数，缺省取注册表 `activePath`，再退到启动目录。不做每工作区一进程。
4. **并行视图**：`GET /timeline` 合并三工具事件，输出活跃度（90 秒窗口）与并发冲突（同 `target`、不同 agent、10 分钟内，仅 `mod`）。

**理由**：路径编码不可逆且两套规则并存，"按目录名猜会话"迟早出错；`cwd` 是工具自己写下的归属声明，成本只有文件头读取。多工作区而非多进程，是因为读取全是本地 IO，进程隔离换来的是端口与生命周期管理。

**后果**：正面——同一界面可并行看三个工具与多个目录，冲突检测第一次可用。负面——会话计数只统计能反查到 `cwd` 的会话（偏小）；目录移动后需重新纳管；剪贴板仍是全局单槽，未做发件箱。

**替代方案**：编码推导（否决，有损 + 碰撞）；每工作区一进程（否决，管理成本高于收益）；只做记忆文件扫描（否决，覆盖率不足）。

## ADR-023 界面改为聊天形态：消息级投影 + 三栏 + 定位轨

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../20-spec/API.md` §2.11、`../10-architecture/WORKSPACE.md` |

**背景**：轮次卡片适合复盘，不像聊天。三个问题具体：① 用户要「智能体像好友、协同像群聊」；② 每 3 秒全量重绘，正在向上翻看时会被拽回底部，DOM 也持续抖动；③ 推荐按钮借用「派发结果卡片」显示，看不出它读的是输入框。

**决策**：

1. **消息级投影**新增 `GET /messages`：`ask/reply` 用全文（`ask` 不再截 60 字），**连续工具事件合并为一条卡片**（真实会话 172 次写入，逐条铺开无法读），单卡上限 40 项。同响应带 `activity` 与 `conflicts`，避免前端为同一批会话请求三次。
2. **三栏**：左「好友」= agent（群聊置顶），中消息流，右定位轨（原轮次列表缩为竖排点）。
3. **定位轨只标用户消息**，点数按容器高度自适应（≤56），点击滚动定位、滚动反向高亮。工具事件不占点——否则是一串无意义的点。
4. **群聊**：同 agent 连续消息合并头像；冲突横幅按时间插在发生位置，不堆顶部。
5. **推荐**移到输入框左侧，结果作为**系统消息**进入消息流，保留「当时推荐给谁、为什么」的痕迹。
6. **前端拆 5 个零构建 ES module**（api / contacts / messages / minimap / app），并做两件必要的性能修正：按响应签名跳过无变化重绘；仅在接近底部时自动滚动。
7. **Markdown 极简渲染**：先 `escape` 再加 `**粗体**`、`` `行内代码` ``、围栏代码块标记，顺序不可反（否则引入 XSS）。

**理由**：聊天形态的关键不是气泡样式，而是「消息」这个粒度——它决定用户能否像看对话一样扫读。若继续用轮次，群聊只能显示「一轮 18 步」，读不出谁说了什么。

**后果**：正面——单聊/群聊/定位轨共用一套消息数据；滚动位置不再被轮询打断；推荐有了可追溯位置。负面——`limit=120` 时响应 190KB / 8ms，稳态靠签名跳过重绘而非增量传输；单聊只到 120 条，`before` 游标的「加载更多」未接；未读存 `localStorage`，换设备不保留。

**替代方案**：React 重写（否决，违背零依赖与零构建）；SSE 推送（否决，本地 3 秒轮询足够，且改动面更大）；保留轮次卡片加聊天皮肤（否决，粒度不对，群聊仍然读不出来）。

## ADR-024 桌面壳改用系统分配端口，就绪以 sidecar 输出为准

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../10-architecture/ARCHITECTURE.md` §5、`apps/desktop/src/main.rs` |

**背景**：桌面壳启动后界面报「token 失效」。定位结果：壳每次生成随机 token，但端口固定 7788；若该端口已被另一个实例（或手工 `baton serve`）占用，壳拉起的 sidecar 因 `EADDRINUSE` 静默退出，窗口仍跳转到 7788，被对方的 token 校验拒绝（401）。

**决策**：

1. 壳以 `--port 0` 启动 sidecar，由系统分配端口；`serve` 在监听成功后输出机器可读行 `BATON_READY port=<n>`。
2. 壳**只**以该行为就绪信号，不再用「端口能连上」判断——能连上不代表是自己的进程。
3. `startServer` 在监听后用真实端口做 Host 白名单校验与 URL 基准；原实现用的是传入端口，`--port 0` 下会把所有请求判为伪造 Host（403）。
4. 保留 `BATON_TOKEN` 传入，token 仍随进程生成，不复用、不落盘。

**理由**：固定端口 + 随机 token 是一对矛盾——端口是共享资源，token 是独占凭据。让端口随实例走，两者就不必对齐。

**后果**：正面——多实例互不干扰，`baton serve` 与桌面壳可同时运行；就绪判断从「猜」变成「等信号」。负面——每次启动端口不同，书签式地址不可复用（这是有意的）；单实例锁定仍未做，重复启动会开多个窗口。

**替代方案**：单实例插件 + 端口复用（否决，需额外插件且仍要解决 token 复用）；固定端口 + 遇到占用就报错（否决，用户看到的是「打不开」而不是「另开一个」）。

## ADR-025 托盘常驻的三处修正：关窗不退出、绕过 setup、父进程看护

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../40-decisions/DECISIONS.md` ADR-024、`apps/desktop/src/main.rs` |

**背景**：用户反馈「关闭窗口后托盘也消失了」。排查发现三个独立问题叠加：

1. **关窗即退出**：Tauri 默认在最后一个窗口关闭时结束进程，托盘随之消失。原代码只在 `RunEvent::ExitRequested` 里回收 sidecar，没有 `prevent_exit`，也没有拦截 `CloseRequested`。
2. **`setup` 回调在本机从未执行**：日志证明 `main()` 与 `build()` 都走到了，但 `setup` 内的托盘创建、快捷键注册、导航都没跑（托盘、自动跳转全部失效）。原因未定位，属框架行为差异。
3. **强杀后 sidecar 变孤儿**：壳被任务管理器结束或崩溃时，`RunEvent::Exit` 不会触发，`node` 侧车继续监听端口，下一次启动就可能「连到别人的服务 + token 不匹配」。

**决策**：

1. 拦截 `WindowEvent::CloseRequested` → `prevent_close()` + `hide()`；托盘菜单「退出」置 `quitting` 标志后 `app.exit(0)`；`ExitRequested` 在无退出意图时 `prevent_exit()`。
2. **不依赖 `setup`**：托盘、快捷键、导航全部在 `build()` 返回后用 `AppHandle` 直接初始化。少一个生命周期假设，失败点更少。
3. 壳把自己的 PID 通过 `BATON_PARENT_PID` 传给 serve；serve 每 10 秒 `kill(pid, 0)` 探测，父进程消失即退出。
4. 壳内加文件日志 `%TEMP%\baton-shell.log`（同内容也写 stderr），记录 root、spawn pid、端口、托盘结果——无控制台的 GUI 出问题时只能靠它。

**后果**：正面——关窗后托盘与 sidecar 都在；强杀不留孤儿（实测 13 秒内端口释放）；问题可自证。负面——日志写在临时目录、无轮转；`setup` 不执行的原因仍未查清，升级 Tauri 后需回归验证这两条路径。

**替代方案**：用 `RunEvent::WindowEvent{CloseRequested}` 统一处理（需在 `run` 里自行分发，代码更绕）；Job Object 绑定子进程生命周期（更彻底，但要 Win32 API，跨平台需分支）。

---

## ADR-026 发送走通道抽象：WorkBuddy 接 ACP，其余降级剪贴板

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-08 |
| 关联 | `../90-research/SEND-PATH.md`、ADR-016、ADR-020、`src/ports/channel.ts` |

**背景**：`POST /api/v1/send` 直接绑定 `UiaAdapter`，而它只认 WorkBuddy 窗口。结果是 dsh / DataLens 根本没有发送路径，且「注入」这条路已被 ADR-016 证伪。

**决策**：

1. 新增 `ports/channel.ts`，与 `ports/adapter.ts` **分家**：adapter 是「把事实注入项目文件」，channel 是「跟会话说一句话」。两者语义不同，合并会让 `inject` 永久背着两套含义。
2. 每个 agent 一条主通道 + 一条剪贴板降级，`resolve()` 永不返回 null。降级不是异常路径，是常态。
3. WorkBuddy 主通道用 **ACP**：`codebuddy --acp`（stdio、ndjson）。dsh / DataLens 暂走剪贴板。
4. `capabilities()` 必须如实声明；`accepted: false` 表示没真正投递，前端据此提示用户粘贴。
5. **dsh 同样走 ACP，但形态不同**：codebuddy 的 ACP 是 CLI 内置开关（`--acp`，与 `--serve`、`--print` 并列）；dsh 的 ACP 是 Cordis **profile bundle**（`@deepseek-ai/dsh-acp-app`），没有独立 bin，只能 `dsh --profile acp` 组装后启动——官方 README 原话是「SDK and ACP are profiles, not separate public bins」。**在 Baton 侧两者都不是插件**，而是同一套内置 `channels/acp` 通道，仅 spawn 的命令不同。
6. **ACP 失败自动降级**：主通道抛错时 `fallback()` 退回剪贴板并回传 `degradedReason`。ACP 进程未安装、未登录、崩溃都属于常态，用户至少应该把文本拿到手。

**实测（2026-12-08）**：

| 项 | 结果 |
| --- | --- |
| `initialize` | ✅ `protocolVersion=1`，能力含 `image` / `embeddedContext` / `loadSession` / `multitaskSupport` |
| `session/new` | ✅ 直接返回 `sessionId`（说明 CLI 已登录，未触发 auth 流程） |
| `session/prompt` | ✅ 逐词思考流 + `agent_message_chunk` 回复 + `end_turn` |
| `session/request_permission` | ✅ 反向请求被识别，默认选 reject 选项 |

**必须遵守的三条**：

1. 子进程**清空继承的 `CODEBUDDY_*`**（实测 94 个），否则一律 `Authentication required`。
2. JSON-RPC **双向**：带 `method` 的消息是对方发来的（有 id 为请求、无 id 为通知）。只按「有无 id」判断会把 agent 的权限请求误当响应，导致对方永久挂等。
3. `session/prompt` **不 await**：它挂到整轮结束，等待会卡死 HTTP 请求。发送立即返回 `accepted`，回复走 `subscribe` 事件流。

**后果**：正面——发送不再依赖 UI 注入，ACP 能拿到流式回复与工具事件；协议层替代键鼠层，不会破坏目标编辑器。负面——**ACP 会话写入 `~/.codebuddy/projects/`，与 WorkBuddy 桌面端的 `~/.workbuddy/projects/` 不是同一份**，所以 ACP 发出的消息暂不回灌到 Baton 消息流，UI 只能提示「已投递」。要展示回复需再做事件缓冲 + 前端合并（M2b）。

**更正 ADR-025 的一条事实**：该条目称「`setup` 回调在本机从未执行」——不准确。根因是旧代码只调 `Builder::build()` 而**没有注册 `.setup()`**；补上注册后 `setup` 正常执行（日志已证）。当时绕过 setup 的做法仍然有效，但「框架不调用 setup」这个结论不成立。

**替代方案**：`codebuddy -p --session-id`（一次性、无流式，M2 降级路径）；CDP（需目标带调试端口，ADR-012 已限默认关闭）。

## ADR-027 编辑器内核改为 contenteditable 三层虚拟化，并以此对齐 VSCode 编辑能力

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-11 |
| 关联 | `../50-design/EDITOR-CORE.md`（D-007）、`../50-design/WORKBENCH-PANEL.md` §2.1、`../../apps/ui/js/code-editor.js` |

**背景**：WORKBENCH-PANEL V2.0 曾定 A（`textarea` + gutter）为 M1、B（textarea 透明叠高亮层）为 M2 目标，并明确排除 C（contenteditable），理由是「IME 与撤销栈难处理」。12-09 至 12-10 的实际实现走的是 C，且 A/B 两条路都撞上结构性死结：

1. **叠层对齐不可控**：高亮层是 `<pre>` 里一串 Prism `<span>`，每个 token 的行内边界都会累积亚像素取整误差，两层宽度差可达几十像素（`package.json`、`bin/baton.mjs` 稳定复现）。
2. **运行时自检会误杀**：原 `selfCheck` 用 `scrollHeight` 比对，在 1280×860 窗口里把对齐正常的 `package.json` 判为错位，且失败即**永久关高亮、无任何提示**——排查成本远高于收益。
3. **textarea 无法高亮，且大文件排版全文必卡**。

而 C 的实测结论与初版判断相反：**IME 不是瓶颈**（`compositionstart`/`end` 期间不动 DOM、结束后统一同步即可，中文输入正常）；真正的代价是**撤销栈**——`render()` 用 `replaceChildren` 重建 DOM，每次重建都清空浏览器原生撤销栈，`Ctrl+Z` 会撤到不可预测的位置，只能自建事务。

**决策**：

1. 采用 C：contenteditable + 三层虚拟化（`ce-wrap` / `ce-sizer` / `ce-lines`），sizer 撑高度、绝不用 padding。
2. **DOM 只是投影，文档与选区的真相在模型层**：虚拟化下 DOM 只有约 44 行，原生 Selection 无法表达跨 5000 行的选区。
3. **撤销栈自建**（行区间增量 + 400ms 合并 + 上限 200），不用原生 undo。
4. **渲染层提前引入 document↔visual 行映射**，即使折叠 UI 后做；否则行号、滚动、光标定位都要返工。
5. 能力边界：对齐 VSCode 主要编辑功能，**不含 LSP 与多光标**；自动换行与代码 minimap 明确不做（理由见 D-007 §0）。
6. 后续所有编辑功能按 `EDITOR-CORE.md` 实现，其 §13「十条基线约束」为不可改动项。

**理由**：零依赖、无构建步骤是项目硬约束。Monaco / CodeMirror 均 400KB+ 且需构建，直接违反；自绘光标（canvas + 自管 caret）等于重写编辑器，工期从 8 天涨到 40 天且 IME、无障碍、系统选区全部要自己实现。

**后果**：正面——单层渲染，对齐问题从结构上消失；虚拟化使 7000 行文件打开即渲染；一套内核同时覆盖代码与纯文本（`lang = null` 时零解析）。负面——需自建撤销栈、双端选区、折叠行映射三套基础设施；自动换行与多光标因成本过高不做。

**替代方案**：Monaco / CodeMirror（否决，违反零依赖与体积约束）；canvas 自绘光标（否决，工期不可接受）；保留 textarea 叠层（否决，已实测错位与误杀）。

**对 WORKBENCH-PANEL §2.1 的推翻**：该节「C ❌ 排除」的结论作废，已在该文件标注更正。


## ADR-028 前端类型安全用 `checkJs`，不做 `.ts` 转换与构建产出

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-13 |
| 关联 | `../../tsconfig.ui.json`（新增）、`../../apps/ui/vendor/prism.d.ts`（新增）、`../50-design/EDITOR-CORE.md` §14 |

**背景**：迁移方案（ADR-029）原计划 T3「`.js` 全部改 `.ts`，`tsc` 产出到 `apps/ui/dist/`，`index.html` 指向产物」。实际执行时先做了 T1/T2（`allowJs + checkJs`，只查不改），把 5.5k 行的错误从 **120 个清到 0**；随后尝试 T3，`git mv` 26 个文件后 tsc 立刻报 **404 个错误**。

**根因**：`checkJs` 模式下生效的 JSDoc 类型（`/** @type {Message[]} */`、`/** @type {X} */ (expr)` 断言）**在 `.ts` 文件里全部失效**——`.ts` 只认 TS 语法。也就是说 T3 不是「改扩展名」，而是「把 5.5k 行里的 JSDoc 逐条改写成 TS 注解」，工作量与收益完全不成比例。

**决策**：

1. 前端保持 `.js` + `tsconfig.ui.json` 的 `allowJs + checkJs + noEmit`，`npm run check` 里跑 `tsc -p tsconfig.ui.json`。
2. **不引入前端构建步骤**：`index.html` 直接引用源码，`apps/ui/js/**` 仍是浏览器直跑的原生 ESM。
3. Prism 的全局类型用 `apps/ui/vendor/prism.d.ts` 声明（只声明本项目用到的三个成员）。
4. 单个文件若因大改需要真 `.ts`，允许逐文件转；**不做批量转换**。

**理由**：类型安全的目标（今天修的 `docFirst` 未定义、`applyIndentGuides` 少参、`format.js` 的 `never[]`、`el.xxx` 空引用）在 `checkJs` 下全部能抓到——实测这四类都在 T1/T2 的 120 个错误里现形。而「零构建步骤」是 EDITOR-CORE §14 的既有取舍，推翻它需要持续的构建链维护，收益只是语法更地道。

**后果**：正面——类型检查到位、错误从 120 降到 0、零构建链、`npm run check` 一条命令覆盖。负面——JSDoc 写法比 TS 注解啰嗦；`dom`、`el` 这类引用袋仍需 cast 断言（已在注释里写明断言成立的条件）。

**替代方案**：全量转 `.ts`（实测 404 个错误，否决）；上 bundler（esbuild/vite，违反零构建，否决）；不做类型检查（今天四个静默 bug 的直接成因，否决）。

## ADR-029 后端迁 Go + Wails v3，前端留 TS/JS

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳（实施中） |
| 日期 | 2026-12-13 |
| 取代 | ADR-010（两阶段桌面端）、ADR-024（系统分配端口）、ADR-025（托盘三处修正） |
| 关联 | `../../apps/desktop-go/`（新增）、`../01-plan/PROJECT-PLAN.md` D9 |

**背景**：V3 定位下，后端只剩「读会话产物 → 纯函数投影 → 返回 JSON」，Node 完全够用（实测暖态 14.9ms / 增量 433B）。真正驱动迁移的是三件事：① 用户前置要求 Node 22.5+（README 硬门槛）；② `node:sqlite` / `zlib.zstdDecompress` 均属实验/较新 API；③ 后期要做多智能体协作编排，需要可靠的长跑进程监督与单文件分发。

**决策**：

1. 后端与桌面壳合并为**单进程 Go + Wails v3**：起内嵌 HTTP 服务 → 拿真实端口与随机 token → `Window` 指向 `http://127.0.0.1:<port>/?token=…`（**不用 Wails 自带 asset server**，保持前端 `fetch` 相对路径与同源性）。
2. 前端保留现状（`.js` + `checkJs`），WebView2 内行为不变，只改发送路径（ADR-030）。
3. 端点收缩为 14 条路径 / 16 个方法-路由对：删 `/send` `/channels` `/dispatch`，其余契约不变（见 `API.md` V1.0）。
4. 事实层（`db/**`、`usecases/**`、5 条事实 CLI）删除——控制台从未使用，删后不再需要 SQLite。
5. `apps/desktop/`（Tauri + Rust）在 Go 版验收后退役；`bin/baton.mjs` 与 Node 运行时不再是运行依赖（仅构建期可能用到）。

**理由**：单进程消除 sidecar 生命周期、父进程看护、端口硬编码（`main.rs:19-24` 的 `7788` + 固定 token）三类历史问题；Go 的 `context` + goroutine 适合将来的编排层；Wails v3（2026-10 正式发布）已内置托盘、全局快捷键、单实例。

**后果**：正面——用户侧零运行时前置、常驻内存约减半、包体 ~15MB。负面——7676 行 TS 与 171 个用例需要重写，读取层行为必须靠 golden 快照逐字段对拍（`scripts/dump-golden.mjs`）；`apps/ui` 不在 `tsconfig.json` 里，前端类型检查要靠 `tsconfig.ui.json` 单独跑。

## ADR-030 发送统一退化为剪贴板，ACP/dsh Web 通道降为实验开关

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-13 |
| 取代 | ADR-016（剪贴板兜底）、ADR-017（CLI 派发）、ADR-020（暂时废弃派发）、ADR-026（ACP 首选） |
| 关联 | `../../apps/ui/js/app.js`、`../../src/channels/**`（保留不删） |

**背景**：目标应用丢弃一切合成输入（ADR-016 实测），ACP 与 dsh Web 虽能投递，但回复不回灌、写入落在另一份会话目录（ADR-026 记录），用户侧收益低于复杂度。需求方明确：跨智能体投递先不做，全部退化为复制粘贴。

**决策**：

1. 前端发送 = `clipboard.writeText` + 提示「双击左侧 {agent} 切窗口后 Ctrl+V」；**不再调用** `/api/v1/send`。
2. 切窗口保留为 `/api/v1/focus`（复制路线的必要配套），Go 版改为原生 Win32 实现。
3. `src/channels/**` 与 `src/adapters/codebuddy-cli/**` **保留代码、默认关闭**（`BATON_ENABLE_ACP=1` 才启用），并标注为将来编排层的实验入口，不参与 Go 版构建。
4. Go 版不实现 `/send` `/channels` `/dispatch`。

**后果**：正面——发送路径零跨进程投递、零权限面；将来做编排时 ACP client（已实测握手/流式/权限拒绝）可作参考实现。负面——用户需手动切窗口粘贴；「已投递」这类状态提示消失（改为「已复制 N 字」）。

## ADR-031 前端改为 `.ts` 源码 + tsc 产出，取消「零构建」

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-15 |
| 取代 | ADR-028（前端用 `checkJs`，不做 .ts 转换） |
| 关联 | `../../tsconfig.ui.json`、`../../scripts/build-ui-assets.mjs`、`../10-architecture/ARCHITECTURE.md` §7 |

**背景**：ADR-028 因「`.js → .ts` 后 tsc 报 404 个错误」选择保留 `.js + checkJs`。需求方明确要 **Go + TS 源码**（前端真正 `.ts`），于是重新测量并逐项修复。

**实测数据**（26 个文件改名 `.ts`，沿用当时 tsconfig 的 S0 档：`strictNullChecks` 开、`noImplicitAny` 关）：
- 总计 **390 个错误**：`TS2339` 属性不存在 219、`TS18047` 可能为 null 75、`TS2345` 参数不匹配 57、`TS2322` 不可赋值 21，其余 18；
- 分布集中：`app` 104、`editor` 90、`code-editor` 66、`filetree` 23（四者占 73%）；`editor/**` 纯逻辑 11 文件合计 70；`model/textops/highlight/icons` 四个文件 0 错；
- 打开 `noImplicitAny`（S1）为 670 个 — 本轮不做，留作后续阶梯。

**决策**：

1. 前端源码为 `.ts`（`apps/ui/js/**/*.ts`），`tsc -p tsconfig.ui.json` 逐文件产出 ESM 到 `apps/ui/dist/`；**不引入打包器**。
2. `index.html` 作为模板引用产物（`./app.js`、`./workbench.js`）；`npm run assets` = tsc → 拷静态壳（index.html / style.css / vendor）进 dist → 复制整份 dist 到 `apps/desktop-go/internal/assets/ui` 供 `//go:embed`。
3. 开发流：`npm run watch:ui` + `BATON_UI_DIR=apps/ui/dist`；`npm run check` = `build:ui` 后跑 `scripts/check-editor.mjs`（改为从 dist 导入，138 条断言不变）。
4. 新增三份类型文件：`types.ts`（与 API.md V1.0 对应的响应体 + `AppState`）、`dom.ts`（`byId/qs/qsa/closest`）、`editor/types.ts`（`Pos/Selection/Token/Tx/…`）。
5. 严格度：本轮只要求 S0 零错误（与迁移前 `strictNullChecks` 一致）；S1（`noImplicitAny`）列为后续可选。

**顺带修掉的真实缺陷**：`code-editor.ts` 的 `afterInput` 里 `after.ch` 恒为 `undefined`（`getCaret()` 返回 `{line, offset}`，没有 `ch`），导致输入后撤销的光标落点算成 `NaN`。迁 TS 时被类型检查逼出来，已改为 `after.offset`。

**后果**：正面——前端真 `.ts` 源码、类型与 Go/API 对齐、编辑器内核与 UI 的错误网更密。负面——失去「改完刷新即见」的零构建便利（改用 `tsc -w`），`dist/` 成为必需中间产物；S1 严格档仍待开。

## ADR-032 桌面端数据接口改用 Wails bindings；HTTP 只在 serve 保留

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-15 |
| 关联 | `../../apps/desktop-go/internal/server/service.go`、`../../apps/ui/bindings/`、`../../apps/ui/js/api.ts`、`../20-spec/API.md` |

**背景**：ADR-029 之后桌面端仍走「内嵌 HTTP（随机端口 + 随机 token + Bearer + Host 白名单）」。这带来一套只为本地回环存在的机制（端口、token、URL 带 token、`captureToken`/`sessionStorage`），并且前端 `types.ts` 手写的响应类型与 Go 结构体是两份需要人工同步的契约。

**决策**：

1. 业务逻辑抽到 `internal/server.Service`（`Messages/Timeline/Turns/Workspaces/AddWorkspace/RemoveWorkspace/SetActive/Route/RouteBacktest/Focus`），HTTP handler 与 bindings 共用同一实现。
2. 桌面壳（`runDesktop`）**不再监听任何 TCP 端口**：`application.NewService(svc)` 注册服务，`wails3 generate bindings -b -i -d apps/ui/bindings ./...` 生成 JS 绑定；窗口 URL 为 `/`，经 Wails AssetServer 同源 `http://wails.localhost`。
3. 静态资源与 `/api/v1/fs/*`（文件树、编辑器读写、二进制回流）由 `server.NewAssetHandler(svc, uiDir)` 提供，交 Wails AssetServer 挂载（无 token）；`/wails/runtime.js` 等由 Wails 中间件自动注入。
4. `baton serve` 路径保留：仍是内嵌 HTTP + Bearer + Host 校验（`server.Start`），作为浏览器/脚本调试入口；前端 `api.ts` 按 `location.hostname === 'wails.localhost'` 在 bindings 与 HTTP 之间分流（bindings 用动态 `import()`，避免浏览器模式下加载 `/wails/runtime.js` 404）。
5. 生成的 `apps/ui/bindings/` 入库（改 Go service 后重新生成）。

**后果**：正面——桌面端没有监听端口与 token；前端类型来自 Go 结构体（`bindings/baton/internal/server/models.js` 的 JSDoc 类型）；`baton serve` 保持可用。负面——`apps/ui/js/types.ts` 仍保留一份手写响应类型（未切到 bindings 类型）；bindings 生成的产物需随 Go 变更重新生成。

## ADR-033 本软件 Harness 会话本地持久化与 `/harness/*` 接口

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-18 |
| 关联 | `../../apps/desktop-go/internal/harness/`、`../../apps/desktop-go/internal/server/harness.go`、`../20-spec/API.md` §2.17–2.19 |

**背景**：前端「Harness 消息」改为本软件 Harness 自己的工作区与会话界面（参考 ZCode / dsh 的工作区 → 会话模型），但后端只有工作区注册表和外部工具会话的只读解析，没有本软件 Harness 会话的存储与接口。发送仍走剪贴板，本轮不接模型执行。

**决策**：

1. 新增本地存储 `~/.baton/harness/sessions/<sessionId>.json`：每会话一个 JSON 文件，临时文件 + rename 原子写；目录随首次创建懒建；`sessionId` 只允许 `[A-Za-z0-9_-]`，拒绝路径分隔符。
2. 会话模型字段：`id / workspace / title / createdAt / updatedAt / messages[] / preview / messageCount`。消息沿用前端 `Message` 形状（`id / role / agent / ts / text / tools`），`tools` 始终输出 `[]`；本轮只由用户消息写入。
3. 新增 4 个 HTTP 方法-路由对（同时暴露 `Service` 方法供 Wails bindings 生成）：
   - `GET /api/v1/harness/sessions`：按注册表工作区分组的会话摘要列表；
   - `POST /api/v1/harness/sessions`：`{ workspace }` 新建会话（默认标题「新会话」）；
   - `GET /api/v1/harness/sessions/messages?id=`：读取会话消息；不存在 → 404 + `BATON_E_USAGE`；
   - `POST /api/v1/harness/sessions/messages`：`{ id, text }` 追加用户消息并更新标题（首条用户消息截断）/预览/更新时间；只落库，不调用模型，不生成回复。
4. 跨工作区点击会话时，前端调用既有 `POST /workspaces/active` 切 active 工作区，再按新 active 调 `/fs/list` 刷新文件树；不新增切换接口。
5. 时间线 `/timeline` 与轮次 `/turns` 的后端接口保留（CLI/调试/后续页面可用）；前端不再单设「时间线」「轮次」页面，活动与消息由群聊视图承载。

**后果**：正面——本软件 Harness 会话可跨重启保留、按工作区分组，接口与现有 `/workspaces` 口径一致。负面——新增一份本地持久状态（除 `workspaces.json` 之外），需随文档保持格式版本可迁移。

## ADR-034 外部工作区按 Harness 分组与会话摘要接口

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-18 |
| 关联 | `../../apps/desktop-go/internal/server/external.go`、`../../apps/desktop-go/internal/adapters/`、`../20-spec/API.md` §2.20 |

**背景**：「工作区」模块改名为「外部工作区」，页面按外部 Harness（workbuddy / dsh / datalens）分类，工作区按「文件夹-会话」展开；现有 `GET /workspaces` 只给 `traces` 计数，不提供会话标题与时间。

**决策**：

1. 新增只读接口 `GET /api/v1/external/workspaces?harness=<agent>[&workspace=]`，返回 `{ ok, harness, groups: [{ workspace, alias, registered, active, sessions: [{ id, title, updatedAt }] }] }`。
2. 工作区集合 = 注册表 `items` ∪ `workspace.Discover()` 候选；只输出该 harness 有痕迹或会话的工作区。`registered` / `active` 供前端决定显示「切换 / 纳管 / 当前」。
3. 各适配器补充会话摘要：workbuddy 复用 `ListSessions`，dsh / datalens 新增 `ListSessions(root)`；标题优先由会话事件首条 `ask` 文本截断，datalens 优先用 meta `title`；单个会话解析失败回退 sessionId；按 `path+mtime+size` 在服务层做摘要缓存；每工作区最多 50 条、按 mtime 倒序。
4. 会话条目本轮只读展示，不提供点击进入指定会话（`/messages` 仍是最新会话；指定会话解析留待后续扩展）。
5. 工作区纳管 / 切换 / 移除继续复用 `POST /workspaces`、`POST /workspaces/active`、`DELETE /workspaces`。

**后果**：正面——外部工作区页与左侧栏「工作区与会话」采用同一种文件夹-会话视觉，支持多 Harness 分类。负面——首次打开某 Harness 需扫描并解析会话摘要（有缓存），大工作区首屏略慢。

## ADR-035 事件溯源 Harness 会话日志与 context epoch

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/event/`、`../../apps/desktop-go/internal/harness/projection.go`、`../../apps/desktop-go/internal/server/harness_agent.go`、`../20-spec/API.md` §2.21、`../60-harness/DESIGN.md` §3 |

**背景**：ADR-033 只把用户消息写入 `<id>.json`；接入模型执行后需要可重放、可审计、可取消、可恢复的会话事实来源，同时兼容旧 `/sessions*` 接口与前端消息投影。

**决策**：

1. 新增 append-only 事件日志 `~/.baton/harness/sessions/<id>.events.jsonl`（每行一个 `{v:1, seq, ts, type, turnId?, data?}`），`seq` 单调递增、整行追加；尾部崩溃半行被容忍并忽略，中间损坏行报错。旧 `<id>.json` 保留为投影快照，由事件日志同步更新；首次接入时把旧 `messages` 一次性迁入事件。
2. 事件覆盖会话/轮次/输入/模型请求与增量/模型响应/工具调用与结果/审批/策略/压缩（start、summary、end、reset、microcompact、pruned、trim）/todo/子代理/水位计量与警告错误；`event.SumUsage` 从事件派生 token 与压缩统计。
3. 压缩或重置以 `context.summary` / `context.reset` / `context.trim` 作为 epoch 锚点：锚点前事件不再进入模型上下文，锚点记录 `toEpoch`、`keptSeq`、`summary`、`retainedText`；原始事件永不删除。
4. loop 每步由 `context.BuildHistory` 从当前 epoch 事件派生模型消息；UI 消息由 `harness.ProjectMessages` 投影回旧 `Message` 结构；turn 完成/失败/取消时同步投影。
5. 运行接口（run/events/cancel/input/usage/approvals）见 API.md §2.21；桌面端新接口走 AssetHandler 同源 HTTP（SSE 无法经 Wails bindings）。

**后果**：正面——事实可重放、可审计；旧接口与前端零破坏；SSE/轮询共用事件游标；崩溃可恢复。负面——新增一份事件文件与投影同步逻辑，长会话需要归档策略（后续）。

## ADR-036 模型无感水位与压缩/溢出策略

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/loop/loop.go`、`../../apps/desktop-go/internal/agent/compact/compact.go`、`../../apps/desktop-go/internal/agent/context/`、`../60-harness/DESIGN.md` §5–§7 |

**背景**：早期草案把 0.5/0.6/0.7 水位映射为模型可见提醒，可能诱导提前收尾且缺乏成熟 harness 默认做法支撑；同时需要可预测的溢出恢复保证不爆窗。

**决策**：

1. `usable = contextWindow − maxOutputTokens − safetyMargin`，`u = 估算输入 / usable`；水位只驱动程序动作、事件与 UI，不向模型注入分档提醒。0.5/0.6/0.7 仅作为 UI 档位/事件。
2. 默认 0.8 触发：每步前先做确定性清理（microcompact 保留最近 5 条工具结果 + `retain` 标记；pruner 对 >8192 字符结果保留头 4096 + marker + 尾 1024）；若仍 ≥0.8 则执行摘要检查点（新 epoch，保留尾部 16–20%，摘要必须短于原文且 ≤20k tokens，保护 system 头，不拆 tool 对，保留 retained 输出 ≤2000 tokens，连续失败 3 次熔断，rapid-refill 保护）。0.7 提前摘要仅作可选配置（默认关）。
3. `u ≥ 0.9` 或 provider 返回上下文超限时走溢出阶梯：强剪枝（保留最近 1 条结果，>1024 字符按 512/128 裁剪）→ 摘要（若允许）→ trim-to-fit（丢最旧消息，不拆 tool 对）→ fresh window reset（新 epoch、不调模型、保留既有摘要/retained + 最小尾部）→ 干净失败（`turn.failed reason=context_overflow`）。provider 报告溢出但估算偏小（分词差异）时强制丢弃最旧一半；只有单条消息无法裁剪时干净失败。
4. token 计量与分层分解写入 `metrics.checkpoint` 事件与压缩事件；loop 在压缩失败/取消时按 turn.aborted 语义收尾。

**后果**：正面——模型行为不被水位 meta-prompt 干扰；压缩次数与成本可控；溢出有确定阶梯。负面——0.8/0.7、保留比例、pruner 阈值需真实 provider eval 校准（离线单测已覆盖边界）。

## ADR-037 工具框架、并行调度与首版工具集

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/tool/`、`../../apps/desktop-go/internal/agent/tools/`、`../60-harness/DESIGN.md` §8 |

**背景**：模型工具调用需要类型校验、可读错误、输出上限与并行执行；编辑与命令必须安全可控。

**决策**：

1. `tool.Registry`：JSON Schema 子集校验（必填/类型/enum/范围/数组项/additionalProperties=false）；canonical `Outcome` 与模型可读 Render 分离，失败渲染为 `Error [code]: message\nHint: ...`；单工具超时与 panic 恢复；处理器错误归一化。
2. 输出限制：单结果默认 ≤2000 tokens（8000 字符），超出按头 3/4 + 标记 + 尾 1/4 截断并把完整内容写入 `~/.baton/harness/spill/<sessionId>/<callId>.log`；保留现有 `retain` 标记用于压缩跨窗口保留。
3. 并行调度：只读且并发安全调用连续成批并行（上限 8），写/非并发安全调用串行屏障；结果按调用顺序回填。
4. 注册工具：首版 10 个（`list_files/search_files/search_content/read_file/edit_file/apply_patch/write_file/run_command/todo/ask_user`）+ `skill`、`memory_recall`（M3）+ `explore`（M7，共 13 个）。`apply_patch` 支持 `*** Begin Patch`、Add/Update/Delete File、`@@` hunk；全部变更先在内存校验，写盘失败回滚。
5. 所有文件工具经 `securePath` 解析 `..`/绝对路径/符号链接/junction 后必须落在工作区根内；`edit_file` 唯一匹配 + CRLF 保持 + 可选 `ifMtime` 冲突检测；`read_file` 分页且拒绝二进制/过大文件；`write_file` 覆写保护。

**后果**：正面——工具错误模型可自修复；大输出不爆上下文；只读并行降低延迟。负面——工具数精简，部分任务能力有限；Windows 仍依赖路径级安全。

## ADR-038 权限模式、exec policy、审批与沙箱

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/policy/`、`../../apps/desktop-go/internal/agent/sandbox/`、`../60-harness/DESIGN.md` §9 |

**背景**：模型可直接修改文件与执行命令，需要明确权限、可审计审批、策略不可绕过的 fail-closed 行为与沙箱边界。

**决策**：

1. 权限模式：`plan`（只读，写工具拒绝；命令仅在命中 allow 规则时允许）、`guarded`（默认：只读与工作区内文件写允许；其余命令按 exec policy，默认 ask）、`yolo`（写与未知命令默认允许，内置 deny 仍拒绝）。
2. exec policy：解析 argv（引号/环境变量前缀/复合命令拆分），按 executable identity（小写 basename、去 `.exe`）+ argv 前缀匹配；内置 deny（rm -rf、格式化、关机、提权、网络工具、git push/reset --hard/clean -fd 等）> ask > allow（git status/diff/log/branch、ls、dir、echo、cat、go version 等只读命令）；项目 `.baton/exec-policy.toml` 只允许添加 ask/deny 收紧规则，allow 规则被忽略并告警；含命令替换/反引号/无法解析的命令按 ask（plan 下 deny）。
3. 审批 broker：`POST /harness/approvals` 闭合决策 `allowed-once / rejected / always`；超时（10 分钟）、取消、无审批界面一律 fail-closed（unavailable/cancelled → 拒绝执行，并写回工具错误让模型修正）；`always` 只写会话级精确键（同一命令或同一工具参数），不提升模式；所有请求/结果写审计事件。
4. Gate 在工具执行前判定；沙箱预检或处理器报告 `sandbox_denied` 时请求一次审批，允许则以 `Elevated=true` 提权语义重试一次；拒绝/无界面返回错误。
5. 沙箱 v1 模式 `read-only / workspace-write / danger-full-access`（由权限模式映射）；所有平台诚实上报 `support: partial`（后端 `<os>-path-policy`）：命令参数检查工作区外绝对路径、`~`、`..` 穿越与重定向；写路径解析符号链接后须在工作区内。真实 OS 隔离（Windows restricted token / bwrap / Seatbelt）留待后续。

**后果**：正面——默认安全且可审计；审批 fail-closed；项目不能放宽策略。负面——无 OS 级沙箱，复杂 shell 语法有误拒/漏拒风险；`run_command` 在 guarded 下非白名单命令需审批，默认交互成本较高。

## ADR-039 上下文分层边界、记忆/技能按需注入与只读 Explore 子代理

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/context/`、`../../apps/desktop-go/internal/agent/memory/`、`../../apps/desktop-go/internal/agent/skills/`、`../../apps/desktop-go/internal/agent/subagent/`、`../60-harness/DESIGN.md` §6、§11 |

**背景**：7 层上下文中记忆 pin 与工作区指令可能重复，需要单一归属/优先级/去重；长任务需要减少主上下文探索成本。

**决策**：

1. L0–L7 仅作分析/预算分层；实际注入按 3 个缓存区组织：稳定前缀（L0 核心 + L1 AGENTS.md + L6 工具 schema + L4 技能目录）、半稳定（L3 记忆）、易变尾部（L2 动态状态插在最后一条 user 消息前 + L5 历史 + L7 工具结果）。
2. L1 是仓库约定唯一来源：用户级 → 祖先 → 工作区 AGENTS.md + `.baton/AGENTS.override.md` 同名 `##` 标题覆盖；单文件 32KiB、总预算 4000 tokens、超限截断并告警；提供内容哈希。
3. L3 记忆：`~/.baton/memory` 与 `<ws>/.baton/memory` 的 frontmatter Markdown；pin 只含用户长期偏好/硬约束/本机环境事实/指针（≤500 tokens），不含仓库约定；装配时与 L0/L1/最近对话规范化去重（含标点去除）；优先级 L0 安全 > 当前用户指令 > L1 项目规则 > L3 记忆偏好；候选 >12 时才用模型 selector（仅元数据输入、最多 5 条、允许空集、正文 ≤1200 tokens），否则只注入索引；`memory_recall` 工具按需检索正文。
4. 技能目录（≤800 tokens）仅名称+描述+触发条件，正文通过 `skill(name)` 工具按需加载；`skill`/`memory_recall` 注册为只读工具。
5. 只读 Explore 子代理：`explore(prompt)` 工具启动内部子代理，独立事件日志（`sub-*`，不建用户可见会话）、独立上下文（跳过 L1/L3/L4）、只读工具集（排除写工具、run_command、ask_user、explore 等）、`plan` 模式、maxDepth=1（不能再派生子代理）、maxActive=8、默认 maxSteps=20；返回 ≤2000 tokens 报告并 `retain`，主上下文只保留报告。

**后果**：正面——重复与冲突可控；记忆/技能按需注入降低固定 prompt 成本；子代理隔离原始轨迹。负面——AGENTS.md 层级扫描与 git 状态读取有少量 I/O；记忆提取/dream 仍为最小实现，selector 需真实 provider 评测校准。

## ADR-040 多来源模型 Key 自动检测、Provider 路由与账户/订阅刷新时间

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-21 |
| 关联 | `../../apps/desktop-go/internal/agent/providers/`、`../../apps/desktop-go/internal/agent/provider/{openai,anthropic,ratelimit}.go`、`../../apps/desktop-go/internal/server/harness_config.go`、`../../apps/ui/js/provider-settings.ts`、`../20-spec/API.md` §2.22、`../90-research/HARNESS-SOURCES.md` §7 |

**背景**：Harness 初版只读取 `BATON_HARNESS_MODEL/BASE_URL/API_KEY` 且固定 OpenAI-compatible；用户要求像 ZCode/Codex 一样支持多方来源 API key 自动检测、设置页配置 key 并选择模型、主界面聊天框下方选择模型，并显示上下文消耗、token 速率、key 余额，订阅计划显示下次刷新时间（不显示订阅余量）。

**决策**：

1. 新增 `internal/agent/providers`：内置 13 个预设（`baton/openai/anthropic/deepseek/zai/bigmodel/kimi/minimax/qwen/openrouter/gemini/siliconflow/xai`，模型 id 与 base 参考 ZCode `config/provider/zcode-builtin.json` revision 53），支持自定义 `openai-compatible`/`anthropic` 提供商。
2. Key 自动检测优先级：设置页保存（`settings`）> 提供商环境变量（`env:<NAME>`，含 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`DEEPSEEK_API_KEY`、`ZAI_API_KEY` 等与 `BATON_HARNESS_API_KEY`）> 外部 CLI 配置（`~/.codex/auth.json` 的 `OPENAI_API_KEY`；`~/.claude/settings.json` 的 `ANTHROPIC_AUTH_TOKEN/API_KEY/BASE_URL`）。设置保存到 `~/.baton/harness/providers.json`（0600，原子写）；HTTP 只返回脱敏 `keyMasked` 与 `keySource`，不返回明文 key。活动提供商未显式设置时按预设顺序自动选首个已配置 key 的提供商。
3. Provider 路由：`Manager` 实现 `provider.Provider`，按 `Request.Provider`（或 `provider::model`）路由到 OpenAI-compatible 或新增的 Anthropic Messages 适配器（`provider/anthropic.go`，支持流式 text/tool_use、tool_result 映射、usage、重试、JSON 回退）。Loop 的 `RunRequest/CompactRequest` 增加 `Provider` 并在事件/响应中记录 `provider`；`/run` 支持 `provider`/`model` 字段，未显式指定时由 Manager 解析并回填。
4. 观测：`model.response` 增加 `durationMs`、`tokensPerSecond`、`rateLimits`；`turn.failed` 增加 `resetAt`/`retryAfterMs`。前端状态条显示上下文消耗、token 速率、账户余额/订阅下次刷新时间；输入框下方新增模型选择下拉（按提供商分组，未配置 key 的选项禁用）。
5. 账户查询 `GET /harness/account`：API key 余额支持 DeepSeek `/user/balance`、OpenRouter `/key`、one-api/new-api 兼容中转的 billing subscription+usage；无接口的提供商返回说明而非报错。订阅计划从 `x-codex-*` 响应头（参考 Codex `RateLimitSnapshot`：`x-codex-plan-type`、primary/secondary used-percent/window-minutes/resets-in-seconds|resets-at）识别，**只显示下次刷新时间与计划类型，不显示余量**；额度错误的重置时间按 ZCode 思路从 `Retry-After`（优先）或错误原文（`重置/reset` + 时间，合理窗口 -1d~+35d）解析。
6. 设置页新增 `provider-settings.ts` 面板（提供商列表/检测来源/Key 输入/Base URL/协议/模型列表与模型/保存并设为当前/清除已保存 Key/账户刷新）；配置接口 `GET/PUT /harness/config` 与本地面板联动。

**后果**：正面——多方 key 自动检测与显式配置并存；模型可按消息切换；兼容 Anthropic 网关与 OpenAI-compatible 生态；余额、token 速率、订阅刷新时间可见。负面——`providers.json` 以 0600 明文保存 key（v1 无 OS keychain 集成）；订阅计划识别依赖服务端响应头，不进行 ZCode/ChatGPT OAuth 登录，因此没有相应响应头时只能显示“暂未获取到下次刷新时间”；Anthropic 适配器只覆盖 Messages API 的文本/工具子集。

## ADR-041 记忆提取与 dream 整理：确定性规则优先、显式确认、可审计归档

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-22 |
| 关联 | `../../apps/desktop-go/internal/agent/memory/{store,extract,dream}.go`、`../../apps/desktop-go/internal/agent/loop/loop.go`、`../../apps/desktop-go/internal/server/harness_memory.go`、`../20-spec/API.md` §2.23、`../60-harness/DESIGN.md` §6.4 |

**背景**：此前记忆只有读取侧（加载、pin/索引/selector/recall、去重与预算），缺少写入、自动提取与 dream 维护；自动写入若不加约束会引入噪声、密钥泄露或错误覆盖用户约束。

**决策**：

1. **显式工具写入**：新增 `memory_save` 工具（非只读：plan 拒绝、guarded 需审批、yolo 允许），支持 `content/name/description/type/pinned/scope`；统一走 `SaveEntry`。
2. **规则优先的 turn 后提取**：仅在用户消息命中长期记忆提示词时触发后台 goroutine（不阻塞 turn 完成，`Runner.WaitBackground` 供测试/优雅关闭）；`rules`（默认）用确定性句式提取最多 3 条，明确长期提示的条目 `pinned=true`；`project` 类型进 workspace 作用域；`hybrid` 才在规则未命中时调用当前模型补提（严格 JSON、confidence≥0.7、最多 3 条、默认不 pin）；普通任务不产生额外 I/O/模型调用；提取失败只写 warning，不影响主流程。
3. **写入校验与去重**：`SaveEntry` 校验类型/长度/id；检测并拒绝疑似密钥（`sk-`、Bearer、`ghp_`、AKIA、私钥、密码/令牌赋值等）；规范化标点空白后相同/被包含 → duplicate；新内容更长且覆盖已有非 pinned → update（pinned 不被自动覆盖，但同内容可提升为 pinned）；与 `~/.baton/AGENTS.md`、工作区 `AGENTS.md`/override 重复 → skipped（`duplicate-of-workspace-instruction`）；每作用域 active 上限 200；写入原子（0600）并重建 `MEMORY.md` 索引。
4. **数据模型扩展**：frontmatter 增加 `status`（active/candidate/archived）、`confidence`、`createdAt`、`source`、`sourceSession/sourceTurn`、`expiresAt`、`supersedes`；`Load` 只返回 active，非 active 不进入上下文/selector/recall；事件新增 `memory.saved` / `memory.dreamed`。
5. **Dream 确定性整理 + 可选模型提案**：`POST /harness/memory/dream`（可手动触发/脚本调用）与 `MaybeDream`（默认 24h 间隔、状态文件 `.dream-state.json`、进程内互斥）执行：pinned 永不自动归档/改写；重复/包含合并保留更长更新者；过期（`expiresAt`）归档；workspace 优先于 user 归档重复 user 条目；超上限按 `reference<project<feedback<user`、旧者优先归档；重写两侧 `MEMORY.md`。`useModel=true` 时模型仅看到非 pinned active 条目（≤60 条、正文截断 500 字符），只能提议归档/更新非 pinned 条目，服务端逐条校验 ID 唯一、正文合法且不含密钥，更新来源记为 `dream`；模型不能新增或触碰 pinned。
6. **可观测**：提取新增/更新发 `memory.saved`；自动 dream 完成发 `memory.dreamed`；前端状态条显示“已记住：…”/“记忆已整理：归档 N 条…”。

**后果**：正面——自动提取有明确触发条件与隐私/密钥保护，不再污染 pin；dream 幂等、可预测、pinned 安全；规则模式零模型成本，需要更强泛化时可开 hybrid/模型 dream；写入审计可追溯。负面——规则提取覆盖句式有限，需要 hybrid/模型提取补足；dream 的包含合并/优先级可能归档信息较少但不同的条目（原文件保留为 archived 可恢复）；Hybrid/模型 dream 会增加模型调用与延迟（仅显式启用或手动触发）；状态为 candidate 的审批写入流程尚未单独实现（模型低置信度候选直接跳过）。

## ADR-042 模型配置按 Codex 风格拆分：Provider 传输、凭据与模型目录

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-22 |
| 关联 | `../../apps/desktop-go/internal/agent/providers/{config,auth,manager}.go`、`../../apps/desktop-go/internal/agent/provider/{openai,anthropic}.go`、`../../apps/desktop-go/internal/agent/loop/loop.go`、`../../apps/ui/js/provider-settings.ts`、`../20-spec/API.md` §2.22 |

**背景**：旧版 `providers.json` 将传输配置与明文 API key 混放；模型只是字符串列表，缺少 Codex 式的凭据分离、`env_key` 引用、请求头/超时覆盖与模型能力元数据。

**决策**：

1. **配置与凭据分离**：`~/.baton/harness/providers.json` v2 仅保存 provider 传输/模型配置（`label/kind/baseUrl/models/model/envKey/envKeyInstructions/headers/envHeaders/timeoutMs/modelMeta`）；本地填写的 key 写入独立 `~/.baton/harness/auth.json`（v1，0600，原子写）。旧版 `providers.json` 的 `apiKey` 读取时兼容，下一次 `PUT /harness/config` 自动迁移到 `auth.json` 并从配置文件清除；HTTP 响应永远不返回明文。
2. **凭据解析顺序**：`auth.json` 保存的 key（`keySource=settings`）> 显式 `envKey`（若设置则替代预设环境变量列表）> 预设环境变量（`env:<NAME>`）> 外部 CLI 配置（`~/.codex/auth.json`、`~/.claude/settings.json`）。凭据更新通过 `PUT /harness/config` 的独立 `credential` 块（`providerId/apiKey/clear`），旧 `provider.apiKey/clearKey` 仅作为兼容输入并归一化。
3. **传输能力**：支持静态 `headers` 与环境变量映射 `envHeaders`（请求时解析，变量为空则省略该头）、`timeoutMs`（0 默认，最大 600000），在 OpenAI-compatible 与 Anthropic 适配器请求中实际生效；新增 `envKey`/`envKeyInstructions` 用于前端提示与解析错误文案。
4. **模型目录与快照**：每个提供商的模型归一化为 `modelCatalog`（`slug/displayName/contextWindow/maxOutputTokens/source`），`modelMeta` 按模型覆盖并校验（最大输出必须小于上下文窗口，空对象可清除）。Loop 在 turn 启动时通过 `ModelLimitsProvider` 解析并固化本次 `contextWindow/maxOutputTokens`，用于可用窗口、压缩阈值、事件与请求 `max_tokens`；运行中的配置修改只影响之后的 turn。
5. **前端设置页**：表单分成传输（含高级请求头/超时）、认证（API Key / envKey / 提示）、模型（列表/当前模型/上下文窗口/输出上限）三块；API Key 通过 `credential` 块独立提交，清 Key 只清 `auth.json`，不再把 key 混入 provider patch。

**后果**：正面——配置与密钥边界清晰，便于替换为 keyring/命令型凭据；`env_key`/headers/timeout 与 Codex 概念对齐；模型上下文/输出元数据可配置并按 turn 固化。负面——`auth.json` 仍为文件存储（尚未接 OS keyring/命令型凭据）；模型元数据需手动维护，未接入远程模型目录与 ETag 缓存；仅支持当前两类协议，不支持 Codex 的完整 provider/托管 requirements 体系。

## ADR-043 OpenCode Go 预设、模型自动发现与订阅额度/设置弹窗重构

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-22 |
| 关联 | `../../apps/desktop-go/internal/agent/providers/{discover,account,presets}.go`、`../../apps/desktop-go/internal/server/harness_config.go`、`../../apps/ui/js/{dropdown,provider-settings,settings,app,harness-chrome}.ts`、`../20-spec/API.md` §2.22 |

**背景**：现有内置预设无法覆盖 OpenCode Go（`oc_sk_*`）；切换供应商后模型仍需手工维护；设置页是主视图且下拉控件各自为政；主界面缺少订阅额度/余额与输入区底部 token 速率。

**决策**：

1. **OpenCode Go 预设**：`opencode-go`（label `OpenCode Go`，baseUrl `https://opencode.ai/zen/go/v1`，接入 OpenAI-compatible `/chat/completions` 与 Anthropic `/messages`，默认模型 `deepseek-v4.1-flash`）；Key 提示 `OPENCODE_API_KEY` / `OPENCODE_GO_API_KEY`；请求带稳定 `x-opencode-session` / `x-session-id`（由 turn/session 快照注入）。
2. **通用模型发现/连通测试**：新增 `POST /api/v1/harness/config/discover`，接受未保存的表单覆盖（baseUrl/kind/envKey/apiKey/headers/envHeaders/timeoutMs），请求 `{baseUrl}/models`（兼容 `/v1/models`、`/openai` 等路径）；解析 `data`/`models` 数组中的 `id/slug/name/display_name/type/limit.context/limit.output/context_window` 等字段，过滤 embedding/decision/image/video/audio 等非聊天类型，输出去重 `ModelInfo`、`latencyMs` 与连通结果；OpenCode Go 当前返回 32 个 chat 模型及上下文/输出元数据。
3. **订阅额度与余额**：`SubscriptionInfo` 增加 `quotas: [{ id,label,status,usedPercent,remainingPercent,windowMinutes,resetsAt }]`；`opencode-go` 调用 `GET {baseUrl}/usage` 映射 rolling/weekly/monthly 三窗口并取最早重置时间；x-codex 订阅从响应头 primary/secondary 生成窗口；DeepSeek/OpenRouter/one-api 等官方 key 继续展示余额。
4. **设置弹窗与统一控件**：设置从主视图改为覆盖主窗口的模态弹窗（左侧「模型与提供商」+ 通用分组，右侧详情，右上角 ×/遮罩/Esc 关闭）；`dropdown.ts` 将原生 `<select>` 统一升级为与模型选择器一致的弹层，并新增自定义多选下拉（搜索、全选/清空、勾选启用模型、自动判断向上/向下展开）。
5. **设置页模型流程**：选择供应商 → 输入 API Key（失焦自动检测或点「检测模型与连通」）→ 拉取模型列表（默认全选，保留已有交集）→ 多选勾选启用模型 → 「当前模型」统一下拉仅列出已启用模型 → 保存同时持久化 `models/modelMeta` 与 `credential`。
6. **主界面布局**：沿用参考图顺序与样式——移除顶部标题栏/状态字段（Wails 窗口 `Frameless=true`，顶部拖拽条 + 侧栏头部可拖动）；输入区右侧靠右排列余额/订阅额度 pill（订阅显示已用百分比，如 `每月 95%`）→ 18px 上下文回环进度条（按当前会话上下文窗口使用量动态更新）→ 模型选择器；底部单独一行显示最近一次模型响应 `tok/s`；上下文面板列出各额度窗口与重置时间。

**后果**：正面——可直接使用 OpenCode Go 并自动获得订阅模型目录；模型元数据进入 `modelCatalog/modelMeta` 并参与 turn 快照；下拉/多选/弹窗视觉统一；余额与订阅额度在 Harness 页面即时可见。负面——模型发现依赖各 provider `/models` 接口（不支持或返回非标准格式时需手工添加模型）；OpenCode Go 仅通过 `/usage` 判断额度，不解析套餐档位名称；`x-opencode-session` 对压缩/记忆等辅助调用尚无独立会话 ID。

## ADR-044 左下「工作区」与 ZCode 风格新会话页（草稿态工作区/模型选择）

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-23 |
| 关联 | `../../apps/ui/{index.html,style.css}`、`../../apps/ui/js/{app,harness-chrome}.ts`、`../10-architecture/ARCHITECTURE.md` §9.1 |

**背景**：左下模块原为「工作区与会话」，`+` 直接在当前工作区创建空会话；新会话无法在发送前选择工作区与模型，也缺少常用模型默认策略。

**决策**：

1. **模块简化为「工作区」**：左下区域标题改为「工作区」，直接列 Baton Harness 纳管工作区（`harnessGroups`，以工作区分组并可折叠展开其会话以便回看）；`+` 不再立即建会话，而是进入新会话草稿页。
2. **新会话草稿页（ZCode 风格）**：主区显示按时段问候语 + 当前选择工作区的副标题，输入框垂直居中、加宽加高，底部左侧为工作区选择 chip，右侧沿用模型选择器；上下文回环、余额 pill、路由按钮、上下文面板和 token 速率在草稿页隐藏。
3. **发送时落地**：草稿态 `harnessDraft=true` 不占用会话 ID；在草稿页选择工作区只更新 `draftWorkspace`，选择模型只更新 `draftProvider/draftModel`。点击发送时先校验模型与已启用目录，必要时保存为活动模型配置，切换活动工作区（同步文件树/侧栏），创建 Harness 会话并以所选 provider/model 启动首轮，随后进入普通会话页。
4. **工作区选择弹层**：点击工作区 chip 弹出搜索 + 列表（别名/路径/当前勾选，参考 ZCode 项目选择器），`管理工作区…` 跳转「外部工作区」；切换工作区不在发送前改变全局文件树，发送时一次切换。
5. **常用模型默认与选择**：本地 `localStorage` 记录 `baton:modelUsage:v1`（`provider|model` 使用次数，启动运行成功时累加）；打开草稿页默认选已启用模型中次数最多者，无统计时回退当前/默认模型，再回退首个可用模型；模型菜单按使用次数排序并给最常用模型标「常用」，仍支持搜索和切换任意已启用模型。
6. **空状态**：当前工作区没有会话或应用启动时无会话，自动进入新会话草稿页而非旧空态提示；从「工作区」中点历史会话切回普通会话视图。

**后果**：正面——新会话与工作区绑定关系显式化，模型默认符合使用习惯且可覆盖；工作区切换与文件树/会话切换一致；弹层与输入区布局统一为 ZCode 桌面端风格。负面——新会话首轮前需要先保存模型配置（多一次 `PUT /harness/config`，失败会中止发送以免后续轮次模型不一致）；常用模型统计只存在本机浏览器/WebView 存储中，不同设备不共享。

## ADR-045 桌面端事件短轮询、Harness 工作区独立与本地文件夹选择

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-23 |
| 关联 | `../../apps/ui/js/{harness-agent,app,api,messages}.ts`、`../../apps/desktop-go/internal/harness/workspaces.go`、`../../apps/desktop-go/internal/server/harness{,_workspaces}.go`、`../../apps/desktop-go/cmd/baton/desktop_windows.go`、`../20-spec/API.md` §2.17/2.18/2.24 |

**背景**：实际桌面端发送消息后模型日志已有 `model.delta/model.response`，但界面无回复；Harness 会话分组和新建入口复用外部工作区注册表，外部模块纳管会污染 Baton 工作区，且新会话只能从已纳管列表选择、不能直接选本地文件夹。

**决策**：

1. **桌面端事件传输**：根因是 Wails v3.1.0 Windows 的 `webview.responseWriter` 把响应体缓存在内存中，直到 `Finish` 才交给 WebView2，且明确不实现 `http.Flusher`；`follow=1` SSE 的 handler 永不返回导致响应永远不 Finish。桌面端（`location.hostname === 'wails.localhost'`）前端改为短轮询 `GET /api/v1/harness/sessions/events?sessionId&since=`（约 180ms，失败退避，连续失败 6 次报错），仍复用同一事件日志与 `since` 游标；浏览器 `baton serve` 保留 SSE。
2. **Baton 工作区独立注册表**：新增 `~/.baton/harness/workspaces.json`（`activePath + items[{path,alias,addedAt,lastOpenedAt}]`，原子写）与 `internal/harness/workspaces.go`；`HarnessSessions` 只合并 Harness 注册表与历史会话工作区，完全不读取 `~/.baton/workspaces.json`；外部工作区模块的纳管/移除/切换仅修改外部注册表。
3. **任意本地文件夹**：`resolveHarnessWorkspace` 不再要求外部纳管，只要求目录存在；`POST /harness/sessions` 创建时把目录登记进 Harness 注册表。新会话页工作区弹层增加「选择文件夹…」，桌面端调用注入的 `Service.WorkspacePicker`（Wails `Dialog.OpenFile().CanChooseDirectories(true).CanCreateDirectories(true)`）并返回规范化路径；浏览器 `serve` 无原生选择器时退化为弹层内手动输入路径。新增 `GET/POST /harness/workspaces` 与 `POST /harness/workspaces/pick`。
4. **前端状态分离**：`state.harnessWorkspace` 为 Baton 当前工作区，`state.activeWs` 仅属外部工作区模块；顶部工作区卡片与文件树按当前上下文（Harness / 外部）显示各自工作区；Harness 会话切换、草稿页选文件夹只切换 Harness 工作区和文件树，不调用外部 `SetActive`；外部模块切换只影响外部消息/页面/file tree。
5. **草稿页工作区跟随**：草稿页选择工作区后文件树立即切到该目录（取消/切回会话时按目标工作区恢复）；发送时创建会话使用所选目录，不再依赖外部 `activeWs`。
6. **`ask_user` 可见化**：模型只返回 `ask_user` 工具调用（`text` 为空）时，前端把 `target/question` 渲染为普通 Harness 消息气泡（`ask-msg/ask-question`），普通工具调用仍折叠为工具卡片。

**后果**：正面——桌面端能实时收到流式文本、工具卡片与轮次结束；Harness 与外部工作区彻底解耦，新会话像常见 coding agent 一样直接选本地文件夹；模型追问不再被误判为“无响应”。负面——桌面端事件延迟约 200ms 且增加本地 JSON 轮询请求（事件日志内存读取、成本低）；旧版 Harness 会话所属工作区通过合并逻辑仍可见但不会自动加入 Harness 注册表直到下次创建/选择；外部模块与 Harness 各自显示当前工作区，切模块时文件树会跟随切换。

## ADR-046 桌面端 Harness 事件流改本地 loopback WebSocket（替代短轮询）

| 项 | 内容 |
| --- | --- |
| 状态 | 已采纳 |
| 日期 | 2026-12-23 |
| 关联 | `../../apps/desktop-go/internal/server/harness_stream.go`、`../../apps/desktop-go/internal/server/service.go`、`../../apps/desktop-go/cmd/baton/desktop_windows.go`、`../../apps/ui/js/{harness-ws,harness-agent,api,types}.ts`、`../20-spec/API.md` §2.21、`../10-architecture/ARCHITECTURE.md` §3/§9.1 |

**背景**：ADR-045 决策 1 为绕过 Wails Windows AssetHandler 的响应缓冲改用 180ms 短轮询，延迟高、请求冗余。参考 codex app-server（持久 JSON-RPC 通道 + 服务端通知 + `thread/resume` 重放）与 dsh（Gateway WebSocket mux + `RemoteJournalStream` 游标/缺口修复/重连 generation）后，选定本地 loopback WebSocket 作为桌面端事件传输。

**决策**：

1. **本地 WebSocket 服务**：新增 `internal/server/harness_stream.go`，桌面模式由 `cmd/baton/desktop_windows.go` 在 `application.New` 前调用 `StartHarnessStream(svc)` 启动；只绑定 `127.0.0.1:0`（随机端口），`OnShutdown`/`defer` 时关闭监听、连接与订阅。浏览器 `baton serve` 不启动该服务，继续使用 SSE。
2. **认证与边界**：`crypto/rand` 32 字节 hex token 经 WebSocket subprotocol `baton.token.<token>` 传递（不放 URL/query），同时要求 `baton.v1` 协议版本；服务端 `HostAllowed` 校验回环 Host + 监听端口，手动校验 Origin（空、`*.wails.localhost` 或同端口回环 http/https/wails）；常量时间比较 token；校验失败 400/401/403。页面通过桌面同源 `GET /api/v1/harness/stream-info` 读取 `{url, token}`。
3. **订阅协议与恢复**：JSON text frames；客户端发 `{op:"subscribe", sessionId, since}` / `{op:"unsubscribe", sessionId}`；服务端先 `Runner.Subscribe` 再 `Store.Read` 重放 `seq > since` 并推送实时事件，重复 subscribe 替换旧订阅并从新 since 重放；服务端发 `{type:"event", sessionId, event}` 与 `{type:"error", sessionId?, message}`。每连接一个 reader + 一个 writer goroutine，20s ping，出站队列上限 256 帧，溢出/写失败即断开；客户端带最新 `since` 指数退避重连并由 subscribe 重放补齐，正常以 `turn.completed/failed/aborted` 收尾。
4. **前端**：新增 `harness-ws.ts`（`streamHarnessEventsWS`，懒加载并缓存 stream-info，连接时读取全局 `WebSocket` 以便测试注入，检测 `seq` 缺口自动重发 subscribe 重放）；`harness-agent.ts` 桌面分支由 180ms 轮询改为 WS 连接/重连循环（连续 6 次失败才报错），浏览器分支保留 SSE + `since` 轮询降级；`HarnessAgent` 的 `sync`/`finalizeTurn` 仍用同源 `GET events?since=` 作为状态检查。
5. **替代关系**：本 ADR 替代 ADR-045 决策 1 的“桌面端短轮询”（历史条目保留不改）；ADR-045 其余决策（Harness 工作区独立、本地文件夹选择、`ask_user` 可见化）继续生效。

**后果**：正面——桌面端事件改为服务端推送，消除 180ms 定时轮询与高频请求；token 不进 URL、只绑定回环且不受 Wails AssetHandler 缓冲影响；断线/刷新可通过事件日志 `since` 无损重放；协议与 codex/dsh 的持久通道 + 游标恢复思路一致；前端仅桌面传输变化，浏览器 SSE 路径不变。负面——桌面端重新引入一个随机 loopback 端口与凭据（需长期维护 token/Origin/Host 校验与关闭清理）；每会话一个 WS 连接且依赖事件日志补拉，若事件频率异常需要关注队列上限（256 帧）与重连行为。
