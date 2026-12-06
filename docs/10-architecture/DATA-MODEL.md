# Baton 数据模型

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-002 |
| 版本 | V0.1 |
| 状态 | 待评审 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `ARCHITECTURE.md`、`../README.md`（§3.3 标识与时间） |

## 1 实体关系

```
projects 1 ──── n facts 1 ──── n fact_events
    │
    └── 1 ──── n stream_cursors

adapters          独立表，记录接口能力与最后出现时间
```

Board 只有这五张表。**新增表必须开 ADR**，因为 Board 是唯一真相源，表结构变更意味着迁移成本。

## 2 DDL

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA user_version = 1;

CREATE TABLE projects (
  id          TEXT PRIMARY KEY,
  root_path   TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL,
  created_at  TEXT NOT NULL
);

CREATE TABLE facts (
  id            TEXT PRIMARY KEY,
  project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  scope         TEXT NOT NULL CHECK (scope IN ('project','module','file')),
  scope_ref     TEXT NOT NULL DEFAULT '',
  kind          TEXT NOT NULL CHECK (kind IN ('约束','决策','接口','结构','陷阱')),
  key           TEXT NOT NULL,
  value         TEXT NOT NULL,
  confidence    REAL NOT NULL DEFAULT 1.0 CHECK (confidence >= 0 AND confidence <= 1),
  status        TEXT NOT NULL CHECK (status IN ('pending','active','conflicted','superseded','retracted','stale')),
  source_tool   TEXT NOT NULL DEFAULT '',
  source_session TEXT NOT NULL DEFAULT '',
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  superseded_by TEXT REFERENCES facts(id)
);

CREATE TABLE fact_events (
  id       TEXT PRIMARY KEY,
  fact_id  TEXT NOT NULL REFERENCES facts(id) ON DELETE CASCADE,
  action   TEXT NOT NULL CHECK (action IN ('capture','confirm','retract','supersede','conflict','stale','resolve','edit')),
  payload  TEXT NOT NULL DEFAULT '{}',
  actor    TEXT NOT NULL DEFAULT 'user',
  ts       TEXT NOT NULL
);

CREATE TABLE adapters (
  name         TEXT PRIMARY KEY,
  version      TEXT NOT NULL,
  capabilities TEXT NOT NULL DEFAULT '{}',
  last_seen_at TEXT NOT NULL
);

CREATE TABLE stream_cursors (
  agent      TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  cursor     TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
```

## 3 字段说明

### 3.1 `facts`

| 字段 | 说明 |
| --- | --- |
| `id` | ULID，对外暴露的事实标识 |
| `scope` | `project` 全项目 / `module` 某目录 / `file` 某文件 |
| `scope_ref` | scope 为 `project` 时为空串，否则存相对项目根的 POSIX 路径（统一用 `/`，不存盘符） |
| `kind` | 五类之一，决定注入排序权重 |
| `key` | 规范化后的稳定标识，用于去重与冲突判定。生成规则见 §5 |
| `value` | 事实正文，一句话，长度上限 500 字符 |
| `confidence` | 0–1。规则采集默认 0.6，用户手写 1.0 |
| `status` | 六态，见 §4 |
| `source_tool` | `workbuddy` / `dsh` / `claude-code` / `manual` |
| `source_session` | 会话 id，手工创建时为空 |
| `superseded_by` | 被哪条事实取代，仅 `superseded` 状态有值 |

### 3.2 `fact_events`

只追加，永不 UPDATE 或 DELETE。`payload` 存 JSON 字符串，用于回放。

| action | 触发 | payload 关键字段 |
| --- | --- | --- |
| `capture` | 采集入库 | `{source_tool, session, raw_hash}` |
| `confirm` | 用户确认候选 | `{from:'pending'}` |
| `retract` | 用户撤销 | `{reason}` |
| `supersede` | 被新事实取代 | `{by:'<ulid>'}` |
| `conflict` | 检测到冲突 | `{with:'<ulid>', field:'value'}` |
| `stale` | 超期降级 | `{last_hit_at}` |
| `resolve` | 冲突裁决 | `{choice:'keep'\|'replace'\|'both'}` |
| `edit` | 用户改正文 | `{field:'value'}` |

### 3.3 `stream_cursors`

信息流的增量位置。**不存事件内容**，只存位置。

| 字段 | 说明 |
| --- | --- |
| `agent` | 工具标识 |
| `session_id` | 当前跟踪的会话 |
| `cursor` | 不透明游标。jsonl 存 `字节偏移`，zstd 存 `seq` 值。客户端不得解析 |
| `updated_at` | 最后读取时间，用于判断游标是否过期（会话文件被替换后游标失效） |

## 4 状态机

```
                    ┌──────────┐
      capture ────▶ │ pending  │
                    └────┬─────┘
              confirm    │    retract
                  ┌──────┴──────┐
                  ▼             ▼
             ┌─────────┐   ┌───────────┐
             │ active  │   │ retracted │  ← 终态
             └────┬────┘   └───────────┘
        ┌─────────┼──────────┐
        │         │          │
   supersede   retract    stale
        │         │          │
        ▼         ▼          ▼
 ┌────────────┐  │     ┌──────────┐
 │ superseded │  │     │  stale   │
 └────────────┘  │     └────┬─────┘
                 │          │ 重新命中
                 │          └────▶ active
                 │
  capture 冲突   ▼
            ┌────────────┐
            │ conflicted │
            └─────┬──────┘
        resolve   │
      ┌───────────┼───────────┐
      ▼           ▼           ▼
   active    superseded   retracted
```

不可逆规则：

1. `retracted` 是终态，不可变回任何状态；要恢复只能新建一条。
2. `superseded` 不可逆，链路通过 `superseded_by` 单向延伸。
3. 只有 `pending` 和 `conflicted` 可以被确认。

## 5 key 生成规则

去重与冲突判定都依赖 `key`，规则必须稳定且可重现：

```
key = lowercase(trim(主体 + ":" + 动作或属性))
```

示例：

| 事实正文 | key |
| --- | --- |
| 测试文件与源码同目录，不建 tests/ 目录 | `test:co-located` |
| 禁用 ORM helper，直接用 query builder | `db:no-orm-helper` |
| Board 是唯一写入口，Artifact 单向派生 | `board:single-writer` |

人工录入时由用户填 key（可留空，系统按正文首 8 个汉字生成，并标 `confidence=1.0`）。采集时由 Adapter 生成，同一工具的生成规则写在该 Adapter 内，**不得跨 adapter 复用**，避免规则耦合。

## 6 不变量

数据库层面用部分唯一索引兜底，业务层仍需检查，给出可读错误。

| 编号 | 不变量 | 保障方式 |
| --- | --- | --- |
| INV-1 | 同 project + scope + scope_ref + kind + key 下，最多一条 `active` | 部分唯一索引 |
| INV-2 | `superseded` 必须有 `superseded_by`，且指向同 project 的事实 | CHECK + 应用校验 |
| INV-3 | `scope='project'` 时 `scope_ref` 必须为空串 | CHECK |
| INV-4 | `fact_events` 只追加 | 应用层禁止 UPDATE/DELETE，无触发器 |
| INV-5 | `created_at <= updated_at` | 应用层写入时保证 |
| INV-6 | `value` 长度 ≤ 500，`key` 长度 ≤ 120 | CHECK |

```sql
CREATE UNIQUE INDEX ux_facts_active
  ON facts(project_id, scope, scope_ref, kind, key)
  WHERE status = 'active';
```

SQLite 部分索引可用，这是 INV-1 的唯一可靠保障——应用层并发写入时，唯一索引会直接拒绝而不是产生两条 active。

## 7 索引

| 索引 | 用途 |
| --- | --- |
| `ux_facts_active`（部分唯一） | 注入集与去重 |
| `ix_facts_project_status` | 列表页默认查询 |
| `ix_facts_project_scope` | 作用域树计数 |
| `ix_events_fact_ts` | 单条事实的事件流回放 |
| `ix_events_ts` | 全局变更流（SSE 补发） |

索引总条目控制在 5 个以内。1000 条事实规模下，这些索引已足够，不要预设过早优化。

## 8 迁移策略

| 规则 | 说明 |
| --- | --- |
| 版本载体 | `PRAGMA user_version`，与 `docs/README.md` §3.4 的 schema 版本一致 |
| 迁移文件 | `packages/core/migrations/NNN_description.sql`，三位数字顺序执行 |
| 执行时机 | 打开 db 时检查 `user_version`，落后则按序执行，全部在单事务内 |
| 备份 | 迁移前复制为 `board.db.bak.v{旧版本}`，成功后保留，失败则回滚并提示路径 |
| 禁止 | 不写 `DOWN` 迁移。版本只向前，回退靠备份文件 |
| 兼容 | 新版本代码必须能读旧版本数据（迁移自动执行），旧版本代码不保证读新数据 |

首版只有一个迁移 `001_init.sql`，内容即 §2 的 DDL。

## 9 常见查询

写在这里是为了让索引与实现对齐，避免「先全表捞出再在应用层过滤」。

```sql
-- 列表页：按状态分页
SELECT id, scope, scope_ref, kind, key, value, status, updated_at
FROM facts
WHERE project_id = ? AND status = ?
ORDER BY updated_at DESC
LIMIT ? OFFSET ?;

-- 注入集：项目级 + 指定路径前缀，只要 active
SELECT id, kind, key, value, scope, scope_ref, updated_at
FROM facts
WHERE project_id = ?
  AND status = 'active'
  AND (scope = 'project' OR scope_ref = ? OR scope_ref LIKE ? || '/%');

-- 作用域计数
SELECT scope, scope_ref, COUNT(*) FROM facts
WHERE project_id = ? AND status = 'active'
GROUP BY scope, scope_ref;

-- 单条事件流
SELECT action, payload, actor, ts FROM fact_events
WHERE fact_id = ? ORDER BY ts ASC;
```

`LIKE ? || '/%'` 的写法依赖 `scope_ref` 使用 POSIX `/` 分隔且无盘符，这是 INV-3 之外的隐性约定，迁移与录入两处都要保证。
