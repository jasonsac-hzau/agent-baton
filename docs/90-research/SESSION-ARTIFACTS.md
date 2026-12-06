# 会话产物探测报告

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-006 |
| 版本 | V1.1（修订版） |
| 状态 | 已实测 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../20-spec/EVENT-MODEL.md` |

探测时间：2026-12-04 15:14，修订 15:25
探测方式：只读遍历文件系统与 SQLite 表结构，未读取会话正文，未修改任何配置
目的：确认信息流面板（FR-U07）能否直读各工具会话产物

> **修订说明**：V1 版判定 WorkBuddy「不可直读」，结论错误。原因是 `find ~/.workbuddy -maxdepth 2 -type d` 的输出被 `head -30` 截断，漏掉了 `~/.workbuddy/projects/`。重新验证后确认：WorkBuddy 的对话转录以结构化 JSONL 落盘，**三个工具全部可直读**。本版为修正版。

## 1 结论摘要

| 工具 | 转录路径 | 格式 | 可直读 |
| --- | --- | --- | --- |
| Claude Code | `~/.claude/projects/<enc>/<session>.jsonl` | JSONL，未压缩 | 是 |
| dsh | `~/.dsh/sessions/<enc>/<session>/session.v4.jsonl.zstd` | JSONL + zstd | 是，需解压 |
| WorkBuddy | `~/.workbuddy/projects/<enc>/<session>.jsonl` | JSONL，未压缩 | 是 |

三级降级方案实际只用一级：**全部直读**。Hook 与镜像机制均不需要，可作为实时性优化保留（见 §6）。

## 2 Claude Code

**路径**

```
~/.claude/projects/<encoded-project>/<session-uuid>.jsonl
~/.claude/projects/<encoded-project>/<session-uuid>/subagents/agent-*.jsonl
```

**格式**：JSONL，未压缩。实测样本 0.6MB–21MB，主流与 subagent 分流。

**关键字段**

| 字段 | 用途 |
| --- | --- |
| `type` | 事件类型，首行为 `mode` |
| `sessionId` / `uuid` / `parentUuid` | 会话与消息链 |
| `timestamp` | 事件时间 |
| `message.role` / `message.content` | 角色与正文 |
| `cwd` / `gitBranch` | 项目与分支 |
| `command` / `args` | 命令类事件 |
| `isSidechain` | 子代理分支，镜像时折叠 |
| `level` / `subtype` | 错误与系统事件 |

**读取方式**：按 `mtime` + 字节偏移增量 tail。21MB 的文件不能整读。

## 3 dsh

**路径**

```
~/.dsh/sessions/<encoded-project>/<session-id>/session.v4.jsonl.zstd
```

**格式**：zstd 压缩 JSONL，schema 版本写在文件名里（`v4`）。样本 26KB–889KB。

**关键字段**

| 字段 | 用途 |
| --- | --- |
| `type` / `version` | 事件类型与 schema 版本 |
| `id` / `seq` | 事件序号，天然游标 |
| `createdAt` | 事件时间 |
| `cwd` | 项目路径 |
| `role` / `content` / `text` | 消息内容 |
| `turn` / `step` | 轮次与步骤，可分组 |
| `kind` / `model` / `provider` | 事件种类与模型来源 |
| `delegationDepth` / `agentPreset` | 子代理委派层级 |

**读取方式**：Node 22 自带 `zlib.zstdDecompress`（实测为 function），无需第三方库。zstd 是流式压缩，不能按字节偏移 tail，整解压后按 `seq` 增量取；文件 < 1MB 时可接受，超过 5MB 需 seekable 帧或落解压缓存。

## 4 WorkBuddy

**路径**

```
~/.workbuddy/projects/<encoded-project>/<session-uuid>.jsonl
```

当前对话对应的文件为 `~/.workbuddy/projects/C-sac-agent-baton/109bdba0-1314-4c8d-8fc7-1ae6822812ab.jsonl`，2.2MB、575 行。

**事件类型分布**（实测 575 条）

| type | 条数 | 映射到统一事件 |
| --- | --- | --- |
| `function_call` | 181 | `mod` / `cmd`，看工具名与参数 |
| `function_call_result` | 180 | 结果摘要，折叠 |
| `reasoning` | 83 | `dec`，决策与推理 |
| `file-history-snapshot` | 74 | 文件变更 |
| `message` | 35 | 用户与助手消息 |
| `session-meta` | 9 | 会话元数据 |
| `acp-terminal-state` | 6 | 终端状态 |
| `context-usage` | 6 | 上下文占用，可直接驱动 token 预算条 |
| `ai-title` | 1 | 会话标题 |

**关键字段**：`type`、`timestamp`、`id`、`role`、`content`、`text`。

这套事件比 Claude Code 更贴近信息流的需求：`reasoning` 天然对应「决策」，`context-usage` 可以直接喂给 C 面板的 token 预算条，`file-history-snapshot` 对应「修改」。

**读取方式**：JSONL 未压缩，与 Claude Code 完全同构，可复用同一个 tail 实现。

**排除项**

| 位置 | 内容 | 是否会话正文 |
| --- | --- | --- |
| `workbuddy.db` → `sessions` | 10 行元数据（cwd、title、status、model） | 否，可作为项目索引 |
| `workbuddy.db` → `buddy_snapshots` | 0 行 | 否 |
| `workspace/sessions/<uuid>/` | `modify_backup_v2`、`snapfile` | 否，是文件修改备份 |
| `audit-log/*.jsonl` | 252 行，仅 `file-safety` 与 `command-safety` 两类安全审计，无 paths 字段 | 否 |

审计日志曾被认为是候选数据源，实测证明它是安全策略判定记录，不含对话内容，排除。

## 5 路径编码规则一致

三个工具的目录编码同构，可直接从项目根推导：

| 工具 | `C:\sac\agent-baton` 编码结果 |
| --- | --- |
| Claude Code | `C--sac-agent-baton` |
| WorkBuddy | `C-sac-agent-baton` |
| dsh | `--C-sac-agent-baton--` |

规则：去盘符冒号，反斜杠转 `-`，空格转 `~0020`，各工具外层包装略有差异。

这意味着 Adapter 的 `detect` 可以从项目根直接算出三个会话目录，不需要用户逐个绑定。`workbuddy.db` 的 `workspaces` 表（8 行，`path` + `last_opened_at`）可补充 WorkBuddy 侧映射。

## 6 Hook 能力（可选，非必需）

既然三个工具都能直读，Hook 只是实时性优化。调研结论留档，供后续需要「秒级推送」时使用。

**配置位置**：`~/.codebuddy/settings.json`（用户级）、`<项目根>/.codebuddy/settings.json`（项目级）、`.codebuddy/settings.local.json`（本地）。注意是 `.codebuddy` 而非 `.workbuddy`。当前机器上该文件不存在，仅有 `diagnostics` 与 `logs` 目录。

**事件类型**：`PreToolUse`、`PostToolUse`、`UserPromptSubmit`、`Stop`、`SubagentStop`、`SessionStart`、`SessionEnd`、`PreCompact`、`PostCompact`、`Notification`、`FileChanged`、`CwdChanged` 等 20+ 种，文档标注 Beta。

**所有事件的公共字段**：`session_id`、`transcript_path`、`cwd`、`permission_mode`、`hook_event_name`。

关键点：**没有任何事件直接携带助手回复正文**，`transcript_path` 是拿到内容的唯一途径。而该路径正是 §4 的 JSONL。

对 Baton 的用法：

| 用途 | 事件 | 收益 |
| --- | --- | --- |
| 精确获知当前活跃会话 | `SessionStart` | 免去扫描目录、比 mtime 更准 |
| 实时触发增量解析 | `Stop` / `PostToolUse` | 从轮询改为事件驱动，延迟从 2s 降到近实时 |
| 项目路径变化感知 | `CwdChanged` | 会话中途换目录时更新作用域 |

代价：hook 在 Windows 下用 Git Bash 执行，每次事件 spawn 一个进程；且功能处于 Beta，接口可能变。**结论：M1.5a 不做，用 mtime 轮询足够；M2 若延迟不可接受再上。**

## 7 对方案与工作量的影响

| 项 | V1 估算 | 修正后 | 说明 |
| --- | --- | --- | --- |
| Claude Code watch | 0.5 人周 | 0.5 | 增量 tail，21MB 文件需偏移 |
| dsh watch | 0.5 人周 | 0.5 | zstd 解压 + 按 seq 增量 |
| WorkBuddy watch | 1.0 人周（镜像） | 0.5 | 与 Claude 同构，复用同一 tail 实现 |
| 合计 | 2.0 人周 | 1.5 人周 | M1.5a 回到 8 人周 |

风险性质也回到可控：三个数据源都是「解析已有文件」，失败最坏是少显示几条，不影响主链路。

## 8 待验证项

1. dsh 是否存在 seekable zstd 帧；若无，5MB 以上会话的解压成本如何。
2. Claude Code 的 `subagents/*.jsonl` 是否合并进主流，还是折叠为一行「调用了子代理」。
3. 三个工具的会话目录在项目移动后是否失效（编码基于绝对路径）。
4. WorkBuddy 的 `reasoning` 事件是否包含完整推理文本，还是仅摘要（影响「决策」事件的摘要质量）。

## 9 隐私处理

本次探测未读取任何会话正文，仅读取目录结构、文件名、字段名、事件类型计数。

实现时必须遵守：

1. 只抽取摘要与引用，不把正文复制进 Board。
2. 读取范围限定在项目根对应的会话目录内。
3. 命中密钥模式（`sk-`、`ghp_`、连接串）即跳过该条。
4. 会话文件本身不复制、不移动、不改写。
