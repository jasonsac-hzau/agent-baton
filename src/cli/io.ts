import { existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { openDatabase, type DbDriver } from '../db/driver.js';
import { migrate } from '../db/migrate.js';
import { findProjectByPath } from '../db/repository/project-repository.js';
import { normalizeRootPath } from '../domain/path.js';
import { ERROR_CODES } from '../shared/codes.js';
import { fail, ok, type Result } from '../domain/result.js';
import { createContext, type UseCaseContext } from '../usecases/context.js';

export const BATON_DIR_NAME = '.baton';
export const DB_FILE_NAME = 'board.db';

export interface ProjectRuntime {
  readonly rootPath: string;
  readonly projectId: string;
  readonly dbPath: string;
  readonly db: DbDriver;
  readonly ctx: UseCaseContext;
}

/** 从 startDir 向上查找含 .baton/board.db 的目录，找不到返回 null */
export function findProjectRoot(startDir: string): string | null {
  let current = resolve(startDir);
  for (;;) {
    if (existsSync(join(current, BATON_DIR_NAME, DB_FILE_NAME))) {
      return current;
    }
    const parent = dirname(current);
    if (parent === current) return null;
    current = parent;
  }
}

export function openProjectRuntime(startDir: string): Result<ProjectRuntime> {
  const rootPath = findProjectRoot(startDir);
  if (rootPath === null) {
    return fail(ERROR_CODES.NOT_INITIALIZED, `未找到 ${BATON_DIR_NAME}/${DB_FILE_NAME}`, {
      searchedFrom: resolve(startDir),
    });
  }

  const dbPath = join(rootPath, BATON_DIR_NAME, DB_FILE_NAME);
  const opened = openDatabase(dbPath);
  if (!opened.ok) return opened;

  const migrated = migrate(opened.data);
  if (!migrated.ok) {
    opened.data.close();
    return migrated;
  }

  const project = findProjectByPath(opened.data, normalizeRootPath(rootPath));
  if (project === null) {
    opened.data.close();
    return fail(ERROR_CODES.NOT_INITIALIZED, '数据库中没有当前项目的注册记录，请重新执行 baton init');
  }

  return ok({
    rootPath,
    projectId: project.id,
    dbPath,
    db: opened.data,
    ctx: createContext(opened.data),
  });
}

/** 关闭连接。调用方在 finally 中执行，避免异常路径泄漏句柄 */
export function closeRuntime(runtime: ProjectRuntime): void {
  runtime.db.close();
}
