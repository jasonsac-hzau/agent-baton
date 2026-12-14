import { appendEvent } from '../db/repository/event-repository.js';
import { findFactById, updateFactStatus } from '../db/repository/fact-repository.js';
import { fail, ok, type Result } from '../domain/result.js';
import { transition } from '../domain/state-machine.js';
import type { Fact } from '../shared/fact.js';
import { ERROR_CODES } from '../shared/codes.js';
import type { UseCaseContext } from './context.js';

const MAX_REASON_LENGTH = 200;

/** 撤销事实。已 retracted 时幂等返回；终态 superseded 不可撤销 */
export function retractFact(
  ctx: UseCaseContext,
  id: string,
  reason?: string,
): Result<Fact> {
  const fact = findFactById(ctx.db, id);
  if (fact === null) {
    return fail(ERROR_CODES.FACT_NOT_FOUND, '事实不存在', { id });
  }
  if (fact.status === 'retracted') {
    return ok(fact);
  }

  const trimmed = reason?.trim() ?? '';
  if (trimmed.length > MAX_REASON_LENGTH) {
    return fail(ERROR_CODES.USAGE, `撤销原因不得超过 ${MAX_REASON_LENGTH} 字符`);
  }

  const next = transition(fact.status, 'retract');
  if (!next.ok) {
    return fail(next.error.code, next.error.message, next.error.detail);
  }

  const now = ctx.clock.nowIso();
  try {
    ctx.db.transaction(() => {
      updateFactStatus(ctx.db, id, next.data, now, fact.supersededBy);
      appendEvent(ctx.db, {
        id: ctx.newId(),
        factId: id,
        action: 'retract',
        payload: trimmed.length > 0 ? { from: fact.status, reason: trimmed } : { from: fact.status },
        actor: 'user',
        ts: now,
      });
    });
  } catch (error) {
    return fail(ERROR_CODES.INTERNAL, '撤销事实失败', {
      reason: error instanceof Error ? error.message : 'unknown',
    });
  }

  return ok({ ...fact, status: next.data, updatedAt: now });
}
