# Baton 数据模型

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-002 |
| 版本 | **V2.0**（schema v2） |
| 状态 | 待评审 |
| 最后更新 | 2026-12-07 |
| 依赖文档 | `ARCHITECTURE.md` §4、`../README.md` §3.3 |

> V2 重写：定位改为双向控制台。**核心变化是「不持久化会话内容」**——库只存游标、统计与插件调用记录。旧版六态事实机降级为可选能力。

## 1 存什么，不存什么

| 存 | 不存 | 原因 |
| --- | --- | --- |
| 会话文件路径与读取游标 | 会话原文、事件内容 | 文件已是事实来源，再存一份会双写、扩大隐私面、库膨胀 |
| 每轮的统计（改了几个文件、跑几次命令、失败几次、token） | 每轮的具体内容 | 路由只需要统计，展示时实时读文件 |
| 插件调用记录（方法、耗时、结果） | 插件日志全文 | 诊断只需摘要 |
| 项目事实（可选，P3 起用） | — | 路由可参考项目约束 |

**一个会话 1200 行事件，如果存库，单库很快到几百 MB。** 这是本设计刻意避免的。

## 2 实体关系

```
projects 1 ── n sessions 1 ── n agent_runs
    │                              │
    └── n facts                    └── （无外键，adapter_runs 独立）

adapter_runs    独立表，按 agent + 时间索引
```

## 3 DDL（schema v2）

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA user_version = 2;

CREATE TABLE projects (
  id          TEXT PRIMARY KEY,
  root_path   TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL,
  created_at  TEXT NOT NULL
);

CREATE TABLE sessions (
  id           TEXT PRIMARY KEY,
  project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent        TEXT NOT NULL,                 -- workbuddy | dsh | claude-code
  tool_session TEXT NOT NULL,                 -- 工具侧的会话 id
  file_path    TEXT NOT NULL,                 -- 会话文件绝对路径
  cursor       TEXT NOT NULL DEFAULT '0',     -- 字节偏移或 seq，编码后存储
  file_size    INTEGER NOT NULL DEFAULT 0,
  first_line_hash TEXT NOT NULL DEFAULT '',   -- 用于检测文件被替换
  last_seen_at TEXT NOT NULL,
  created_at   TEXT NOT NULL,
  UNIQUE (agent, tool_session)
);

CREATE TABLE agent_runs (
  id             TEXT PRIMARY KEY,
  project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  session_id     TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  agent          TEXT NOT NULL,
  turn_id        TEXT NOT NULL,               -- 对应 StreamEvent 中的轮次
  started_at     TEXT NOT NULL,
  ended_at       TEXT NOT NULL,
  files_changed  INTEGER NOT NULL DEFAULT 0,
  commands_run   INTEGER NOT NULL DEFAULT 0,
  failures       INTEGER NOT NULL DEFAULT 0,
  tokens         INTEGER NOT NULL DEFAULT 0,
  summary        TEXT NOT NULL DEFAULT ''     -- ≤120 字符，不含正文
);

CREATE TABLE adapter_runs (
  id         TEXT PRIMARY KEY,
  agent      TEXT NOT NULL,
  method     TEXT NOT NULL CHECK (method IN ('probe','write','focus','shutdown')),
  started_at TEXT NOT NULL,
  dur_ms     INTEGER NOT NULL,
  ok         INTEGER NOT NULL CHECK (ok IN (0,1)),
  error_code TEXT NOT NULL DEFAULT '',
  detail     TEXT NOT NULL DEFAULT '{}'
);

-- 保留自 v1，P3 路由起用；不参与核心链路
CREATE TABLE facts (
  id          TEXT PRIMARY KEY,
  project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  scope       TEXT NOT NULL CHECK (scope IN ('project','module','file')),
  scope_ref   TEXT NOT NULL DEFAULT '',
  kind        TEXT NOT NULL CHECK (kind IN ('约束','决策','接口','结构','陷阱')),
  key         TEXT NOT NULL,
  value       TEXT NOT NULL,
  confidence  REAL NOT NULL DEFAULT 1.0,
  status      TEXT NOT NULL CHECK (status IN ('pending','active','conflicted','superseded','retracted','stale')),
  source_tool TEXT NOT NULL DEFAULT '',
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  superseded_by TEXT REFERENCES facts(id)
);
```

v1 的 `adapters` 与 `stream_cursors` 表**废弃但保留**（不 DROP，避免迁移风险），代码不再读写。

## 4 字段要点

### 4.1 `sessions`

| 字段 | 说明 |
| --- | --- |
| `cursor` | JSONL 存字节偏移，zstd 存 `seq`。**必须是不透明字符串**，客户端不得解析 |
| `file_size` | 上次读取时的文件大小，用于快速判断是否有新增 |
| `first_line_hash` | 文件首行的 sha256 前 16 位，用于检测「会话文件被替换」 |
| `last_seen_at` | 最近一次读到新内容的时间，用于选择「当前会话」 |

**游标失效判定**：`file_size < cursor 的字节偏移` 或 `first_line_hash` 变化 → 重置游标为 0，重新读。

### 4.2 `agent_runs`

路由的数据基础。每轮结束（下一个 `ask` 出现或会话终止）时写入一条。

| 字段 | 来源 |
| --- | --- |
| `files_changed` | 该轮内 `kind='mod'` 且 `target` 去重后的数量 |
| `commands_run` | `kind='cmd'` 的事件数 |
| `failures` | `function_call_result.status` 非成功，或命令退出码非 0 的计数 |
| `tokens` | 该轮首尾 `context-usage` 事件的差值 |
| `summary` | 该轮首个 `mod` 的 target + 步骤数，如 `src/db/driver.ts +12 步` |

**不存任务类型**：P3 再按需加 `task_kind` 字段，避免现在猜错分类维度。

### 4.3 `adapter_runs`

| 字段 | 说明 |
| --- | --- |
| `dur_ms` | 方法耗时。超过 2000ms 的 `write` 应当告警 |
| `ok` | 0/1 而非布尔，SQLite 无原生布尔 |
| `detail` | JSON 字符串，插件返回的 `detail` 原样存 |

**保留期**：30 天，由 `baton doctor --prune` 清理。

## 5 状态机（仅 facts 使用）

facts 表沿用 v1 的六态，但**当前不参与核心链路**：

```
pending → active / conflicted / retracted
active  → superseded / retracted / stale
stale   → active
conflicted → active（resolve）/ superseded / retracted
retracted / superseded 为终态
```

不变量：

| 编号 | 不变量 | 保障 |
| --- | --- | --- |
| INV-1 | 同 project + scope + scope_ref + kind + key 最多一条 `active` | 部分唯一索引 |
| INV-2 | `superseded` 必须有 `superseded_by` | CHECK |
| INV-3 | `scope='project'` 时 `scope_ref` 为空 | CHECK |
| INV-4 | `value` ≤ 500、`key` ≤ 120 | CHECK |

## 6 索引

| 索引 | 用途 |
| --- | --- |
| `ux_sessions_agent_tool`（唯一） | 会话去重 |
| `ix_sessions_project_seen` | 找当前会话 |
| `ix_runs_project_agent_time` | 路由查询：某 agent 近期表现 |
| `ix_adapter_runs_agent_time` | 诊断 |
| `ux_facts_active`（部分唯一） | 事实去重 |

## 7 路由查询（P3 用）

写在这里是为了让索引与实现对齐：

```sql
-- 某 agent 近 30 天的表现
SELECT agent,
       COUNT(*)              AS runs,
       AVG(files_changed)    AS avg_files,
       SUM(failures) * 1.0 / MAX(SUM(commands_run), 1) AS fail_rate,
       AVG(tokens)           AS avg_tokens
FROM agent_runs
WHERE project_id = ? AND started_at >= ?
GROUP BY agent;

-- 最近一次未结束的轮（用于恢复「进行中」状态）
SELECT * FROM agent_runs
WHERE session_id = ? ORDER BY started_at DESC LIMIT 1;
```

## 8 迁移

| 版本 | 内容 |
| --- | --- |
| v1 | 初始化：projects / facts / fact_events / adapters / stream_cursors |
| **v2** | 新增 sessions / agent_runs / adapter_runs；废弃 adapters / stream_cursors（保留不删） |

规则不变：**只向前迁移，不写 DOWN**。迁移前备份 `board.db.bak.v{旧版本}`。

v1 数据迁移：`facts` 与 `projects` 原样保留；`stream_cursors` 的数据丢弃（新的 `sessions.cursor` 从 0 开始重读）。

## 9 容量估算

| 表 | 单行大小 | 一年量级 | 体积 |
| --- | --- | --- | --- |
| sessions | ~400 字节 | 500 条 | 200 KB |
| agent_runs | ~200 字节 | 5000 条 | 1 MB |
| adapter_runs | ~250 字节 | 20000 条 | 5 MB（prune 后 < 1MB） |
| facts | ~600 字节 | 500 条 | 300 KB |

**总计 < 10 MB**。这正是「不存会话内容」换来的。
