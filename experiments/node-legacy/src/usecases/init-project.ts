import { findProjectByPath, insertProject } from '../db/repository/project-repository.js';
import { normalizeRootPath, projectName } from '../domain/path.js';
import { fail, ok, type Result } from '../domain/result.js';
import { ERROR_CODES } from '../shared/codes.js';
import type { UseCaseContext } from './context.js';

export interface InitResult {
  readonly projectId: string;
  readonly rootPath: string;
  readonly created: boolean;
}

/**
 * 注册项目。幂等：同一路径重复调用返回既有记录。
 * 只负责数据库记录，目录创建与文件派生由 CLI 层完成。
 */
export function initProject(ctx: UseCaseContext, rawPath: string): Result<InitResult> {
  if (rawPath.trim().length === 0) {
    return fail(ERROR_CODES.USAGE, '项目路径不能为空');
  }

  const rootPath = normalizeRootPath(rawPath);
  const existing = findProjectByPath(ctx.db, rootPath);
  if (existing !== null) {
    return ok({ projectId: existing.id, rootPath, created: false });
  }

  const projectId = ctx.newId();
  try {
    insertProject(ctx.db, {
      id: projectId,
      rootPath,
      name: projectName(rootPath),
      createdAt: ctx.clock.nowIso(),
    });
  } catch (error) {
    return fail(ERROR_CODES.INTERNAL, '创建项目记录失败', {
      reason: error instanceof Error ? error.message : 'unknown',
    });
  }

  return ok({ projectId, rootPath, created: true });
}
