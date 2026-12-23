# Harness 源码调研与引用索引

| 项 | 内容 |
| --- | --- |
| 文档编号 | R-005 |
| 版本 | V1.1 |
| 状态 | 生效（调研归档，2026-12-21） |
| 最后更新 | 2026-12-21 |
| 依赖文档 | `../60-harness/CONTEXT.md`、`../60-harness/DESIGN.md`、`../60-harness/PLAN.md` |

**目的**：记录 Baton 自研 Harness 设计所参考的 agent 源码位置、固定 commit、模块实现事实、Codex 借鉴取舍，以及 golden 对拍的做法。后续设计/实现若要引用某条外部结论，以本文的路径与 commit 为准；**只吸收机制与思路，不复制代码**（除明确许可并标注来源外）。

## 1. 调研源清单

所有开源仓库克隆在 Baton 仓库同级目录 `C:\Users\30299\.zcode\workspace\default\agent-research\`（不在 Baton git 内）。路径均相对于该目录。

| 目录 | 仓库 | 固定 commit | 日期 | 备注 |
| --- | --- | --- | --- | --- |
| `zai-org_ZCode` | `zai-org/ZCode` | `82a618d4` | 2026-12-07 | TS monorepo（`apps/zcode-cli/packages/*`）；同时参考本机 ZCode v4.2.0 |
| `deepseek-ai_deepseek-harness` | `deepseek-ai/deepseek-harness`（dsh） | `9e7a0955` | 2026-12-17 | MIT；Cordis 插件树；`packages/*` + `docs/subsystems/*`；本机 DeepSeek Harness 0.2.0-rc.2 |
| `openai_openai-agents-python` | `openai/openai-agents-python` | `c671013a` | 2026-12-19 | Python Agents SDK；`src/agents/*` + `docs/*` |
| `openai_codex_src` | `openai/codex` | `2a2b0416` | 2026-12-19 | Rust（sparse clone）；`codex-rs/core/src/*` |
| `Aider-AI_aider` | `Aider-AI/aider` | `5dc9490b` | 2026-05-22 | Python；`aider/*` |
| `SWE-agent_SWE-agent` | `SWE-agent/SWE-agent` | `3ea751c0` | 2026-07-16 | Python；`sweagent/*` + `config/*` |

本机闭源参考：

| 软件 | 版本 | 路径 | 说明 |
| --- | --- | --- | --- |
| WorkBuddy | 5.13.2 | `C:\Users\30299\AppData\Local\Programs\WorkBuddy\versions\5.13.2\resources\app.asar.unpacked\cli\product.json` | 仅读取产品配置/结构做指标对照；闭源，不复制内容 |
| DeepSeek Harness | 0.2.0-rc.2 | `C:\Users\30299\AppData\Local\Programs\DeepSeek Harness` | dsh 发行版参考 |
| ZCode | 4.2.0 | `C:\Program Files\ZCode` | ZCode 发行版参考 |

核对 commit：`git -C <目录> rev-parse --short=8 HEAD`。

## 2. 模块对比矩阵（实现事实）

| 模块 | ZCode | dsh (DeepSeek Harness) | OpenAI Agents SDK | Codex CLI | Aider | SWE-agent |
| --- | --- | --- | --- | --- | --- | --- |
| 循环 | `turn-loop.ts` 驱动多阶段 turn，TurnPhase 枚举（`agent/turn-state.ts:27`） | `ReactLoopAgent`：`kick() { while (await this.turn()) {} }`（`packages/core/agent-loop/src/agent.ts:111,271,315`） | `run.py` Runner 循环，`max_turns` 默认 10（`run_config.py:45`），turn resolution + 工具执行 | `run_turn`/step 采样，自动压缩钩子（`core/src/`） | `base_coder.py:876` 主循环；反思轮 `max_reflections=3`（:101） | `agents.py:390` run；格式错误重试 `max_requeries=3`（:158）；`forward_with_handling`（:1062） |
| 持久化/状态 | 会话消息 + 压缩边界（`compact/`） | append-only 事件日志是事实来源（`docs/subsystems/session.md`）；turn/step 事件 | Session 内存/sqlite/Responses 压缩会话（`memory/*.py`） | 历史存于会话 rollout；`context_manager/history.rs` 从历史派生模型输入 | `history.py` 摘要与消息历史 | 轨迹保存为 JSON，可恢复 |
| 上下文装配 | `context/builder.ts` 分 stable/dynamic 段并做 cache 边界；`context/sections/*`（identity/instruction-files/memory/skills） | system-prompt 分段可扩展（`docs/subsystems/system-prompt.md`） | instructions + input items，OpenAI 托管 | `context_manager/{history,updates,normalize,sampling}.rs` | repo map + 文件片段 | 单一模板 + history processors |
| 工作区指令 | 读取工作区/用户指令文件作为 section（`context/sections/instruction-files.ts`） | 指令文件段 | 由指令/上下文参数传入 | `agents_md.rs`、`agents_md_manager.rs`（层级合并/override/大小限制/刷新） | 约定文件 | 提示模板 |
| 记忆 | `memory/{extraction,dream}.ts` 抽取与整理，记忆 section | 有 memory 能力文档（未列为蓝本） | 无内置长期记忆 | 无自动记忆注入；AGENTS.md 承担项目约定 | 无 | 无 |
| 技能 | `context/sections/skills.ts:12` 技能目录 section | `packages/skill/skill/README.md` 技能注册与渐进披露 | 无 | 无独立技能系统（prompt/指令） | 无 | 无 |
| 压缩 | `compact/microcompact.ts` 保留最近 5 条工具结果（:12）；`compact/policy.ts` 200k 窗口、输出预留 32k/21k、buffer 13k、熔断 3 次（:6-16） | `compaction-basic`：threshold 0.8、retain 尾部 0.16（`config.ts:20,23`）；`<compacted-summary>` 摘要；tool-result pruner 8192→4096+tail 1024（README 表）；spill | `openai_responses_compaction_session.py` 服务端压缩阈值 10 | 双路径：本地摘要 `compact.rs`（`SUMMARY_PREFIX`、20k 上限 :73）；token-budget 新窗口重置 `compact_token_budget.rs:14-65`；retained outputs `compact_retained_tool_outputs.rs:10`；trim-to-fit `compact_remote_history.rs`；`token_budget` 提醒是默认关闭的可选 feature（`config/mod.rs:1354-1460`） | `history.py` 摘要 | history processors（`LastNObservations` 保留 last n=5，`history_processors.py:85`；`ClosedWindowHistoryProcessor` :215；轮询/清理） |
| 工具定义 | 内置工具 + 工具调度 | `defineTool`、canonical output、`timeoutMs`、`isConcurrencySafe`、pre/execute/post waterfall（`packages/core/tools/README.md`） | `tool.py` 函数工具、结构化输出、并行执行 | `tools/orchestrator.rs` + `tools/registry.rs` + 各 handler；严格 schema | 仓库编辑格式（diff/whole/udiff 等） | ACI 命令集（`tools/`） |
| 并行 | `tool/scheduler.ts`（topo + 并行组，最大并发 10） | 并发安全工具并行 | 支持并行工具调用（`tool_execution.py`） | `parallel.rs:59` `RwLock` 粗锁：可并行工具读锁、其余写锁；按调用顺序汇总 | 串行 | 串行 |
| 输出限制 | 工具输出预算/截断 | `compaction-tool-result-pruner` + `spill` 包（`maxInlineTokens`） | 无统一（由工具实现） | 工具结果进入历史后由 ContextManager/压缩处理 | repo map 预算 1024（`repomap.py:49`） | 观测截断与过滤 |
| 权限/审批 | `permission/service.ts` + `broker.ts`、`tool/executor/approval-gate.ts` | `docs/subsystems/approval.md`（allowed-once/rejected/cancelled/unavailable） | `human_in_the_loop.md`（中断/审批） | `tools/approvals.rs`、`sandboxing.rs`；审批结果与重试 | `--yes-always` 等开关 | 人工/自动确认 |
| 执行策略/沙箱 | 权限模式与规则 | `docs/subsystems/sandbox.md`：read-only / workspace-write / danger-full-access | `sandbox/`（本地沙箱 manifest/session） | `exec_policy/{executable_identity,model_policy,inheritance}.rs`；`tools/sandboxing.rs` + 沙箱拒绝重试 | 无 OS 沙箱 | 无 |
| 子代理 | `subagent/`（工具受限的探索子代理） | `docs/subsystems/subagent.md`：maxDepth=1、maxActiveSubagents=8 | handoffs / agents-as-tools / guardrails | `agent/control/api.rs`（`spawn/send/interrupt/list/ensure_child_loaded` 等）；`tools/handlers/multi_agents*`、`multi_agents_v2/wait.rs`（`wait_agent`）；`tools/multi_agent_tool.rs`（V2 catalog 覆盖） | 无 | 无 |
| 可观测/评估 | 会话/压缩事件 | 事件日志即 trace | tracing、guardrails | 事件流/rollout trace | `/lint` `/test` 反馈 | 轨迹日志、成本统计 |

## 3. 各 agent 关键源码锚点

### 3.1 ZCode（`zai-org_ZCode`）

- 架构总览：`docs/architecture/zcode-code-architecture-overview.md`
- 循环与阶段：`apps/zcode-cli/packages/core/src/runtime/methods/turn-loop.ts:72`；`.../agent/turn-state.ts:27`（`TurnPhase`: idle/processing_input/awaiting_model_response/streaming/scheduling_tools/executing_tools/aggregating_results/awaiting_permission/completing/error）
- 工具调度：`.../tool/scheduler.ts`（最大并发 10，拓扑 + 并行组）
- 上下文：`.../context/builder.ts`（stable/dynamic 段 + cache）；`.../context/dynamic-sections.ts`；`.../context/sections/{identity,instruction-files,memory,skills}.ts`
- 压缩：`.../compact/policy.ts:6-16`（`DEFAULT_COMPACT_CONTEXT_WINDOW=200_000`、`DEFAULT_AUTOCOMPACT_OUTPUT_RESERVE_TOKENS=32_000`、`PREFLIGHT_AUTOCOMPACT_OUTPUT_RESERVE_TOKENS=21_000`、`AUTOCOMPACT_BUFFER_TOKENS=13_000`、`MAX_CONSECUTIVE_AUTOCOMPACT_FAILURES=3`）；`.../compact/microcompact.ts:12-28`（`DEFAULT_MICROCOMPACT_KEEP_RECENT_TOOL_RESULTS=5`、`MICROCOMPACT_CLEARED_TOOL_RESULT_PREFIX`、阈值比例 0.9 等）
- 权限/审批：`.../permission/service.ts`、`.../permission/broker.ts`、`.../tool/executor/approval-gate.ts`
- 记忆：`.../memory/extraction.ts`、`.../memory/dream.ts`
- 技能：`.../context/sections/skills.ts:12`

**吸收**：microcompact 保留最近 5 条工具结果、连续压缩失败熔断、稳定/动态上下文分区、审批 gate 作为工具执行前独立层。

### 3.2 dsh / DeepSeek Harness（`deepseek-ai_deepseek-harness`，MIT）

- 架构：`docs/architecture.md`（Cordis 插件树、turn flow、事件总线）
- 文档子集：`docs/subsystems/{core,compaction,session,system-prompt,tools,sandbox,approval,persistence,skills,subagent}.md`
- 循环：`packages/core/agent-loop/src/agent.ts:111`（`ReactLoopAgent`）、`:271`（`kick`）、`:315`（`turn`）
- 压缩：`packages/compaction/compaction-basic/src/config.ts:20,23`（`DEFAULT_THRESHOLD_RATIO=0.8`、`DEFAULT_RETAIN_RATIO=0.16`）；`region.ts`（保留区间）；`summarizer.ts`（`<compacted-summary>`、CONTEXT CHECKPOINT COMPACTION 提示词）
- 剪枝：`packages/compaction/compaction-tool-result-pruner/README.md`（`thresholdChars=8192`、`headChars=4096`、`tailChars=1024`，按 Unicode code point 单趟收敛，无模型调用）
- spill：`packages/spill/spill/README.md`（`maxInlineTokens`，大输出落盘并返回引用）
- 工具：`packages/core/tools/README.md`（`defineTool`、canonical output、超时、并发安全标记、pre/execute/post waterfall）
- 系统提示：`packages/core/system-prompt/README.md`；`docs/subsystems/system-prompt.md`
- 沙箱/审批：`docs/subsystems/sandbox.md`、`docs/subsystems/approval.md`（结果闭集与拒绝语义）
- 子代理/技能：`docs/subsystems/subagent.md`（深度/并发上限）、`packages/skill/skill/README.md`

**吸收**：事件日志作为事实来源、turn/step 模型、压缩参数（0.8/0.16、剪枝 8192/4096/1024）、工具定义与 output 规范、spill 思路、审批闭集结果、只读探索子代理与深度/并发上限。**不吸收**：Cordis 插件树（v1 用 Go 接口即可）。

### 3.3 OpenAI Agents SDK（`openai_openai-agents-python`）

- 运行：`src/agents/run.py`、`docs/running_agents.md`（`max_turns` 语义，:27）；`src/agents/run_config.py:45`（`DEFAULT_MAX_TURNS=10`）
- 内部：`src/agents/run_internal/{run_loop,model_retry,tool_execution,turn_resolution}.py`
- 会话/压缩：`src/agents/memory/{session,sqlite_session,openai_responses_compaction_session}.py`（Responses 服务端压缩，阈值 10）
- 人机协同与编排：`docs/human_in_the_loop.md`、`docs/guardrails.md`、`docs/handoffs.md`、`src/agents/tool.py`、`src/agents/sandbox/`、`src/agents/tracing/`

**吸收**：`max_turns` 作为明确循环上限、模型/工具可重试错误分类、审批中断语义、工具执行与 turn resolution 分层。**不吸收（v1）**：handoff、guardrails 复杂策略、服务端压缩会话（仅可作 adapter 可选能力）。

### 3.4 Codex CLI（`openai_codex_src`）

- 上下文/历史：`codex-rs/core/src/context_manager/{history,updates,normalize,sampling}.rs`
- AGENTS：`codex-rs/core/src/agents_md.rs`、`agents_md_manager.rs`
- 本地摘要压缩：`codex-rs/core/src/compact.rs`（`SUMMARY_PREFIX` :72、`COMPACT_USER_MESSAGE_MAX_TOKENS=20_000` :73、摘要拼装 :426/:460、`build_compacted_history` 等）
- token-budget 重置：`codex-rs/core/src/compact_token_budget.rs:14-65`（不调用模型/服务端，安装 fresh context window，仍走 compaction 生命周期/hooks）
- 保留输出：`codex-rs/core/src/compact_retained_tool_outputs.rs:10`（`retain_across_windows`）
- trim-to-fit：`codex-rs/core/src/compact_remote_history.rs:112`（`trim_function_call_history_to_fit_context_window`）
- 并行工具：`codex-rs/core/src/tools/parallel.rs:59`（`parallel_execution: Arc<RwLock<()>>`；:347-355 可并行读锁/否则写锁）
- 审批与沙箱：`codex-rs/core/src/tools/approvals.rs`、`tools/sandboxing.rs`（拒绝→审批→重试）
- 执行策略：`codex-rs/core/src/exec_policy/{executable_identity,model_policy,inheritance}.rs`
- 子代理：`codex-rs/core/src/agent/control/api.rs`（`AgentControl`: `spawn/send/interrupt/list/ensure_child_loaded/...`）、`agent/control/execution.rs`（`max_threads` 准入限制）、`tools/handlers/multi_agents.rs`、`tools/handlers/multi_agents/`（`close_agent.rs`、`resume_agent.rs`）、`tools/handlers/multi_agents_v2/wait.rs`（`wait_agent`）、`tools/multi_agent_tool.rs`（Multi-Agent V2 目录/命名空间）
- 提示词参考：`codex-rs/core/prompts/*`（如 `gpt-5.2-codex_prompt.md`：优先 `rg`、`apply_patch`、保护脏工作树、破坏性命令需审批）
- 自动压缩与水位提醒：`protocol/src/openai_models.rs:506,623`（每模型可配 `auto_compact_token_limit`）；`config/mod.rs:1354-1460`（`TokenBudgetConfig`：`reminder_threshold_tokens: Option<i64>` 默认 `None`，`reminder_message_template` 有默认模板但仅在 feature 配置启用时使用；提醒属于可选 feature，不是核心默认行为）

**借鉴原则**：只吸收能提升成功率和成本效率的机制（见 §4），不照搬 Rust 工程规模/多模型提示词副本/远程压缩。

### 3.5 Aider（`Aider-AI_aider`）

- repo map：`aider/repomap.py:49`（`map_tokens=1024`）、`:103`（`get_repo_map`）、`:365`（tree-sitter tags/图排名、缓存）
- 主循环与反思：`aider/coders/base_coder.py:101-106`（`max_reflections=3`、`auto_lint=True`、`auto_test=False`）、`:876`、`:1150`（lint 钩子）
- 历史摘要：`aider/history.py`

**吸收**：repo map 的预算化符号摘要（M3 可选）、编辑后 lint/test 反思上限（配置化钩子，≤3 次）。

### 3.6 SWE-agent（`SWE-agent_SWE-agent`）

- 主循环与重试：`sweagent/agent/agents.py:158`（`max_requeries=3`）、`:1062`（`forward_with_handling`）、`:1265`（`run`）
- 历史处理器：`sweagent/agent/history_processors.py:85`（`LastNObservations`，保留最近 n=5 条观测）、`:215`（`ClosedWindowHistoryProcessor`）、轮询与标签清理
- ACI 工具与配置：`sweagent/tools/`、`config/sweagent_0_7/07.yaml`（WINDOW=100 等）

**吸收**：格式错误有限重试与历史处理器的确定性思路；**不吸收**：其 ACI 命令语法与专有配置格式。

### 3.7 WorkBuddy（闭源，仅配置观察）

来源：本机 `AppData/Local/Programs/WorkBuddy/versions/5.13.2/resources/app.asar.unpacked/cli/product.json`（CLI `@genie/agent-cli` 2.185.0）。仅作为产品指标与结构对照：

- `requestMaxStepLimit=100`
- `tokenUsageThresholds`：`inputTokens.preMessage=0.5`、`warning=0.6`、`critical=0.7`、`emergency=0.9`；另有 `compact.emergency=0.4`（deepseek 覆盖 0.5）、`summary.emergency=0.15`、`request.emergency=0.9`
- 21 个内置 agents（含 cli、general-purpose、compact、contextSummary、memorySelector、summaryGenerator、securityReviewer、autoModeClassifier、Explore、Plan 等）；`builtInAgentsName` 为 craft/ask/plan/debug/code-explorer
- 67 个 tools、133 个 prompt templates；`builtInSubagents.code-explorer` 使用只读工具集、`agentMode: agentic`、并行探索指引
- 记忆选择说明：最多选 5 条（`memory-selector-instructions`）

**吸收**：只读探索子代理分工；多档阈值的 UI/状态呈现可参考。**不照搬**：0.5–0.9 阈值含义与数值——闭源配置不能证明这些阈值会向主循环注入 prompt（可能只是 UI/预检/其他 agent 的阈值）；Baton 采用「水位模型无感、只驱动程序动作与 UI」的设计，默认 0.8 触发，由 eval 校准；也不照搬 67 工具/21 agents/133 prompts 的体量。

## 4. Codex 借鉴点：采纳 / 不采纳

| 编号 | Codex 机制 | 决定 | 理由（是否提高 harness 性能/质量） | Baton 落点 |
| --- | --- | --- | --- | --- |
| C1 | ContextManager 从历史派生模型输入、历史规范化 | ✅ 采纳 | 单一事实来源，避免 UI 状态与模型输入漂移；规范化利于缓存 | 事件日志 → ContextAssembler（M1/M3） |
| C2 | AGENTS.md 层级/override/大小上限/变更刷新 | ✅ 采纳 | 提供项目约定且不无限膨胀 prompt | L1 工作区指令（M3） |
| C3 | 本地摘要压缩：结构化 checkpoint、20k 上限、摘要比原文短、保留尾部、不拆 tool 对、pre/post hooks | ✅ 采纳（参数按 Baton 比例） | 长任务能继续且不丢任务目标；避免摘要膨胀 | §7.3 摘要检查点（M4） |
| C4 | token-budget 新窗口重置（不调用模型） | ✅ 采纳为溢出最后一级 | 最坏情况下仍能继续/干净失败，避免无休止重试 | §7.4 fresh window reset（M4） |
| C5 | retained tool outputs（`retain_across_windows`） | ✅ 采纳 | 关键工具结论跨压缩保留，减少模型重查 | §7.3 retained（M4） |
| C6 | trim-to-fit（丢旧历史保 system/尾） | ✅ 采纳为溢出第三级 | 无模型成本快速回到窗口内 | §7.4（M4） |
| C7 | `tools/parallel.rs` 粗粒度 RwLock 并行 + 顺序回填 | ✅ 采纳 | 只读工具并行降低延迟/步耗时，写操作串行保一致性 | §8.3（M2） |
| C8 | exec policy：executable identity + argv 前缀 + 继承/requirements | ✅ 采纳 | 规则可预测、可审计，比纯字符串前缀更难绕过 | §9.2（M5） |
| C9 | 沙箱拒绝 → 审批一次 → 提权重试；审批结果闭集 | ✅ 采纳 | 安全与可用性平衡；fail-closed 可审计 | §9.3/§9.4（M5） |
| C10 | 多子代理生命周期（spawn/send/interrupt/list/wait 等） | ⏸ 部分采纳 | v1 只需只读 Explore；完整生命周期对 v1 复杂度过高 | v1 只读 Explore（M7）；v1.5 再对齐生命周期 |
| — | 逐档 token budget 提醒（`features.token_budget` 的 reminder/fallback prompt） | ❌ 默认不启用 | 属于模型可见的 meta-prompt，可能诱导提前收尾/改变策略；Codex 自身也默认 `reminder_threshold_tokens=None` | 仅保留为 M7 eval 对照开关，无收益则删除 |
| — | 远程/服务端 Responses 压缩（`compact_remote_history.rs` 相关路径） | ❌ 不进核心 | 绑定特定 provider 服务端能力，破坏 provider 无关性 | 仅可作为 Responses adapter 可选能力 |
| — | Rust 多 crate / code mode / guardian 规模 | ❌ 不采纳 | 与 Baton 单进程 Go 架构不匹配，维护负担大 | 保持单 exe + 包级拆分 |
| — | 整份 per-model prompt 文件 | ❌ 不采纳 | 提示词分叉导致回归与维护成本；能力差异用 overlay 表达 | §6.6 小型 overlay + eval 验证 |
| — | 多模型/供应商专属 prompt 细节 | ❌ 不复制 | 以 Baton 自己的 L0 核心 + 评测校准为准 | §12 eval |

## 5. golden 对拍

**是什么**：用固定输入 + 已知正确的参照实现生成快照（golden），被验收的实现跑同一输入，对不可比字段（时间戳、绝对路径、游标、mtime）归一化后逐字段比较差异；差异必须显式解释/更新。用于防迁移漂移与行为回归。

**Baton 现有做法**（本次前后端对齐已完成）：

- `testdata/sessions/` 合成三工具会话 fixture；`scripts/dump-golden.mjs` 生成 `testdata/golden/*.json`（10 个读端点）；`internal/server/golden_test.go` 归一化时间/路径/游标/mtime 后逐字段对拍。
- 迁移到 Go 后所有 golden 通过，证明接口行为与旧 Node 参照一致。

**Harness 的用法**（写入 `DESIGN.md` §12 与 `PLAN.md`）：

1. **确定性模型桩**：脚本化响应（文本/工具调用/usage/错误/延迟），使 loop、压缩、工具调度无需网络即可重放。
2. **Golden 对拍对象**：事件序列（`type:seq` 投影）、ContextAssembler 输出（分段 + token 估算）、压缩后的上下文/摘要形状、策略决策表、审批状态机转移。
3. **不变量测试**（不依赖完整快照）：tool_call/tool_result 对完整、system 段永不进摘要、摘要 token < 被替换原文、压缩后估算 token 下降、写工具并行锁互斥、审批非 allowed-once 绝不执行。
4. **真实 eval**：20–30 个本地任务用验收脚本判定成功，统计 `tokens/resolved task`、步数、压缩次数、工具失败率、审批误报；参数（记忆 k、阈值、保留比例）用对照实验校准，结果记入 `HARNESS-EVAL-REPORT.md`（M7 产出）。

## 6. 引用与复核

- 本文事实均可在上述 commit 下按路径复核；若上游更新，先更新 commit 再改结论。
- 文档中的行号为该 commit 下的近似定位，用于快速跳转；以符号/函数名为准。
- 设计中引用的外部机制与决策对应关系见 `../60-harness/DESIGN.md` §14 逐行对账表。

## 7. 多来源模型 Key / 模型目录 / 余额与订阅刷新（2026-12-21 追加）

### 7.1 ZCode（`zai-org_ZCode`，commit `82a618d4`）

- `config/provider/zcode-builtin.json`（schemaVersion 1，revision 53）：`providerConfigRules.templateRules` 定义 37 个提供商模板（如 `zai-api`、`zai-standard-api`、`bigmodel-api`、`bigmodel-standard-api`、`moonshot-kimi`、`minimax`、`deepseek`、`qwen-alibaba-model-studio-cn/intl`、`openai`、`anthropic`、`google`、`openrouter`、`siliconflow-cn`、`xai` 等），含 `templateNameMap`、`access.type`（`api-key` / `zhipu-coding-plan-api-key`）、`api.type`（`openai-chat-completions` / `anthropic-messages` / `openai-responses` / `google-interactions`）、`api.baseUrl`、`builtinModelIds`。Baton 的内置提供商预设、base URL 与默认模型列表以此为源（Baton 仅实现 OpenAI-compatible 与 Anthropic Messages 两种协议）。
- `docs/settings-sync-provider-import.md`：ZCode 从其他 CLI 配置导入 provider 的来源与去重策略——Claude Code `settings.json`（`env.ANTHROPIC_BASE_URL`、`env.ANTHROPIC_AUTH_TOKEN`/`ANTHROPIC_API_KEY`、`model`）、Codex `config.toml` + `auth.json`（`OPENAI_API_KEY`）、OpenCode `opencode.json`。Baton 借其“从 `~/.codex/auth.json` 与 `~/.claude/settings.json` 自动检测 key/base”的思路（实现于 `internal/agent/providers/config.go` `readExternalAuth`），并加上环境变量与设置页优先级。
- `apps/zcode-cli/packages/adapters/src/model/workflow-model-failure-policy.ts:184-284`：额度重置时刻解析——`Retry-After` 优先，否则在错误原文含 `重置|reset` 时解析 `YYYY-MM-DD HH:MM:SS`（按 `+08:00` 北京时区），并限制合理窗口（过去 1 天 ~ 未来 35 天）；Baton `provider.ParseQuotaResetAt`/`ParseRetryAfter`/`IsPlausibleQuotaResetAt` 直接采用该规则并增加 RFC3339 支持。
- `packages/services/src/model-provider/zaiStartPlanBilling.ts`：Z.ai Start Plan 订阅账单接口（`plans[].entitlements/ends_at`、`balances[].remaining_units/period_end/expires_at`，按 `user_plan_id/plan_id` 关联并做过期归一化）。按用户要求，Baton **不展示订阅计划余量**，仅保留“下次刷新/重置时间”这一字段；也未接入其 OAuth 套餐账单接口。
- `apps/zcode-cli/packages/adapters/src/auth/coding-plan-api-key.ts`：Coding Plan API key 通过 OAuth access token 换取项目 PAT（`/api/auth/z/login`、project token client），属于订阅账号专用鉴权；Baton 当前只支持普通 API key + 外部 CLI 配置检测，未搬该 OAuth 流程。
- `apps/zcode-cli/packages/adapters/src/storage/session-store/repositories/usage.ts`：模型用量明细记录 `duration_ms`、`time_to_first_token_ms`、`input/output/reasoning/cache_creation/cache_read_tokens`、finish_reason 等；Baton 的 `model.response` 事件借鉴其耗时/速率思路，记录 `durationMs` 与 `tokensPerSecond`。

### 7.2 Codex（`openai_codex_src`，commit `2a2b0416`）

- `codex-rs/protocol/src/protocol.rs:2763-2855`：`TokenCountEvent` 携带 `rate_limits: Option<RateLimitSnapshot>`；`RateLimitSnapshot` 包含 `primary/secondary: RateLimitWindow{used_percent, window_minutes, resets_at}`、`credits: CreditsSnapshot{has_credits, unlimited, balance}`、`plan_type`、`limit_id` 等；`codex-rs/core/src/session/mod.rs:6712-6746` 在会话中记录并随 TokenCount 事件发给 UI。
- 现实源码中 rate-limit 头的解析/填充位于本稀疏克隆未包含的 provider crate；Baton 依据 `RateLimitSnapshot` 字段语义实现 `provider.ParseRateLimits`，解析 `x-codex-plan-type`、`x-codex-primary/secondary-{used-percent,window-minutes,resets-in-seconds,resets-at}`、`x-codex-credits-*` 响应头，映射为相同的窗口/计划概念，并用于订阅账号的下次刷新时间展示与事件 `rateLimits`。

### 7.3 Baton 取舍

| 能力 | 来源 | Baton 实现 |
| --- | --- | --- |
| 多提供商预设与模型 id | ZCode builtin provider config | `providers/presets.go`（13 个预设 + 自定义） |
| 多来源 key 自动检测 | ZCode settings-sync 文档 + 环境变量惯例 | `providers/config.go`：settings > env > codex-auth / claude-settings，脱敏返回、0600 保存 |
| 新协议支持 | ZCode `anthropic-messages` 预设 | `provider/anthropic.go`（Messages 流式、tool_use/tool_result、usage、重试） |
| 余额查询 | DeepSeek/OpenRouter/one-api 公开接口 | `providers/account.go`：DeepSeek `/user/balance`、OpenRouter `/key`、自定义中转 billing 接口 |
| 订阅刷新时间 | Codex `RateLimitSnapshot` + ZCode quota reset 解析 | `provider/ratelimit.go`：`x-codex-*` 头与 Retry-After/错误原文重置时间；只显示下次刷新，不显示订阅余量 |
| 用量/速率 | ZCode usage 记录字段 | `loop`：`durationMs`、`tokensPerSecond`；前端状态条显示 |
| 未搬 | ZCode 套餐 OAuth 账单接口、Coding Plan PAT；OpenCode/额外 CLI 配置导入 | 后续按需；不影响 API key 路径 |

