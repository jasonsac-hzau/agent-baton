# 发送通道方案（Baton → 智能体）

| 项 | 内容 |
| --- | --- |
| 文档编号 | R-003 |
| 版本 | V1.0 |
| 状态 | 待决策 |
| 日期 | 2026-12-08 |
| 依赖 | `INPUT-SYNC-SURVEY.md`、`../40-decisions/DECISIONS.md` ADR-016、`../10-architecture/ARCHITECTURE.md` §5 |

**问题**：在 Baton 输入框敲一句话，怎么让它真的进到对应智能体里执行，而不是只落到剪贴板。

## 0 结论

**不要做「注入」，要做「协议接入」。** 按目标工具分流：

| 目标 | 首选通道 | 落地成本 | 能力边界 |
| --- | --- | --- | --- |
| WorkBuddy | `codebuddy --acp --acp-transport stdio` | 中：需实现 ACP client | 双向、流式、可中断 |
| WorkBuddy（降级） | `codebuddy -p --session-id <id>` | 低 | 一次性任务，无流式 |
| dsh | ACP（原生，`packages/acp`） | 中：需确认启动方式 | 可插话、可流式 |
| DataLens | 剪贴板（现状） / CDP | 低 / 高 | 一次粘贴 / 需启动参数 |

**依据**：ACP 是唯一同时满足「双向、流式、可中断、免驱动、跨平台」的路径，且目标工具已在 ACP 生态内（`zed.dev/acp` 的 agents 列表明确含 **Codebuddy Code**）。

## 1 六类通道对比

| # | 通道 | 代表实现 | 关键事实 | 结论 |
| --- | --- | --- | --- | --- |
| A | 合成键鼠注入 | AutoHotkey、pywinauto、pydirectinput | 事件带 `LLKHF_INJECTED`；WorkBuddy 实测过滤 | ❌ 无效 |
| B | 驱动级注入 | oblitum/Interception、虚拟 HID | 需签名驱动 / 测试模式 / 管理员 | ❌ 不可产品化 |
| C | CDP 浏览器层 | Playwright `_electron`、electron-test-mcp | 端口须启动时给出；必须 `Input.insertText`（赋值只改视图不改状态） | ⚠️ 可行但前置重 |
| D | 剪贴板 | 各类「复制到」 | 零前置，一次 Ctrl+V | ✅ 现状保底 |
| E | CLI headless | `claude -p`、`codebuddy -p` | 一次性；`--output-format json` 可取结构化结果 | ✅ 低门槛 |
| F | **ACP / 官方协议** | Zed ACP、JetBrains、`--acp` | 长连接、流式事件、工具确认、会话管理 | ✅ **首选** |
| G | PTY | node-pty、claude-sitter、agent-deck | 真终端，TUI 可用；需原生模块 | ✅ 终端型专属 |

## 2 开源实现扫描

| 项目 | 形态 | 值得借鉴的点 |
| --- | --- | --- |
| `phil65/agentpool`（MIT, Python） | YAML 编排多 agent，暴露 ACP / MCP / AG-UI / OpenAI API 五种服务端 | 协议桥分层；`native / claude_code / codex / acp / agui` 五种 agent 类型共用一套接口 |
| `flashclub/agent-deck`（MIT, Node≥22, 零构建） | 浏览器 2×2 真终端网格，一条需求广播给多个 agent | 服务端保活 + 输出回放；git worktree 隔离；**广播语义** |
| `sandhawke/claude-sitter` | PTY + 监控会话 JSONL 判断「真正空闲」 | **何时可以发下一条**的判定；长 prompt 的粘贴时序补偿 |
| `cc-prompter` | node-pty 常驻会话，点击页面元素驱动改码 | 常驻会话 + 增量注入 |
| `the-open-agent/openagent` | `pty / send-keys / submit` 进程抽象 | Claude 用 `--print --permission-mode bypassPermissions`（免 PTY）；Codex/Pi/OpenCode **必须** PTY |
| Zed ACP（Apache） | 客户端协议标准 | 可参考其 ACP client 实现 |

**共性结论**：成熟实现**没有一家**用键鼠注入做主通道，全部走「官方接口」或「PTY」。

## 3 三个工具分别怎么接

### 3.1 WorkBuddy（可做到最好）

- 已验证：`codebuddy` 2.190.0 在 PATH，`-p` 单次约 8s / 6.1k 输入 tokens（`--tools ""`）
- 新增路径：`codebuddy --acp --acp-transport stdio`，Baton 作 ACP **client**，`initialize → session/new → session/prompt`，收 `session/update` 流式事件
- **必须清空**继承的 188 个 `CODEBUDDY_*` 环境变量，否则报 `Authentication required`
- 会话语义：**不 resume 桌面会话**（实测目录编码不一致 `c-sac` vs `C-sac`，且 resume 重放整份 transcript），改用 `baton-<taskId>` 独立 session id，一个任务一条会话

### 3.2 dsh（走本地 Web API —— 已实现，ACP 方案作废）

**两轮修正**：

1. ~~"dsh 是终端型、走 PTY"~~ → 错。它是 DeepSeek Harness，没有 TUI。
2. ~~"走 ACP（`dsh --profile acp`）"~~ → **不采用**。ACP 起的是独立运行时，写进独立 profile，**桌面端窗口看不到**，违背「同会话」目标。

**最终方案：直接调 dsh 的本地 Web API** —— 浏览器 UI 走的就是这条路：

| 项 | 内容 |
| --- | --- |
| 写 | `POST /api/session/prompt` → `accepted: true` |
| 读 | `session/events` / `session/state`，或直接读 `session.v4.jsonl.zstd` |
| 鉴权 | 启动输出的一次性 token → `Set-Cookie`（HttpOnly，30 天） |
| 实现 | `src/channels/dsh-web/`，自管实例，端口 3081 |

**关键约束：写句柄独占**。桌面端持有的会话，Baton 写会收到 `session/writer-held`，只能 `session/create` 开自己的会话。所以：

- ✅ 「同一份存储、各自会话」成立
- ❌ 「Baton 发 → 桌面端同一个窗口里看到」仍不成立（除非 Baton 接管写权，桌面端就没法写了）

**实测（2026-12-08）**：`send` 7 秒返回 `{"mode":"web","accepted":true,"sessionId":"session-a1b173e1-…"}`，会话目录 `~/.dsh/sessions/--C-Users-admin-.dsh-profiles-desktop--/session-a1b173e1-…` 确实落盘。

### 3.3 DataLens（最难）

- 无 CLI、无 ACP，Electron 桌面端
- 只有两条：CDP（须带 `--remote-debugging-port` 启动，且需 `Input.insertText`）或剪贴板
- 建议维持剪贴板，不为此改动目标应用的启动方式

## 4 实施路线

| 优先级 | 事项 | 状态 | 验收 |
| --- | --- | --- | --- |
| **P0** | ACP client 对接 `codebuddy --acp` | ✅ **已完成 12-08**（ADR-026） | 握手、新会话、流式回复、权限拒绝全部实测通过 |
| **P2** | dsh Web 通道（`POST /api/session/prompt`） | ✅ **已完成 12-08** | 发送 `accepted:true`、会话落盘、进程树可回收 |
| P0b | ACP 回复回灌到消息流 | ⏳ 待做 | 需事件缓冲 + 前端合并；当前只提示「已投递」 |
| P1 | `-p` 一次性派发 | 未做 | 结构化结果 + 可取消 |
| P3 | 剪贴板 UX 打磨 | 未做 | 复制成功提示 + 一键聚焦目标窗口 |
| P4 | CDP（datalens，可选） | 未做 | 仅当必须插话到已开窗口 |

## 3.4 接入形态：谁才是「插件」

三件容易混淆的事，必须分层说清：

| 层 | 对象 | 是否插件 | 依据 |
| --- | --- | --- | --- |
| **Baton 侧接入** | codebuddy、dsh | **都不是** | 两者都是内置 `src/channels/acp/` 通道，只是 spawn 的命令不同（`codebuddy --acp` / `dsh --profile acp`），共用一套 Channel 接口 |
| **目标工具侧** | codebuddy | **不是** | `--acp` 是 CLI 内置启动开关，进程本身就是 ACP server（`--help` 里与 `--serve`、`--print` 并列） |
| **目标工具侧** | dsh | **是** | `@deepseek-ai/dsh-acp-app` 是 Cordis **profile bundle**（带 `cordis.patch.yml`），要在 profile 的 bundles 里组装后才生效 |
| Baton 自己的插件体系 | `plugins/workbuddy-uia` | 是（独立进程） | 走 ADAPTER-PROTOCOL，与通道层无关；本次未使用 |

**关键结论**：`dsh --help` 里没有 ACP 子命令，因为 *「SDK and ACP are profiles, not separate public bins」*。ACP 对 dsh 而言是**一套可选装配的 profile**，不是命令行开关——这也是为什么它必须 `--profile acp` 才启动。

**但 ACP 最终没被采用**：它起独立运行时，写进独立 profile，**桌面端看不到**。要"同会话"只能走 Web API（见 §3.2）。「插件」这个描述对 dsh-acp-app 成立，但对最终方案不适用。

**环境前置（dsh 通道启用条件）**：

1. 安装 CLI：`npm i -g @deepseek-ai/dsh`（或 `npx @deepseek-ai/dsh`，但 npx 会包一层，不建议用于 stdio 长连接）
2. 派生 acp profile 到 `$DSH_HOME/profiles/acp`（`dsh --profile acp --from-default-profile`，确切语法待本机验证）
3. 确保该 profile 的 bundles 含 `@deepseek-ai/dsh-acp-app`
4. `dsh --profile acp --help` 应打印帮助并退出，**不占 stdin/stdout**；随后才能真正起 ACP

未满足时，通道会自动降级剪贴板，不会卡住用户。

## 5 红线

1. 不做合成输入注入（ADR-016 已否决）
2. 不默认开启调试端口（ADR-012）
3. PTY / 原生模块**不进主进程依赖**，只做可选插件
4. 发送必须可取消、有超时；失败**不自动重试**（避免重复投递）
5. 发送内容不回显到「事实层」，只走会话通道

## 6 待拍板

1. 是否接受「为 CLI 单独登录一次 ACP」这个前置？
2. dsh 的 PTY 插件是否值得引入原生模块？
3. DataLens 是否明确止步剪贴板？
