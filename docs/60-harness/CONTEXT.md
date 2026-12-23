# Harness 设计上下文（压缩交接包）

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-HARNESS-001 |
| 版本 | V1.0 |
| 状态 | 草案（供设计与实施评审） |
| 最后更新 | 2026-12-21 |
| 依赖文档 | `../10-architecture/ARCHITECTURE.md`、`../20-spec/API.md`、`../40-decisions/DECISIONS.md`、`DESIGN.md`、`PLAN.md`、`../90-research/HARNESS-SOURCES.md` |

> 本文是**压缩后的上下文交接包**：只保留继续设计/开发 Harness 所需的事实、已定决策、源码位置与待确认项。完整设计见 [`DESIGN.md`](DESIGN.md)，实施计划见 [`PLAN.md`](PLAN.md)，各 agent 源码证据见 [`../90-research/HARNESS-SOURCES.md`](../90-research/HARNESS-SOURCES.md)。

## 1. 一句话目标

为 Baton 自研**本软件 Harness**：一个面向当前工作区的本地编码/编排智能体，有事件溯源会话、显式 agent loop、分层上下文与三级压缩、小而可靠的受控工具集；先做"能稳定读改代码 + 可验证 + 可观测"的 v1，再扩展子代理与编排。**不复制某个现成 harness 的代码**，只吸收其被验证有效的机制。

## 2. 代码现状（2026-12-21）

### 2.1 已实现（前端与数据面对齐）

- **后端 `apps/desktop-go`**
  - `internal/harness/sessions.go`：本软件 Harness 会话存储 `~/.baton/harness/sessions/<id>.json`（原子写、id 白名单）。
  - `internal/server/harness.go`：`GET/POST /api/v1/harness/sessions`、`GET/POST /api/v1/harness/sessions/messages`；发送仅记录用户消息，**不调用模型**。
  - `internal/server/external.go` + 适配器 `ListSessions`：`GET /api/v1/external/workspaces?harness=`，外部工作区按 Harness 分组返回会话摘要。
  - 测试：`internal/harness/sessions_test.go`、`internal/server/harness_test.go`、`external_test.go`；旧 golden 对拍保持不变。
  - `apps/ui/bindings`：已用 Wails v3 重新生成（15 个 Service 方法），桌面数据面走 bindings，`/api/v1/fs/*` 走同源 AssetHandler。
- **前端 `apps/ui`**（ChatGPT 桌面端风格，TypeScript 源码 → tsc → `dist`）
  - 侧栏：工作区卡片 / 文件树（折叠）/ 消息传递（好友群聊、单聊）/ 功能模块（Harness 消息、路由推荐、外部工作区）/ 工作区与会话（按工作区分组，默认全展开，共享单一滚动条）/ 设置。
  - 文件树 + 右侧文件面板（标签、Markdown 预览/编辑、Prism 编辑器、`ifMtime` 保存、可拖分隔条）；保留 `code-editor.ts`、`editor/*`、`highlight.ts`、`markdown.ts` 核心。
  - 时间线 / 轮次页面已从前端移除（信息在群聊中体现）；后端 `/timeline` `/turns` 保留。
  - **Harness 当前仅到"会话/消息记录"层**：发送走剪贴板 + 记录用户消息；无模型调用、无 agent loop、无工具执行。
- **文档**：`API.md` V1.1（21 个方法-路由对）、`ARCHITECTURE.md` V3.1、ADR-033（Harness 会话）、ADR-034（外部工作区摘要）。
- **验证命令**：`npm run check`（tsc + 编辑器断言 138）、`npm run verify:go`、`npm run build:desktop`。

### 2.2 未实现（本设计要做的）

- Event-sourced agent loop（turn/step 状态机、流式、取消、重试、输入队列）
- 模型调用层 `ModelProvider`（工具调用协议、usage 统计）
- 上下文工程（分层 prompt、工作区指令加载、动态状态、记忆、技能目录、模型 overlay）
- 压缩流水线（microcompact、tool-result pruner、摘要检查点、溢出恢复、retained outputs）
- 工具框架与首版工具、权限/审批/执行策略/沙箱、spill
- 可观测与评估（token 分解、tracing、golden/eval 任务集）
- 前端 agent 交互（流式事件、工具卡片、审批、取消、token 使用展示）
- 子代理（v1 只读 Explore；其余延后）

## 3. 调研源码与固定引用

以下仓库克隆在仓库同级目录 `C:\Users\30299\.zcode\workspace\default\agent-research\`（**不在 Baton git 内**），按 commit 固定；详见 [`HARNESS-SOURCES.md`](../90-research/HARNESS-SOURCES.md)。

| 目录 | 仓库 | commit | 用途 |
| --- | --- | --- | --- |
| `zai-org_ZCode` | `zai-org/ZCode` | `82a618d4`（2026-12-07） | 上下文分层/cache、microcompact、权限审批、工具调度、记忆/技能 |
| `deepseek-ai_deepseek-harness` | `deepseek-ai/deepseek-harness` (dsh) | `9e7a0955`（2026-12-17） | 事件溯源、turn/step、插件 seam、压缩/剪枝/审批/沙箱最佳蓝本 |
| `openai_openai-agents-python` | `openai/openai-agents-python` | `c671013`（2026-12-19） | Runner/handoff/guardrail/tracing/sessions/HITL |
| `openai_codex_src` | `openai/codex` | `2a2b041`（2026-12-19） | 成品 coding agent：ContextManager、双路径压缩、token-budget 重置、retained outputs、exec policy、并行工具、AGENTS.md 管理 |
| `Aider-AI_aider` | `Aider-AI/aider` | `5dc9490`（2026-05-22） | repo map（tree-sitter + 预算 1024）、edit formats、lint/test 反思闭环 |
| `SWE-agent_SWE-agent` | `SWE-agent/SWE-agent` | `3ea751c`（2026-07-16） | ACI、history processors、成本/超时/格式容错、autosubmit |

本机闭源参考：WorkBuddy 5.13.2（`AppData/Local/Programs/WorkBuddy/versions/5.13.2/resources/app.asar.unpacked/cli/product.json`，CLI `@genie/agent-cli` 2.185.0）；仅作指标/结构参考，不复制内容。

## 4. 已定设计摘要（细节见 DESIGN.md）

| 主题 | 决定 |
| --- | --- |
| 状态模型 | **append-only 事件日志是唯一事实来源**；消息/UI/统计从日志派生；压缩/重置产生新 context epoch，原文不删。 |
| 循环 | 显式 turn/step 状态机；输入队列 `followup/steer/inject`；取消保留已流式输出；步数/时间/token 预算；压缩前后内部回调。 |
| 预算 | `usable = contextWindow - maxOutput - safetyMargin`；**水位只驱动程序动作与 UI，不向模型注入分档提醒**：默认 u ≥ 0.8 先做确定性 microcompact/pruner、不足则摘要压缩；u ≥ 0.9 或 provider overflow 走溢出阶梯（prune → summary → trim-to-fit → fresh window reset → fail）；0.5/0.6/0.7 仅 UI/事件；0.7 提前压缩为可选/eval 变体；maxSteps 默认 80；压缩失败熔断 3 次；rapid-refill 保护。 |
| 上下文层 | L0 核心 system ≤1.5k；L1 工作区指令（AGENTS.md 层级 + override + 字节上限 + delta 刷新）；L2 动态状态快照（仅变化时，200–600，不含水位）；L3 记忆（pin ≤500 + 索引 + 自适应 selector 0–5 条/token 上限 800–1200 + recall 工具）；L4 技能目录（≤400–800，正文按需加载）；L5 历史（最近尾部 + 摘要 + retained）；L6 工具 schema 仅当前可用工具；L7 单次工具结果 2–4k tokens 上限。**7 层是分析/预算分层，不是 7 段注入 prompt**；实际注入按 3 个缓存区：稳定前缀（L0+L1+L6+L4 目录）、半稳定（L3）、易变尾部（L2+L5+L7）。 |
| 记忆 | 固定 pin（仅用户长期偏好/硬约束/本机环境事实/指针，**不含仓库约定**；≤500）+ `MEMORY.md` 索引 + 仅当候选 >12–15 条时启用 selector（元数据选、允许 0 条、≤5 条、token 上限 800–1200）+ `memory_recall` 工具；异步提取/dream 整理；与 L0/L1/L5 去重；冲突按「L0 安全 > 当前用户指令 > L1 仓库指令 > L3 记忆偏好」处理。 |
| 压缩 | **L0 微压缩**：旧工具结果清空（保留最近 4–6 条 + `retain` 标记）；**剪枝**：>8192 字符保留头 4096 + 尾 1024 + marker；**L1 摘要**：0.8 触发、保留 16–20% 原文尾部、保护 system head、不拆 tool pair、摘要 < 原文、20k tokens 上限、结构化 checkpoint、compaction start/summary/end 事件 + 锁；**L2 溢出阶梯**：prune → summary → trim-to-fit → fresh window reset（无模型调用）→ 失败。关键工具输出可 `retain` 跨压缩保留（≤1–2k）。 |
| 工具 v1 | `list_files` / `search_files` / `search_content` / `read_file(offset,limit)` / `edit_file`（+ `apply_patch` 主编辑方式）/ `write_file` / `run_command` / `todo` / `ask_user`；后续 `skill`、`memory_recall`。类型化 schema；canonical output 与 model render 分离；pre/execute/post 管线；只读/并发安全并行（粗锁 + 并发上限 8–10），写操作串行；失败转结构化模型可见错误；输出截断 + spill 文件 locator；参数校验失败让模型修复。 |
| 权限/沙箱 | `allow/ask/deny` × 模式 `yolo/guarded/plan` × 项目规则 + 会话 always allow；**exec policy 按 executable identity + argv 前缀 + 继承/requirements overlay**；审批闭合结果 `allowed-once/rejected/cancelled/unavailable`（非 allowed-once 一律拒绝，fail-closed）+ 审计事件；**沙箱拒绝 → 审批一次 → 提权重试**；沙箱模式 `read-only / workspace-write / danger-full-access`，OS 后端（Windows ACL restricted token / bwrap·Landlock / Seatbelt）并上报 `full/partial`。 |
| 多智能体 | v1 只做 Read-only `Explore` 子代理；`maxDepth=1`、`maxActive=8`、完成通知；v1.5 再补 general-purpose / 生命周期对齐 Codex multi-agent v2（spawn/close/resume/list/followup/interrupt/stop/send_message）；handoff/workflow/teams 延后。 |
| 评估/可观测 | 会话日志即 trace；每层 token 分解；指标：tokens/resolved task、cached input 占比、compaction 次数、工具失败率、steps/task；20–30 个本地任务 golden/eval 集；记忆 k 与压缩阈值对照实验。 |
| 明确不借鉴 | Codex 远程 Responses 压缩（仅可做 provider 可选适配器）、Rust 多 crate/code mode/guardian、整份复制多模型 prompt、WorkBuddy 67 工具全盘照搬、v1 引入 Cordis 插件树。 |

## 5. 关键源码锚点（速查）

- **ZCode**：`apps/zcode-cli/packages/core/src/runtime/methods/turn-loop.ts:72`（循环）、`agent/turn-state.ts:27`（阶段）、`tool/scheduler.ts`（并行调度）、`context/builder.ts`（stable/dynamic + cache）、`compact/policy.ts:6-14`（200k 窗口/13k buffer）、`compact/microcompact.ts:12-28`（保留 5 条旧工具结果）、`permission/service.ts`、`permission/broker.ts`、`tool/executor/approval-gate.ts`、`memory/{extraction,dream}.ts`、`context/sections/skills.ts:12`。
- **dsh / DeepSeek Harness**：`docs/architecture.md`（Cordis、turn flow、事件）；`packages/core/agent-loop/src/agent.ts:111,271,315,423`；`packages/core/session/README.md` + `docs/subsystems/session.md`（事件日志）；`docs/subsystems/system-prompt.md`；`packages/compaction/compaction-basic/src/config.ts:20,23`（threshold 0.8 / retain 0.16）；`packages/compaction/compaction-tool-result-pruner/README.md`（8192/4096/1024）；`docs/subsystems/{tools,sandbox,approval,subagent}.md`；`packages/skill/skill/README.md`；`packages/spill/spill/README.md`。
- **OpenAI Agents SDK**：`src/agents/run.py` + `docs/running_agents.md:27`；`src/agents/run_config.py:45`（max_turns 10）；`src/agents/memory/{session,openai_responses_compaction_session}.py`；`docs/human_in_the_loop.md`；`docs/sandbox/guide.md`；`src/agents/tool.py`。
- **Codex**：`codex-rs/core/src/context_manager/{history,updates}.rs`；`agents_md.rs` / `agents_md_manager.rs`；`compact.rs:72-73`（SUMMARY_PREFIX、20k 上限）；`compact_token_budget.rs:14-65`（新鲜窗口重置）；`compact_retained_tool_outputs.rs:6`（retain_across_windows）；`compact_remote_history.rs:112`（trim-to-fit）；`tools/parallel.rs`、`tools/orchestrator.rs`、`exec_policy/`；`agent/control/{api,execution}.rs`、`tools/handlers/multi_agents*`、`tools/multi_agent_tool.rs`（子代理生命周期与 Multi-Agent V2）；`config/mod.rs:1354-1460`（`token_budget` 提醒为默认关闭的可选 feature，`reminder_threshold_tokens` 默认 None）、`protocol/src/openai_models.rs:506,623`（按模型 `auto_compact_token_limit`）；`prompts/gpt-5.2-codex_prompt.md`。
- **Aider**：`aider/repomap.py:49,103,365`（map_tokens=1024、tree-sitter tags、图排名）；`aider/coders/base_coder.py:101-106`（max_reflections=3、auto_lint/test）、`876`（run loop）；`aider/history.py`。
- **SWE-agent**：`sweagent/agent/agents.py:158,1062,1265`（max_requeries=3、forward_with_handling、run）；`sweagent/agent/history_processors.py:85-179`（LastNObservations 保留 last n=5、polling、tags）；`config/sweagent_0_7/07.yaml`（WINDOW=100）。
- **WorkBuddy**：本机 `product.json`：`requestMaxStepLimit=100`；`tokenUsageThresholds={inputTokens:{preMessage:.5,warning:.6,critical:.7,emergency:.9}, compact:{emergency:.4,deepseek:.5}, summary:{emergency:.15}, request:{emergency:.9}}`；21 个 agents（含 compact/contextSummary/memorySelector/securityReviewer/autoModeClassifier/Explore/Plan）；67 tools；133 prompts；`builtInSubagents.code-explorer`（只读工具集）；`memory-selector-instructions`（最多选 5 条）。

## 6. golden 对拍（本文档方法论基线）

- 定义：固定 fixture + 已知正确参照实现生成快照（golden），新实现跑同一 fixture，归一化不可比字段（时间、路径、游标、mtime）后逐字段比较。
- Baton 现状：`scripts/dump-golden.mjs` 生成 `testdata/golden/*.json`（10 端点），`internal/server/golden_test.go` 对拍；`testdata/sessions/` 合成 fixture。
- Harness 借鉴：除接口 golden 外，新增**确定性模型桩 + golden 轨迹/压缩摘要/上下文装配快照/策略规则表**回归；评估集以任务验收 + 不变量 + token/步数预算共同判定。

## 7. 关键参数默认值速查

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| maxSteps / turn | 80（配置 60–100） | 单 turn 最大模型步数 |
| 压缩触发 | 默认 0.8；0.7 可选/eval 变体；0.9 或 overflow 走阶梯 | 0.5–0.7 仅 UI/事件，不注入模型提醒 |
| 压缩保留尾部 | 16–20% 可用窗口 | 摘要压缩时原文保留比例 |
| 微压缩保留结果数 | 4–6（默认 5） | 最近工具结果原文数 |
| tool-result pruner | >8192 chars → 4096+marker+1024 | 无模型调用的头尾裁剪 |
| 摘要消息上限 | 20,000 tokens | 摘要 checkpoint 文本上限 |
| 压缩熔断 | 3 次连续失败 | 超过后走 fresh window reset 或失败 |
| retained 输出预算 | ≤1–2k tokens | 跨压缩保留的关键工具结果 |
| 记忆 selector | 0–5 条 / 800–1200 tokens | 仅候选 >12–15 条启用；允许选 0 |
| 工作区指令上限 | ≤2.5k tokens（~4k tokens 硬顶） | AGENTS.md 层级 + override |
| 工具并行 | max 8–10 | 只读/并发安全并行，写串行 |
| 单工具结果默认上限 | 2–4k tokens（~8–16k chars） | 超出头尾截断 + spill |

## 8. 待确认 / 需评审的开放项

1. v1 的模型接入先做哪个协议（OpenAI-compatible `/chat/completions` 或 Responses；Anthropic 是否同批）。
2. Windows 沙箱深度：v1 先 realpath + 审批/策略，还是同步做 Windows ACL restricted-token 后端（建议放 M5，先做策略与审批）。
3. 记忆 selector 启用阈值与最终 k：默认候选 >12–15 条启用、上限 5 条 / 800–1200 tokens，最终用 eval 扫 `k∈{0,2,3,5,8}` 校准。
4. 压缩阈值/保留比例是否需要按模型窗口分档（如 200k vs 1M）——建议先用统一比例；M7 eval 对比「默认 0.8」与「0.7 提前摘要」及微压缩时机后校准。
5. 前端流式通道：SSE 还是轮询事件游标（建议 `GET events?since=` 同时支持普通 JSON 分页与 SSE，前端后续决定）。
6. Harness 执行开关：M1–M5 期间默认关闭，配置/环境变量开启，达标后转默认。

## 9. 阅读顺序

本文件 → [`DESIGN.md`](DESIGN.md)（设计规范与逐行对账）→ [`PLAN.md`](PLAN.md)（里程碑与验收）→ [`../90-research/HARNESS-SOURCES.md`](../90-research/HARNESS-SOURCES.md)（源码证据与引用）。

## 实施状态（2026-12-21）

- M0–M7 代码与离线单测已完成并入库工作区（未提交 git）：新增 `internal/agent/{event,provider,context,loop,compact,tool,tools,policy,sandbox,memory,skills,subagent,eval}`、事件日志与投影、HTTP/SSE/审批接口、前端 `harness-agent.ts`；共 13 个工具（10 首版 + skill/memory_recall/explore）。
- 关键文档已同步：ADR-035～039、`docs/20-spec/API.md` V1.2、`docs/10-architecture/ARCHITECTURE.md` V3.2；评估记录见 `docs/90-research/HARNESS-EVAL-REPORT.md`。
- 真实 provider 评测与参数扫频待配置 `BATON_HARNESS_MODEL` / `BATON_HARNESS_API_KEY` 后运行；Windows OS 级沙箱仍为 `partial`（路径策略）。
- 验证命令：`npm run check`（UI tsc + 编辑器 138 项 + harness-agent 10 项）、`npm run verify:go`、`npm run build:desktop`。
- 追加（2026-12-21）：多来源模型 Key 自动检测/Provider 路由/Anthropic 适配/余额与订阅刷新时间/模型下拉（ADR-040、API V1.3）；配置存储 `~/.baton/harness/providers.json`，测试见 providers/provider/server 与前端 `npm run check`。
- 追加（2026-12-22）：完成记忆写入/提取/dream 优化（ADR-041、API V1.4）：memory_save 工具、规则/混合 turn 后提取、确定性+可选模型 dream（pinned 保护、去重/包含/过期/跨作用域/上限/索引重建）、自动 dream 间隔状态；事件 memory.saved/memory.dreamed；测试覆盖见 memory/loop/server 单测与前端检查。
