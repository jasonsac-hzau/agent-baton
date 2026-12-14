import { findActiveByKey, insertFact } from '../db/repository/fact-repository.js';
import { appendEvent } from '../db/repository/event-repository.js';
import { findProjectById } from '../db/repository/project-repository.js';
import { deriveKeyFromValue, normalizeKey } from '../domain/fact-key.js';
import { fail, ok, type Result } from '../domain/result.js';
import {
  MAX_KEY_LENGTH,
  MAX_VALUE_LENGTH,
  type Fact,
  type FactKind,
  type FactScope,
} from '../shared/fact.js';
import { ERROR_CODES } from '../shared/codes.js';
import type { UseCaseContext } from './context.js';

export interface CreateFactInput {
  readonly projectId: string;
  readonly scope: FactScope;
  readonly scopeRef?: string;
  readonly kind: FactKind;
  readonly value: string;
  readonly key?: string;
  readonly sourceTool?: string;
  readonly sourceSession?: string;
}

/** 用户手写事实，直接 active，confidence 记为 1.0 */
export function createFact(ctx: UseCaseContext, input: CreateFactInput): Result<Fact> {
  const project = findProjectById(ctx.db, input.projectId);
  if (project === null) {
    return fail(ERROR_CODES.PROJECT_NOT_FOUND, '项目不存在', { projectId: input.projectId });
  }

  const value = input.value.trim();
  if (value.length === 0) {
    return fail(ERROR_CODES.USAGE, '事实内容不能为空');
  }
  if (value.length > MAX_VALUE_LENGTH) {
    return fail(ERROR_CODES.USAGE, `事实内容不得超过 ${MAX_VALUE_LENGTH} 字符`, {
      length: value.length,
    });
  }

  const scopeRef = input.scope === 'project' ? '' : (input.scopeRef ?? '').trim();
  if (input.scope !== 'project' && scopeRef.length === 0) {
    return fail(ERROR_CODES.SCOPE_INVALID, '非项目级事实必须指定 scopeRef', {
      scope: input.scope,
    });
  }

  const key = normalizeKey(input.key ?? '') || deriveKeyFromValue(value);
  if (key.length === 0 || key.length > MAX_KEY_LENGTH) {
    return fail(ERROR_CODES.USAGE, 'fact key 长度不合法', { key });
  }

  const duplicate = findActiveByKey(ctx.db, {
    projectId: input.projectId,
    scope: input.scope,
    scopeRef,
    kind: input.kind,
    key,
  });
  if (duplicate !== null) {
    return fail(ERROR_CODES.CONFLICT_EXISTS, '同 key 已存在有效事实', {
      existingId: duplicate.id,
    });
  }

  const now = ctx.clock.nowIso();
  const fact: Fact = {
    id: ctx.newId(),
    projectId: input.projectId,
    scope: input.scope,
    scopeRef,
    kind: input.kind,
    key,
    value,
    confidence: 1,
    status: 'active',
    sourceTool: input.sourceTool ?? 'manual',
    sourceSession: input.sourceSession ?? '',
    createdAt: now,
    updatedAt: now,
    supersededBy: null,
  };

  try {
    ctx.db.transaction(() => {
      insertFact(ctx.db, fact);
      appendEvent(ctx.db, {
        id: ctx.newId(),
        factId: fact.id,
        action: 'capture',
        payload: { sourceTool: fact.sourceTool, manual: true },
        actor: 'user',
        ts: now,
      });
    });
  } catch (error) {
    return fail(ERROR_CODES.INTERNAL, '写入事实失败', {
      reason: error instanceof Error ? error.message : 'unknown',
    });
  }

  return ok(fact);
}
