import type { Fact, FactKind, FactScope, FactStatus } from '../../shared/fact.js';
import type { DbDriver, SqlParam } from '../driver.js';

interface FactRow {
  id: string;
  project_id: string;
  scope: string;
  scope_ref: string;
  kind: string;
  key: string;
  value: string;
  confidence: number;
  status: string;
  source_tool: string;
  source_session: string;
  created_at: string;
  updated_at: string;
  superseded_by: string | null;
}

/** scope / kind / status 三列均有 CHECK 约束，取值域由数据库保证，此处断言安全 */
function toFact(row: FactRow): Fact {
  return {
    id: row.id,
    projectId: row.project_id,
    scope: row.scope as FactScope,
    scopeRef: row.scope_ref,
    kind: row.kind as FactKind,
    key: row.key,
    value: row.value,
    confidence: Number(row.confidence),
    status: row.status as FactStatus,
    sourceTool: row.source_tool,
    sourceSession: row.source_session,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
    supersededBy: row.superseded_by,
  };
}

const COLUMNS =
  'id, project_id, scope, scope_ref, kind, key, value, confidence, status, source_tool, source_session, created_at, updated_at, superseded_by';

export function insertFact(db: DbDriver, fact: Fact): void {
  db.execute(
    `INSERT INTO facts (${COLUMNS}) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
    [
      fact.id,
      fact.projectId,
      fact.scope,
      fact.scopeRef,
      fact.kind,
      fact.key,
      fact.value,
      fact.confidence,
      fact.status,
      fact.sourceTool,
      fact.sourceSession,
      fact.createdAt,
      fact.updatedAt,
      fact.supersededBy,
    ],
  );
}

export function findFactById(db: DbDriver, id: string): Fact | null {
  const rows = db.query<FactRow>(`SELECT ${COLUMNS} FROM facts WHERE id = ?`, [id]);
  const first = rows[0];
  return first === undefined ? null : toFact(first);
}

export interface ActiveKeyQuery {
  readonly projectId: string;
  readonly scope: FactScope;
  readonly scopeRef: string;
  readonly kind: FactKind;
  readonly key: string;
}

/** 去重与冲突判定使用：同 key 的 active 事实最多一条 */
export function findActiveByKey(db: DbDriver, query: ActiveKeyQuery): Fact | null {
  const rows = db.query<FactRow>(
    `SELECT ${COLUMNS} FROM facts
      WHERE project_id = ? AND scope = ? AND scope_ref = ? AND kind = ? AND key = ?
        AND status = 'active'`,
    [query.projectId, query.scope, query.scopeRef, query.kind, query.key],
  );
  const first = rows[0];
  return first === undefined ? null : toFact(first);
}

export interface FactFilter {
  readonly projectId: string;
  readonly scope?: FactScope | undefined;
  readonly scopeRef?: string | undefined;
  readonly kind?: FactKind | undefined;
  readonly statuses?: readonly FactStatus[] | undefined;
  readonly query?: string | undefined;
  readonly limit: number;
  readonly offset: number;
}

interface WhereClause {
  readonly clause: string;
  readonly params: SqlParam[];
}

function buildWhere(filter: FactFilter): WhereClause {
  const parts: string[] = ['project_id = ?'];
  const params: SqlParam[] = [filter.projectId];

  if (filter.scope !== undefined) {
    parts.push('scope = ?');
    params.push(filter.scope);
  }
  if (filter.scopeRef !== undefined) {
    parts.push("(scope_ref = ? OR scope_ref LIKE ? || '/%')");
    params.push(filter.scopeRef, filter.scopeRef);
  }
  if (filter.kind !== undefined) {
    parts.push('kind = ?');
    params.push(filter.kind);
  }
  if (filter.statuses !== undefined && filter.statuses.length > 0) {
    parts.push(`status IN (${filter.statuses.map(() => '?').join(',')})`);
    params.push(...filter.statuses);
  }
  if (filter.query !== undefined && filter.query.length > 0) {
    parts.push('(value LIKE ? OR key LIKE ?)');
    const like = `%${filter.query}%`;
    params.push(like, like);
  }

  return { clause: parts.join(' AND '), params };
}

export interface FactPage {
  readonly items: Fact[];
  readonly total: number;
}

export function queryFacts(db: DbDriver, filter: FactFilter): FactPage {
  const { clause, params } = buildWhere(filter);

  const countRows = db.query<{ n: number }>(
    `SELECT COUNT(*) AS n FROM facts WHERE ${clause}`,
    params,
  );
  const total = countRows[0] === undefined ? 0 : Number(countRows[0].n);

  const items = db.query<FactRow>(
    `SELECT ${COLUMNS} FROM facts WHERE ${clause}
      ORDER BY updated_at DESC, id DESC
      LIMIT ? OFFSET ?`,
    [...params, filter.limit, filter.offset],
  ).map(toFact);

  return { items, total };
}

export function updateFactStatus(
  db: DbDriver,
  id: string,
  status: FactStatus,
  updatedAt: string,
  supersededBy: string | null,
): number {
  return db.execute(
    'UPDATE facts SET status = ?, updated_at = ?, superseded_by = ? WHERE id = ?',
    [status, updatedAt, supersededBy, id],
  );
}

export function countByStatus(db: DbDriver, projectId: string): Record<string, number> {
  const rows = db.query<{ status: string; n: number }>(
    'SELECT status, COUNT(*) AS n FROM facts WHERE project_id = ? GROUP BY status',
    [projectId],
  );
  const result: Record<string, number> = {};
  for (const row of rows) result[row.status] = Number(row.n);
  return result;
}
