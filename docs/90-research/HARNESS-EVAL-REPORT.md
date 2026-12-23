# Harness 评估报告（离线基线；真实 provider 评测待运行）

| 项 | 内容 |
| --- | --- |
| 文档编号 | R-006 |
| 版本 | V0.1 |
| 状态 | 部分完成（2026-12-21；离线与确定性桩验证通过，真实 provider 评测待配置模型后运行） |
| 最后更新 | 2026-12-21 |
| 依赖文档 | `../60-harness/PLAN.md`、`../60-harness/DESIGN.md`、`../90-research/HARNESS-SOURCES.md` |

## 1. 本次已完成

- **任务集**：`apps/desktop-go/testdata/agent/eval/tasks.json` 共 20 个任务，覆盖只读问答、单/多文件编辑、补丁原子性、危险命令拒绝、审批拒绝、长上下文压缩、溢出恢复、技能/记忆、提问澄清、todo 与 Explore 子代理；`internal/agent/eval` 校验 schema/唯一 id/预算。
- **确定性验证**（无真实模型网络）：
  - 事件日志 append/read/seq/截断恢复/用量汇总；
  - Provider：脚本桩 + OpenAI-compatible SSE 解析（文本/工具参数增量/usage/重试/上下文超限分类/取消）；
  - Loop：单轮、工具调用→结果→继续、输入队列（steer/followup）、取消、maxSteps、旧会话消息迁移、压缩前摘要、provider 溢出恢复、Explore 子代理隔离与禁止递归；
  - 上下文：L0–L7 装配、注入顺序（动态段位于最后一条 user 前）、AGENTS.md 层级与 override、记忆去重/selector 阈值（>12 才启用、最多 5、允许空集）、技能目录与按需加载、子代理跳过 L1/L3/L4、装配字节确定性；
  - 压缩：0.8 前确定性清理（保留最近 5 条 + 剪枝 8192→4096+1024）、摘要更短校验/重试/3 次熔断、不拆 tool 对、retained 输出、rapid-refill 保护、溢出阶梯（trim→reset→clean fail）、0.7 提前摘要可选配置；
  - 工具与安全：13 个工具（10 首版 + skill/memory_recall/explore）、只读并行/写串行、输出截断+spill、路径穿越/符号链接拒绝、apply_patch 多文件原子与失败回滚、exec policy 规则/项目只收紧、审批 fail-closed 与 always 白名单、沙箱拒绝→审批→提权重试一次、HTTP 审批 API 端到端（allowed/rejected）、SSE 事件流、使用 OpenAI-compatible mock 的 server 端到端（read_file 工具调用→结果回填→最终回复）；
  - 前端：`scripts/check-harness-agent.mjs` 10 项检查（乐观消息、流式 delta、工具卡片、审批、压缩状态、turn 收尾、取消与 followup、重复 startRun 拒绝）+ `check-editor` 138 项 + UI tsc。
- **fs 安全**：`go test ./...` 全部通过（含原有 fs/golden 测试与新增 agent 包测试）。

- **追加离线验证（2026-12-22）**：记忆写入/规则与混合提取/模型提取/filter、确定性 dream（去重、包含合并、pinned 保护、过期归档、跨作用域、数量上限、索引重建）、模型 dream 提案、MaybeDream 节流、memory_save 工具与 loop/server 端到端均通过单测；真实 provider 下 hybrid/模型 dream 的误提取率与收益仍待 eval。

## 2. 尚未完成（需真实模型环境）

| 项 | 原因 | 建议 |
| --- | --- | --- |
| 真实 provider eval（20 任务） | 当前环境未配置可用的 `BATON_HARNESS_MODEL` / `BATON_HARNESS_API_KEY` | 配置环境变量后逐任务运行，记录成功率、tokens/任务、步数、压缩次数、审批数/误报、工具失败率 |
| 参数扫频（记忆 k{0,2,3,5,8}、0.7 vs 0.8、保留尾部 16/20%、pruner 阈值） | 依赖真实 provider 成功率 | 用同一任务集 A/B，写回默认值 |
| 无提醒 vs 可选 0.5/0.6 提醒对照 | 当前默认不注入；保留为后续可选实验 | 无收益则不再实现 |
| Windows OS 级沙箱 | v1 诚实上报 `partial`（路径策略） | 评估 restricted token/ACL 方案 |

## 3. 运行方式

```bash
# 离线验证（不需要模型）
cd apps/desktop-go && go test ./...
cd ../.. && npm run check && npm run verify:go && npm run build:desktop

# 真实评测（配置模型后；示例为 OpenAI-compatible 环境变量）
BATON_HARNESS_MODEL=<model> BATON_HARNESS_API_KEY=<key> BATON_HARNESS_BASE_URL=<url> \
  go test ./internal/agent/eval/   # 任务集 schema/加载；真实执行器待补 CLI 入口
```
