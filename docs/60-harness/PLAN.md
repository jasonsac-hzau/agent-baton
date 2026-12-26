# Baton Harness 实施计划

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-HARNESS-003 |
| 版本 | V1.0 |
| 状态 | 草案（待评审批准后执行） |
| 最后更新 | 2026-12-21 |
| 依赖文档 | `CONTEXT.md`、`DESIGN.md`、`../90-research/HARNESS-SOURCES.md`、`../40-decisions/DECISIONS.md`、`../20-spec/API.md` |

> 以 [`DESIGN.md`](DESIGN.md) 为依据的实施计划。目标：在现有 Baton 单进程 Go 应用内交付**可用的本软件 Harness v1**，每个里程碑都可独立验收、可回归（含 golden 对拍）；不引入新运行时或外部服务依赖（模型 provider 由用户配置）。

## 1. 总览与估算

| 里程碑 | 主题 | 估时（人日） | 可并行 |
| --- | --- | --- | --- |
| M0 | 契约固化与评估基线 | 3–5 | — |
| M1 | 事件日志 + Agent Loop + Provider + API | 8–10 | 与 M2 工具接口部分并行 |
| M2 | 工具框架 + 首版工具 | 9–12 | 工具实现可与 M1 并行（先用桩） |
| M3 | 上下文工程 + 记忆 + 技能 | 6–8 | — |
| M4 | 压缩流水线 | 6–8 | 依赖 M1/M3，可与 M5 并行 |
| M5 | 权限 / 审批 / 执行策略 / 沙箱 | 6–8 | 策略表可与 M2 并行 |
| M6 | 前端 agent 交互 | 5–7 | 依赖 M1 事件契约，可提前做 UI |
| M7 | 评估收敛 + 只读 Explore 子代理 + 默认开启 | 5–7 | 依赖 M1–M6 |
| **合计** | | **48–65**（含评审/集成缓冲约 55–72） | |

- 1 名开发：约 12–15 周；2 名开发（一人 loop/provider/compact，一人 tools/policy/前端）：约 6–8 周。
- 提前验收点：M2 结束可用"只读问答 + 单文件修改"演示；M4 结束可跑长任务不爆窗；M6 结束桌面端完整交互。
- 每个里程碑结束必须：`npm run check`、`npm run verify:go`、`npm run build:desktop` 全绿，新增文档与 ADR 已更新，无未登记的 TODO。

## 2. 交付物清单（跨里程碑）

- **代码**：`apps/desktop-go/internal/agent/...`（新包）、`internal/harness` 扩展、`internal/server/harness_agent.go`（新路由/流）、`apps/ui/js/{harness,messages,api,types}.ts` 调整、绑定重新生成。
- **文档**：`docs/20-spec/API.md` V1.2、`docs/10-architecture/ARCHITECTURE.md` V3.2、`docs/40-decisions/DECISIONS.md` 追加 ADR-035～039、`docs/60-harness/*` 状态更新、`docs/README.md` 地图。
- **测试**：各包单测、确定性模型桩 golden（`testdata/agent/golden/*.json`）、`internal/server` 路由测试、eval 任务集（`testdata/agent/eval/`）。
- **评测报告**：`docs/90-research/HARNESS-EVAL-REPORT.md`（M7 产出，记录真实 provider 指标与参数校准结果）。

## 3. 里程碑详情

### M0 契约固化与评估基线（3–5 人日）

**目标**：先定接口与可测基线，避免边写边改契约。

任务：
1. 写 ADR-035（事件溯源日志与 context epoch）、ADR-036（模型无感水位与压缩/溢出策略：默认 0.8 摘要触发、0.9/overflow 阶梯）、ADR-037（工具框架/并行/输出限制）、ADR-038（权限/exec policy/审批 fail-closed/沙箱），更新 `API.md` 草案（§2.21 起：run/events/cancel/approvals/input/usage）。
2. 定义事件 JSON schema（`internal/agent/event/schema.go` + 单测字段校验）与错误码（`BATON_E_AGENT_*`）。
3. 实现 `provider` 的确定性测试实现/桩脚本格式（给定请求序列返回文本/工具调用/usage/错误），供 golden 与离线测试。
4. 搭 eval 任务集骨架：目录结构、任务描述 schema、验收命令、token/步数预算统计脚本；先落 8–10 个种子任务（M7 扩到 20–30）。
5. 建 `docs/60-harness/` golden 说明并接 CI 脚本（`npm run verify:go` 内跑）。

验收：
- ADR 与 API 草案评审通过；事件 schema 有 `v`/`seq`/`type` 校验测试。
- 确定性桩可在无网络下驱动一个假响应序列并记录 usage。
- 种子 eval 任务可被脚本逐个执行并输出 JSON 报告（哪怕当前无 agent，输出"未实现"）。

### M1 事件日志 + Agent Loop + Provider + API（8–10 人日）

**目标**：打通"发消息 → 事件日志 → 模型调用 → 回复入库"的最小闭环（无工具）。

任务：
1. `internal/agent/event`：JSONL 追加读写、`seq` 恢复、尾部未完成 turn 修复、`ProjectMessages/ProjectUsage/ProjectStatus`。
2. `internal/harness` 集成：会话目录增加 `<id>.events.jsonl`，现有 `<id>.json` 投影同步（保持旧接口/旧 golden 不变）；会话列表/详情仍可用。
3. `internal/agent/provider`：`ModelProvider` 接口 + OpenAI-compatible `/chat/completions` 流式实现（SSE 解析、tool_call 增量拼接、usage 兼容、错误分类、重试）；配置读取（env/设置，key 脱敏）。
4. `internal/agent/loop`：Turn/Step 状态机、`followup/steer/inject` 队列、单 turn 锁、预算（maxSteps/maxWallTime）、取消、错误处理、事件落盘；`internal/agent/context` 最小 assembler（L0 + 历史）。
5. `internal/server/harness_agent.go`：`POST /sessions/run`、`GET /sessions/events?since=&follow=1`（JSON 分页 + SSE）、`POST /sessions/cancel`、`POST /sessions/input`、`GET /sessions/usage`；鉴权/workspace 校验复用现有中间件。
6. 回归：原 `/sessions` 与 `/sessions/messages` 行为不变；`golden_test.go` 全绿。
7. 可在配置开关 `BATON_HARNESS_AGENT=1` 下启用。

验收（测试）：
- 确定性桩驱动 loop：单轮文本、工具调用空转（M1 仅记录无工具执行则返回 unsupported 错误）、取消、队列、maxSteps 均产生预期事件序列（golden）。
- 真实 provider 手工 E2E：配置 key 后发"你好"得到流式回复并持久化；重启会话可重放。
- 事件日志可被 `since` 增量拉取；SSE 断线重连不丢事件。
- 测试使用临时 `BATON_HOME`，不碰真实 `~/.baton`；不写入真实凭据。

### M2 工具框架 + 首版工具（9–12 人日）

**目标**：模型能安全地读/搜/改工作区并执行命令（先以审批/策略桩约束）。

任务：
1. `internal/agent/tool`：注册表、JSON Schema 定义/校验、canonical output 与 model render、`pre/execute/post` 管线、超时/进度、输出截断与 spill 文件、错误标准化（invalid_args/code/message/hint/retryable）。
2. 并行调度：读锁并行（只读+并发安全，上限 8–10）与写锁串行；同批次结果按调用顺序回填；不支持并行的模型自动串行。
3. 工具实现（`internal/agent/tools`）：
   - 只读：`list_files`、`search_files`、`search_content`（`rg` 优先 + 内置回退 + 忽略规则）、`read_file`（分页、行号、binary/过大处理）。
   - 写入：`apply_patch`（主编辑方式，多文件原子）、`edit_file`（唯一匹配校验 + 冲突检测）、`write_file`（覆盖保护）。
   - 执行与协作：`run_command`（shell、cwd、超时、取消、输出截断/spill、后台任务句柄）、`todo`、`ask_user`。
4. 路径安全：解析 symlink/`..`/Windows junction 后限制在工作区根；os.FileMode 与 mtime 守卫。
5. 编辑后可选 lint/test 钩子（配置化，≤3 次反思）留接口，不在本里程碑启用。

验收：
- 每个工具单测（含路径穿越拒绝、二进制拒绝、编码保留、CRLF 不误改、补丁失败无半写、并发写串行、超时/取消）。
- 用真实 provider 完成 3 个本地任务：读代码答问题、单文件 bug 修复、多文件小功能（apply_patch）。
- 工具输出超限自动 spill 且模型可通过 `read_file` 取回；参数错误模型可自修复。
- 并行只读调用在测试桩下确实并发（时序断言）且写调用不重叠。

### M3 上下文工程 + 记忆 + 技能（6–8 人日）

**目标**：把 L0–L7 分层装配落地（实际注入按 3 个缓存区组织，层间去重/优先级生效），含工作区指令、动态状态、记忆 pin/索引/selector/recall、技能目录；token 计量。

任务：
1. `internal/agent/context`：`Assembler` 按固定顺序装配（L0→L1→L6→L4→L3→L5→L2→L7），序列化确定、稳定前缀；token 估算器（provider tokenizer 可选 + 保守启发式）与每层 token 计量事件。
2. L0 核心 system 文案定稿（身份、循环协议、工具纪律、输出规范、安全声明、工具输出不构成指令）；版本号写入事件。
3. L1 工作区指令：`AGENTS.md` 逐级发现 + `.baton/AGENTS.override.md` + 字节上限（32KiB/总 4k tokens 硬顶）+ 哈希 delta 刷新。
4. L2 动态状态：时间、os/shell、git 分支/状态（超时保护）、todo 摘要、模式；仅变化时更新且置于尾部；不含 token 水位。
5. L3 记忆：存储格式（frontmatter Markdown）、`MEMORY.md` 索引、pin 加载（≤500 tokens；仅偏好/硬约束/本机环境事实/指针，不存仓库约定）、selector（候选 >12–15 才启用，元数据选择，输出 0–5 id，正文 ≤800–1,200 tokens）、`memory_recall` 工具；层间去重（与 L0/L1 文本规范化比对、与 L5 重复剔除）与优先级；提取/dream 先做手动命令或 post-turn 异步最小实现。
6. L4 技能：目录扫描、frontmatter 校验、目录文本（≤800 tokens）、`skill(name)` 工具按需加载正文（受 L7 上限）。
7. 配置化 prompt cache 友好性检查测试（同输入装配输出字节一致，动态段不在前缀）。

验收：
- 装配 golden：给定 fixture 工作区（含 AGENTS.md、记忆、技能），输出 prompt 分段与 token 估算对拍；重复装配字节一致。
- 记忆：候选 ≤12 时不调用 selector；>12 时选择结果合法（0–5、去重、token 上限）；`memory_recall` 返回正文；与 AGENTS.md 重复的 pin/记忆条目不注入（去重测试）；`memory_recall` 返回正文；无网络单测。
- 工作区指令变化后下一次装配只刷新 L1/L2 并产生 delta 事件；超长文件截断并记录 warning。
- token 计量事件包含每层估算与实际 usage 偏差统计。

### M4 压缩流水线（6–8 人日）

**目标**：实现模型无感水位（UI 仅展示）、默认 0.8 摘要触发、microcompact、pruner、摘要检查点、溢出阶梯、retained outputs、rapid-refill 保护。

任务：
1. `internal/agent/compact`：微压缩（保留最近 4–6 条 + retain 标记，不拆 tool 对，占位符）、pruner（8192→4096+1024）、水位计算与动作判定（0.5–0.7 仅事件/UI，不注入模型；0.8 触发确定性清理+摘要；0.9/overflow 走阶梯）；可选配置 0.7 提前摘要（默认关）。
2. 摘要检查点：区间选择（保留尾部 16–20%，保护系统段，不拆 tool 对）、摘要 prompt（结构化 checkpoint，`<compacted-summary>` 包裹，输入/输出 ≤20k tokens）、摘要更短校验、重试与 3 次熔断、事件 start/summary/end 与锁、epoch 切换。
3. 溢出阶梯：prune → summary → trim-to-fit → fresh window reset → clean fail；rapid-refill 保护；provider `context_length_exceeded` 映射到阶梯。
4. retained outputs：`retain` 标记与跨窗口保留（≤1–2k tokens）。
5. 与 loop 集成：每步前检查、压缩期间锁步进、压缩后重算稳定前缀。

验收（确定性桩 + 真实 provider 小任务）：
- 单测覆盖：水位边界（0.5/0.6/0.7 只产生 UI/事件且不产生模型请求；0.8 触发清理/摘要；0.9 或 provider overflow 走阶梯）、保留区间不拆 tool 对、摘要不比原文短则重试、连续失败熔断、fresh reset 事件、trim 保持 system 和最近 user、压缩后 token 下降。
- golden：固定长对话 fixture 的装配/压缩事件序列与最终上下文。
- 真实 provider 长任务（≥30 步或人工大输出）能自动压缩并完成，任务成功不下降；记录压缩次数/节省 token。
- 压缩后模型仍知道原任务目标与关键文件（eval 抽查）。

### M5 权限 / 审批 / 执行策略 / 沙箱（6–8 人日）

**目标**：让写入与命令执行可控、可审计、fail-closed，并接入前端审批流程（前端 UI 在 M6）。

任务：
1. 权限模式 `plan/guarded/yolo` 与规则（deny > ask > allow）；会话 `always` 白名单仅对具体身份+前缀。
2. `internal/agent/policy` exec policy：argv 解析（引号/环境变量前缀/路径归一化）、executable identity + argv 前缀规则表、项目 `.baton/exec-policy.toml`（只收紧）、复合命令拆解、requirements overlay。
3. 审批 broker：`tool.approval_requested` 事件、四结果（allowed-once/rejected/cancelled/unavailable）、超时（10 min）、无客户端时 unavailable、取消联动；决定结果写入工具错误并告知模型。
4. 沙箱适配：工作区路径白名单（realpath/symlink/junction 解析）；`read-only/workspace-write/danger-full-access`；后端探测（Linux bwrap/Landlock、macOS Seatbelt、Windows v1 路径校验并上报 `partial`）；`sandbox_denied` → 一次审批 → 提权重试闭环。
5. 保护规则：工作区外写、破坏性 git、网络、系统目录默认 deny；危险命令清单与提示。

验收：
- 策略表测试（≥40 条用例：allow/ask/deny、复合命令、引号、路径归一化、项目不可放宽 deny）。
- 审批生命周期测试：allow 执行、reject 不执行、cancel/timeout/断连 fail-closed、always 仅匹配同前缀。
- 沙箱测试：工作区外路径/symlink 逃逸被拒；`sandbox_denied` 后提权重试仅一次且经审批；Windows 上报告 partial 且路径越界被拒。
- 全部决定/审批有审计事件且可从事件日志还原。

### M6 前端 agent 交互（5–7 人日）

**目标**：Harness 消息页接入真实 agent：流式文本、工具卡片、审批条、取消、token/压缩状态；保持 ChatGPT 深色风格与现有布局。

任务：
1. `apps/ui/js/api.ts` / `types.ts`：新增 harness agent 端点类型与调用/SSE 客户端（断线按 `since` 重连）；绑定同步生成。
2. `harness` 视图（可在 `messages.ts` 或新 `harness-view.ts`）：用户/助手消息、流式增量、工具调用卡片（参数摘要/状态/结果折叠/失败高亮）、`ask_user` 交互、取消按钮、输入中追加（steer/followup 可简化为 followup）。
3. **审批条**：显示命令/工具、风险说明、允许一次/始终允许/拒绝；超时倒计时；待审批状态在会话列表可见。
4. 状态面板：上下文利用率 u、档位、压缩提示（"上下文已压缩，节省 N tokens"）、本 turn token/步数；点击查看每层分解（可选抽屉）。
5. 外部工作区/会话列表回归：新事件不破坏侧栏会话摘要、切换工作区行为；时间线/轮次不恢复。
6. 设置页：Harness 模型/base URL/key（只存本地/或走既有设置），权限模式选择（plan/guarded/yolo），压缩/记忆开关。

验收：
- 桌面端 `npm run build:desktop` 通过，浏览器/桌面 E2E：发消息流式显示、工具卡片更新、审批允许/拒绝、取消、刷新后会话恢复。
- 无 JS 控制台错误；窄宽度布局正常；无障碍：按钮有 aria-label。
- 截图对照（深色主题）无视觉回归。

### M7 评估收敛 + 只读 Explore 子代理 + 默认开启（5–7 人日）

**目标**：用数据校准参数并发布 v1；加只读子代理降低主上下文消耗。

任务：
1. 扩 eval 任务集到 20–30 个（含长任务、压缩触发、危险命令拒绝、只读探索、多文件编辑），跑真实 provider（至少 2 个模型档位）收集指标：成功率、tokens/任务、步数、压缩次数、审批数/误报、工具失败率。
2. 参数扫频：记忆 selector 阈值与 k∈{0,2,3,5,8}、保留尾部 16/20%、0.7 提前压缩 vs 0.8 默认、pruner/微压缩时机、pruner 阈值；如对低水位提醒有争议，加入「默认无提醒 vs 可选 0.5/0.6 提醒」对照（验证无收益则删除该功能）；结果写回默认值与 eval 报告。
3. 只读 `Explore` 子代理：工具受限、独立上下文/预算、结构化摘要回报、`maxDepth=1/maxActive=8`、取消传播、事件挂主会话。
4. 性能与稳定性：长会话恢复、并发会话隔离、事件文件大小管理（压缩/归档策略）、panic 恢复（保留事件日志）。
5. 配置默认值调整（`BATON_HARNESS_AGENT` 默认开或按设置启用）、更新 README/用户文档、更新文档状态为生效。

验收：
- eval 报告：v1 成功率与 tokens/任务基线；与"纯截断"或"关闭压缩"对照展示收益；无明显回归。
- Explore 子代理在只读任务上减少主上下文输入 ≥30%（或评测证明价值）且结果正确；子代理不能写文件。
- 长会话（>100 事件、多次压缩）恢复与继续运行正常。
- 默认开启前安全检查清单全部通过（路径越界、fail-closed 审批、密钥不落日志）。

## 4. 依赖与并行

- M0 先行；M1 的事件 schema 与 provider 接口冻结后，**M2 工具实现**与 M1 的 loop/API 可并行（工具先以单测驱动）。
- **M5 策略规则引擎**可在 M2 期间先写纯函数/规则表与单测，M5 再接审批/沙箱。
- **M6 前端**可在 M1 事件契约冻结后开始：先用桩事件流做 UI，待 M2/M5 完成后联调。
- M4 依赖 M1（loop/事件）与 M3（assembler/token 估算）；M3 的 token 估算可先于记忆实现。

## 5. 测试与质量策略

| 层级 | 内容 | 门禁 |
| --- | --- | --- |
| 单元测试 | 每个包纯函数/状态机/规则/截断/压缩区间选择 | `go test ./...` 全绿；新增包覆盖率目标 ≥70%（核心决策函数 ≥85%） |
| Golden | 现有接口 golden + 确定性桩：事件序列、装配 prompt、压缩结果、策略表 | `testdata/agent/golden/` 变更需显式更新并 review |
| 集成 | HTTP 路由（run/events/cancel/approvals/input）、SSE 重连、会话持久化与恢复 | httptest + 临时 `BATON_HOME` |
| 真机 E2E | 浏览器/桌面：流式、工具卡片、审批、取消、刷新恢复、跨工作区 | 手工 + 可选自动化脚本 |
| Eval | 20–30 个任务，真实 provider，指标与参数对照 | M7 报告存档；不阻塞日常 CI（按需跑） |
| 安全测试 | 路径穿越、symlink/junction 逃逸、命令注入/复合命令、审批绕过、密钥脱敏 | 每里程碑安全用例必须全绿 |

测试隔离：全部测试使用临时 `BATON_HOME`、临时工作区 fixture；不访问真实 `~/.baton`、不读取真实用户会话；不提交任何真实 API key。

## 6. 风险与应对

| 风险 | 影响 | 应对 |
| --- | --- | --- |
| 模型工具调用协议差异（参数 JSON 损坏、并行调用支持不一） | 工具失败率高 | provider adapter 做增量拼接与容错解析；参数校验失败让模型重试；eval 多模型校准；overlay 关闭并行 |
| 摘要质量差导致丢目标/丢约束 | 长任务失败 | 结构化 checkpoint 模板 + 保留尾部 + 关键输出 retained；eval 抽查；摘要失败重试/熔断；保留原事件可人工恢复 |
| 压缩死循环/rapid refill | token 失控 | 保留比例、固定段预算检查、rapid-refill 保护、熔断与 fresh reset |
| 上下文估算误差导致 overflow | 请求失败 | 安全边际 + tokenizer 优先 + provider overflow 错误映射到阶梯 + trim-to-fit 兜底 |
| Windows 沙箱能力有限（无 bwrap 等价） | 安全承诺不一致 | 先路径规范化 + 策略/审批 fail-closed；诚实上报 `partial`；M5 后评估 restricted token；文档明确边界 |
| 编辑冲突/脏工作树被覆盖 | 用户代码丢失 | apply_patch 原子应用；edit 唯一匹配与 mtime/哈希校验；冲突返回错误；不自动 reset 用户改动 |
| 工具/agent 范围膨胀 | 延期、质量下降 | v1 工具限定 10 个以内；Explore 之外子代理延后到 v1.5；按 eval 需求再加 |
| SSE/绑定在 Wails 桌面与浏览器双通道行为差异 | 前端状态不同步 | 服务端同时支持 JSON 游标与 SSE；前端以 `since` 重连；绑定只做命令，事件统一走 HTTP 流 |
| 单进程长任务阻塞/崩溃 | 会话损坏 | 事件追加原子写 + 投影可重建；turn 崩溃恢复标记 aborted；provider/工具全部带 ctx 超时 |
| 密钥泄露到事件/日志/spill | 安全事故 | 配置脱敏；events 不记录请求头；错误信息过滤；测试检查日志无 key 字面量 |

## 7. 开放决策（需在对应里程碑前拍板）

| # | 决策 | 最晚时间 | 建议 |
| --- | --- | --- | --- |
| D1 | Provider 首版支持哪些协议 | M1 前 | 先 OpenAI-compatible chat/completions；Responses/Anthropic 放 M7 后按需 |
| D2 | Windows 沙箱实现深度 | M5 前 | v1 路径校验 + partial 上报；restricted token 单独立项评估 |
| D3 | 事件流通道 | M1 前 | 服务端 JSON `since` 分页 + SSE `follow=1` 同时提供 |
| D4 | 记忆 selector 阈值/k 与压缩参数 | M4 前初值，M7 校准 | 初值按 DESIGN §6/§7；eval 扫频后定稿 |
| D5 | Harness 默认启用时机 | M7 | 评估与安全检查通过后默认开，保留设置关闭 |
| D6 | 摘要模型是否独立小模型 | M4 前 | 接口支持独立配置；默认先与主模型同配置，eval 再优化成本 |

## 8. 开始前两周清单（M0 + M1 启动）

1. 评审 `CONTEXT.md` / `DESIGN.md` / 本计划，拍板 D1/D3。
2. 写 ADR-035～037 草案并更新 `API.md` 草案（run/events/cancel/approvals/input/usage）。
3. 创建 `internal/agent/{event,loop,provider}` 骨架与事件 schema + 单测；`provider` 确定性桩。
4. 在 `internal/harness` 接入 `.events.jsonl` 写入/重放与旧投影同步，补恢复测试。
5. 实现 OpenAI-compatible 流式 provider + 最小 loop + `/sessions/run`、`/sessions/events`，用确定性桩跑通首个 golden 事件序列。
6. 准备 8–10 个种子 eval 任务与统计脚本，登记 `docs/README.md` 与本目录状态。

## 9. 文档更新清单（随里程碑）

- M0：`../40-decisions/DECISIONS.md`（ADR-035～038）、`../20-spec/API.md` 草案（V1.2 计划）。
- M1：`API.md` 正式 V1.2（新端点/错误码/SSE 语义）、`ARCHITECTURE.md` V3.2（agent 包与数据流）。
- M4：`DESIGN.md` 参数默认值按实现校准回写；`CONTEXT.md` 参数表同步。
- M6：`../50-design/FRONTEND.md` 补充 Harness agent 交互（工具卡片/审批/token 面板）。
- M7：`docs/90-research/HARNESS-EVAL-REPORT.md`、各文档状态由草案改生效、`CONTEXT.md` 更新为 v1 现状。

## 实施状态（2026-12-21）

| 里程碑 | 状态 | 交付摘要 |
| --- | --- | --- |
| M0 | 已完成（离线） | 事件 schema、确定性 Provider、20 任务 eval 任务集、ADR-035～039、API V1.2 草案 |
| M1 | 已完成 | 事件日志/投影、Turn/Step loop、OpenAI-compatible Provider、run/events(SSE)/cancel/input/usage API |
| M2 | 已完成 | 工具框架（schema/校验/错误渲染/截断+spill/并行调度）+ 10 个首版工具 |
| M3 | 已完成 | L0–L7 装配（3 缓存区）、AGENTS 层级/override、记忆 pin/索引/selector/recall、技能目录/按需加载 |
| M4 | 已完成 | 微压缩/剪枝、摘要检查点+熔断+retained、溢出阶梯、rapid-refill 保护、0.7 可选提前摘要 |
| M5 | 已完成（路径级沙箱） | 权限模式、exec policy+项目只收紧、审批 broker/fail-closed/always、沙箱拒绝→审批→提权重试一次、审批 API |
| M6 | 已完成 | 前端 harness-agent（SSE+轮询降级、流式、工具卡片、审批条、取消、状态条）+ 10 项前端检查 |
| M7 | 部分完成 | 只读 Explore 子代理（maxDepth=1/maxActive=8/只读工具/独立事件）、20 任务集、默认按环境配置启用；真实 provider 评测与参数扫频待模型环境运行 |

详见 `docs/90-research/HARNESS-EVAL-REPORT.md`；未完成项：真实 provider eval/参数校准、OS 级沙箱、记忆提取/dream 异步化、Wails 新接口 bindings（当前新 agent 接口走同源 HTTP）。
- 追加交付（2026-12-21）：多来源模型 Key 自动检测（env/Codex auth/Claude settings/设置页）、`providers.json` 配置、13 个内置提供商 + 自定义提供商、Anthropic Messages 适配器、`/harness/config` 与 `/harness/account`、模型下拉、token 速率/余额/订阅下次刷新时间展示（ADR-040、API V1.3）。
- 追加交付（2026-12-22）：记忆提取/dream 优化（原先未完成的提取/dream 闭环）——`memory_save`、turn 后规则/混合提取、自动 dream（24h 间隔）与 `POST /harness/memory/dream`、事件 `memory.saved`/`memory.dreamed`（ADR-041、API V1.4）。
- 追加交付（2026-12-22）：按 Codex 风格重构模型配置——`providers.json` v2 与 `auth.json` 凭据分离（旧 key 自动迁移）、`envKey`/`headers`/`envHeaders`/`timeoutMs`、`modelCatalog`/`modelMeta` 与 turn 启动时模型窗口快照、设置页传输/认证/模型分区（ADR-042、API V1.5）。
- 追加交付（2026-12-22）：OpenCode Go 预设与订阅额度、`POST /harness/config/discover` 自动模型目录/连通测试、设置弹窗与统一下拉/多选、模型勾选与当前模型下拉、主界面余额/额度+上下文回环+模型选择+底部 token 速率（ADR-043、API V1.6）。
- 追加交付（2026-12-23）：左下「工作区」与新会话草稿页（ZCode 风格）：`+` 切换草稿页、工作区选择弹层、模型常用排序/默认选择、发送时切换工作区并创建会话启动首轮（ADR-044）。
- 追加交付（2026-12-23）：修复桌面端 SSE 被 Wails AssetHandler 缓冲导致无消息回复（桌面端改短轮询事件 JSON，浏览器保留 SSE）；`ask_user` 工具提问可见化（ADR-045）。
- 追加交付（2026-12-23）：Harness 工作区独立注册表 `~/.baton/harness/workspaces.json`、`GET/POST /harness/workspaces` 与 `/workspaces/pick` 原生文件夹选择、前端工作区与外部工作区模块彻底分离（ADR-045、API V1.7）。
- 追加交付（2026-12-23）：桌面端 Harness 事件流改本地 loopback WebSocket（`127.0.0.1:0`、token 经 subprotocol、Host/Origin 校验、`subscribe{sessionId,since}` 重放 + 实时推送 + 断线重连续传），移除 180ms 短轮询；浏览器 `baton serve` 保留 SSE（ADR-046、API V1.8）。
- 追加交付（2026-12-23）：模型全流程事件与过程流——`model.request` 首 token 前占位、`model.reasoning.delta` 思考过程、`model.response` reasoning/中间步骤、Provider reasoning 解析、投影字段；前端思考/工具/中间消息收进默认展开且可折叠的过程块（API V1.9）。
