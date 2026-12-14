import type { DbDriver } from '../driver.js';

export interface ProjectRecord {
  readonly id: string;
  readonly rootPath: string;
  readonly name: string;
  readonly createdAt: string;
}

interface ProjectRow {
  id: string;
  root_path: string;
  name: string;
  created_at: string;
}

function toRecord(row: ProjectRow): ProjectRecord {
  return {
    id: row.id,
    rootPath: row.root_path,
    name: row.name,
    createdAt: row.created_at,
  };
}

export function insertProject(db: DbDriver, project: ProjectRecord): void {
  db.execute(
    'INSERT INTO projects (id, root_path, name, created_at) VALUES (?, ?, ?, ?)',
    [project.id, project.rootPath, project.name, project.createdAt],
  );
}

export function findProjectByPath(db: DbDriver, rootPath: string): ProjectRecord | null {
  const rows = db.query<ProjectRow>(
    'SELECT id, root_path, name, created_at FROM projects WHERE root_path = ?',
    [rootPath],
  );
  const first = rows[0];
  return first === undefined ? null : toRecord(first);
}

export function findProjectById(db: DbDriver, id: string): ProjectRecord | null {
  const rows = db.query<ProjectRow>(
    'SELECT id, root_path, name, created_at FROM projects WHERE id = ?',
    [id],
  );
  const first = rows[0];
  return first === undefined ? null : toRecord(first);
}

export function listProjects(db: DbDriver): ProjectRecord[] {
  return db.query<ProjectRow>(
    'SELECT id, root_path, name, created_at FROM projects ORDER BY created_at ASC',
  ).map(toRecord);
}
