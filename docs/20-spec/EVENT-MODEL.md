# Baton 统一事件模型

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-002 |
| 版本 | V0.1 |
| 状态 | 待评审 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `API.md`（§4 Adapter）、`../90-research/SESSION-ARTIFACTS.md` |

信息流面板的全部数据都来自本模型。三个工具的原始格式差异只允许在 Adapter 内部消化，**前端不得出现任何工具特有的字段判断**。

## 1 事件结构

```ts
export type EventKind = 'mod' | 'read' | 'dec' | 'cmd' | 'ask' | 'reply' | 'fact';

export interface StreamEvent {
  seq: number;      // 工具内单调递增，用于游标与去重
  ts: string;       // ISO 8601 UTC，毫秒精度
  kind: EventKind;
  target: string;   // 相对项目根的 POSIX 路径，或命令首词；无则为空串
  summary: string;  // ≤ 60 字符，单行，无换行
  ref: string;      // 原始位置标识，如 "line:318" / "seq:42"
  agent: string;    // workbuddy | dsh | claude-code
  session: string;  // 会话 id
}
```

八个字段，不多不少。新增字段必须升 Adapter 协议版本。

`summary` 是唯一面向用户的长文本字段，它的质量决定面板可用性，因此有专门的生成规则（§5）。

## 2 kind 语义

| kind | 含义 | 典型来源 |
| --- | --- | --- |
| `mod` | 修改了文件 | 写文件类工具调用、文件变更快照 |
| `read` | 读取了文件或搜索 | 读文件、glob、grep 类调用 |
| `dec` | 做出判断或结论 | 推理片段、含决策标记的助手回复 |
| `cmd` | 执行了命令 | shell 类工具调用 |
| `ask` | 提问或请求确认 | 用户输入 |
| `reply` | 助手回复文本 | `message` role=assistant |
| `fact` | 与事实相关的动作 | 创建候选、确认、撤销 |

`dec` 与 `fact` 的区分：`dec` 是过程性判断，`fact` 是已经进入 Board 的结果。

## 3 判定优先级

**判定只用规则，不调用模型**。按顺序短路，首个命中即定：

```
1. 有工具调用记录
   ├─ 工具名在写白名单（Write/Edit/MultiEdit/NotebookEdit/apply_patch）→ mod
   ├─ 工具名在执行白名单（Bash/Shell/run_command）→ cmd
   └─ 工具名在读白名单（Read/Glob/Grep/LS/fetch）→ read
2. 无工具调用，role = user 且文本以问号结尾或含疑问词 → ask
3. 无工具调用，role = assistant 且命中决策标记词 → dec
4. 其余 message 类事件 → 丢弃，不进事件流
```

决策标记词表（首版 12 个，M0 用真实样本增删）：

```
决定 / 改用 / 不采用 / 否决 / 保留 / 方案 / 结论 / 因为 / 权衡 / 取舍 / 定为 / 不再
```

**实测结论（2026-12-06，真实 1225 行会话）：规则路线对 `dec` 不可靠，默认关闭。**

三轮调优记录：

| 规则 | dec 数量 | 准确率 | 问题 |
| --- | --- | --- | --- |
| 全部 reasoning 取首句 + 宽标记词 | 169 | 约 20% | 大量「现在写 parser.ts」类过程碎句 |
| 收紧到 12 字 + 决策标记词 | 9 | 约 45% | 漏判严重，真实决策被过滤 |
| 末尾优先 + 强决策词 | 109 | 约 20% | 推理里夹带文档草稿与代码，被误判为结论 |
| 只识别用户意图（USER_INTENT） | 26 | 约 65% | 仍混入列表项与规则引用 |

根本原因：agent 的 `reasoning` 里包含大量 Markdown 草稿、代码片段与自我对话，拆句后无法与结论区分。

因此 `dec` 默认不输出（`--with-dec` 可开启）。**决策信息应走事实层**：由 `capture` 产出候选事实、人工确认后入 Board，而不是在信息流里靠规则猜测。这是 ADR-002 的既有路径，不是新增机制。

## 4 三工具映射

### 4.1 WorkBuddy

来源：`~/.workbuddy/projects/<enc>/<session>.jsonl`，JSONL 未压缩，实测 9 类事件。

| 源 `type` | 目标 | 说明 |
| --- | --- | --- |
| `function_call` | `mod` / `cmd` / `read` | 看工具名，按 §3 白名单 |
| `function_call_result` | 不进事件流 | 作为前一条的 `ref` 补充，或直接丢弃 |
| `reasoning` | `dec` | 最可靠的一类，直接映射 |
| `file-history-snapshot` | `mod` | 文件变更，`target` 取变更路径 |
| `message` role=user | `ask` | 摘要取首句 |
| `message` role=assistant | **`reply`** | 摘要取首句；完整内容由前端按 seq 回查文件 |
| `context-usage` | 不进事件流 | 供 token 预算条使用 |
| `session-meta` | 不进事件流 | 会话元信息 |
| `acp-terminal-state` | 不进事件流 | 终端状态噪声 |
| `ai-title` | 不进事件流 | 会话标题 |

字段映射：`timestamp → ts`，`id → ref`，`seq` 由行号推算（文件按行追加，行号即序号）。

### 4.2 dsh

来源：`~/.dsh/sessions/<enc>/<session>/session.v4.jsonl.zstd`，zstd 压缩 JSONL。

| 源字段 | 目标 | 说明 |
| --- | --- | --- |
| `seq` | `seq` | 原生序号，直接用，无需推算 |
| `createdAt` | `ts` | 事件时间 |
| `type` / `kind` | `kind` | 需按 §3 判定，见 §6 待确认 |
| `cwd` + 路径字段 | `target` | 转为相对项目根的 POSIX 路径 |
| `role` + `text` | `summary` 来源 | 见 §5 |
| `turn` / `step` | 不进事件流 | 可作 `ref` 的一部分 |
| `delegationDepth` | 不进事件流 | 大于 0 表示子代理，折叠为一条 |

dsh 的 `seq` 是原生字段，游标用它，不需要字节偏移。

### 4.3 Claude Code

来源：`~/.claude/projects/<enc>/<session>.jsonl`，JSONL 未压缩。

| 源字段 | 目标 | 说明 |
| --- | --- | --- |
| `uuid` / `timestamp` | `seq`（哈希后取序号）/ `ts` | 无原生序号，用文件行号 |
| `message.content[]` 中 `type=tool_use` | `mod` / `cmd` / `read` | 看 `name` 字段，按 §3 |
| `message.role` | `ask` / `dec` | 按 §3 |
| `isSidechain = true` | 折叠 | 子代理分支，合并为一条「调用了子代理」 |
| `command` / `args` | `target` | 命令类事件用 |
| `cwd` / `gitBranch` | 上下文 | 不进事件流，用于作用域过滤 |
| `level` / `subtype` | 不进事件流 | 系统日志，噪声 |

`subagents/*.jsonl` 默认不单独展开，折叠进主流的一条事件。

## 5 摘要生成规则

`summary` 是唯一需要生成的内容，规则如下，按优先级取：

| 顺序 | 来源 | 处理 |
| --- | --- | --- |
| 1 | 工具调用的 `file_path` | 取相对路径，保留最多 3 段，如 `src/board/db.ts` |
| 2 | 工具调用的 `command` | 取首行，截断到 40 字符 |
| 3 | `reasoning` 或助手文本 | 取首个句子，截断到 60 字符 |
| 4 | 用户输入 | 截断到 60 字符 |
| 5 | 无可用内容 | 填 `kind` 的中文名，如「修改文件」 |

硬约束：

1. 单行，所有 `\n`、`\t` 替换为空格。
2. 长度 ≤ 60 个字符（按 Unicode 码点计，非字节）。
3. **绝不包含正文**。只允许出现路径、命令首行、句子级摘要。
4. 命中以下模式直接**整条丢弃**，不做脱敏替换：

```
sk- / ghp_ / gho_ / AKIA / xoxb- / -----BEGIN / ://[^/]+:[^@]+@ / password= / token=
```

宁可少一条事件，也不冒泄漏风险。

## 6 待确认项

以下三点尚未用真实样本确认，M0 第一周必须核实并回填本文档：

| 项 | 现状 | 影响 |
| --- | --- | --- |
| dsh 的 `type` 与 `kind` 字段枚举全集 | 只确认字段存在，未确认取值 | 判定规则可能需重写 |
| Claude Code 的 `type` 全集 | 只确认首行为 `mode` | 主流事件类型未知，映射可能需调整 |
| WorkBuddy 的 `reasoning` 是否含完整推理 | 已确认：`rawContent[0].text` 为完整推理文本 | 内容含大量草稿，`dec` 已默认关闭 |

已确认项（2026-12-06）：WorkBuddy 的 `type` 全集为 `function_call` / `function_call_result` / `reasoning` / `message` / `file-history-snapshot` / `session-meta` / `acp-terminal-state` / `context-usage` / `ai-title` 九类；`timestamp` 为毫秒整数；工具名与参数的键名分布已实测。

## 7 游标与增量

| 来源格式 | 游标编码 | 增量方式 | 失效判定 |
| --- | --- | --- | --- |
| JSONL（WorkBuddy / Claude） | `v1:b<byteOffset>` base64 | 从偏移处读到文件尾 | 文件大小小于游标偏移，或首行 hash 变化 |
| zstd（dsh） | `v1:s<seq>` base64 | 整解压后取 `seq > cursor` | `seq` 不连续或检测到新文件 |

游标写入 `stream_cursors` 表，按 `agent` 一行。切换会话时（`session_id` 变化）旧游标作废，返回 `BATON_E_STREAM_CURSOR_STALE`，前端提示「会话已切换，已重新加载」。

超过 5MB 的 zstd 文件先落解压缓存到 `.baton/cache/<session>.jsonl`，缓存按 mtime 失效，避免每次全量解压。

## 8 排序与去重

1. 按 `(ts, seq)` 升序输出。
2. 同 `seq` 保留首条，后续丢弃（工具可能重复写同一事件）。
3. 前端默认只展示最近 50 条，向上滚动时用返回的 `nextCursor` 反向拉取。
4. **展示层聚合**：同一 `target` 在 5 分钟窗口内连续的 `mod` 合并为一条并标注 `×N`。实测两小时会话产生 172 次文件写入，不聚合无法阅读；聚合只影响展示，统计口径仍用原始事件集。

排序在服务端完成，前端不做二次排序——否则分页边界会出现顺序错乱。

## 9 降级

`StreamPage.degraded` 三种取值对应的用户体验：

| 值 | 触发 | 前端表现 |
| --- | --- | --- |
| `null` | 正常 | 正常列表 |
| `unreadable` | 会话文件缺失或解析失败 | 显示「该工具的会话文件不可读」，列表留空，不显示错误堆栈 |
| `cursor_stale` | 文件被替换或会话切换 | 显示「会话已切换，已重新加载」，并自动重拉一次 |
| `adapter_unavailable` | 该工具未实现 `watch` | 显示「该工具未接入」，并把该 agent 从切换条置灰 |

任何降级都不得伪造数据，也不得用旧缓存冒充新数据。
