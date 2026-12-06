import { DatabaseSync, type SQLInputValue } from 'node:sqlite';
import { ERROR_CODES } from '../shared/codes.js';
import { fail, ok, type Result } from '../domain/result.js';

/** 可绑定的 SQL 参数值。别名化后上层无需直接依赖 node:sqlite 类型 */
export type SqlParam = SQLInputValue;

export interface DbDriver {
  query<T>(sql: string, params?: readonly SqlParam[]): T[];
  execute(sql: string, params?: readonly SqlParam[]): number;
  exec(sql: string): void;
  transaction<T>(fn: () => T): T;
  close(): void;
}

function wrap(db: DatabaseSync): DbDriver {
  return {
    query<T>(sql: string, params: readonly SqlParam[] = []): T[] {
      const stmt = db.prepare(sql);
      // node:sqlite 返回 Record<string, SQLValue>[]，行形状由 SQL 列决定，调用方负责 T 的准确性
      const rows = stmt.all(...params) as unknown as T[];
      return rows;
    },
    execute(sql: string, params: readonly SqlParam[] = []): number {
      const stmt = db.prepare(sql);
      const info = stmt.run(...params);
      return Number(info.changes);
    },
    exec(sql: string): void {
      db.exec(sql);
    },
    transaction<T>(fn: () => T): T {
      db.exec('BEGIN IMMEDIATE');
      try {
        const result = fn();
        db.exec('COMMIT');
        return result;
      } catch (error) {
        db.exec('ROLLBACK');
        throw error;
      }
    },
    close(): void {
      db.close();
    },
  };
}

export function openDatabase(filePath: string): Result<DbDriver> {
  try {
    const db = new DatabaseSync(filePath);
    db.exec('PRAGMA journal_mode = WAL');
    db.exec('PRAGMA foreign_keys = ON');
    db.exec('PRAGMA busy_timeout = 5000');
    return ok(wrap(db));
  } catch {
    return fail(ERROR_CODES.DB_CORRUPT, '无法打开数据库文件', { path: filePath });
  }
}

export function readSchemaVersion(db: DbDriver): number {
  const rows = db.query<{ user_version: number }>('PRAGMA user_version');
  const first = rows[0];
  return first === undefined ? 0 : Number(first.user_version);
}
