/**
 * schema v1，与 docs/10-architecture/DATA-MODEL.md §2 的 DDL 保持逐字一致。
 * 内嵌为常量而非 .sql 文件，避免编译后相对路径失效；多版本迁移时改为文件 + 复制脚本。
 */
export const SCHEMA_VERSION = 1;

export const SCHEMA_V1 = `
CREATE TABLE IF NOT EXISTS projects (
  id          TEXT PRIMARY KEY,
  root_path   TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL,
  created_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS facts (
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
  superseded_by TEXT REFERENCES facts(id),
  CHECK (length(value) <= 500),
  CHECK (length(key) <= 120),
  CHECK (scope <> 'project' OR scope_ref = ''),
  CHECK (status <> 'superseded' OR superseded_by IS NOT NULL)
);

CREATE TABLE IF NOT EXISTS fact_events (
  id       TEXT PRIMARY KEY,
  fact_id  TEXT NOT NULL REFERENCES facts(id) ON DELETE CASCADE,
  action   TEXT NOT NULL CHECK (action IN ('capture','confirm','retract','supersede','conflict','stale','resolve','edit')),
  payload  TEXT NOT NULL DEFAULT '{}',
  actor    TEXT NOT NULL DEFAULT 'user',
  ts       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS adapters (
  name         TEXT PRIMARY KEY,
  version      TEXT NOT NULL,
  capabilities TEXT NOT NULL DEFAULT '{}',
  last_seen_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS stream_cursors (
  agent      TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  cursor     TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_facts_active
  ON facts(project_id, scope, scope_ref, kind, key)
  WHERE status = 'active';

CREATE INDEX IF NOT EXISTS ix_facts_project_status ON facts(project_id, status);
CREATE INDEX IF NOT EXISTS ix_facts_project_scope  ON facts(project_id, scope, scope_ref);
CREATE INDEX IF NOT EXISTS ix_events_fact_ts      ON fact_events(fact_id, ts);
CREATE INDEX IF NOT EXISTS ix_events_ts           ON fact_events(ts);
`;
