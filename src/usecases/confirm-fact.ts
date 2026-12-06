import { appendEvent } from '../db/repository/event-repository.js';
import { findFactById, updateFactStatus } from '../db/repository/fact-repository.js';
import { fail, ok, type Result } from '../domain/result.js';
import { transition } from '../domain/state-machine.js';
import type { Fact } from '../shared/fact.js';
import { ERROR_CODES } from '../shared/codes.js';
import type { UseCaseContext } from './context.js';

/** 确认候选事实。已 active 时幂等返回，不产生新事件 */
export function confirmFact(ctx: UseCaseContext, id: string): Result<Fact> {
  const fact = findFactById(ctx.db, id);
  if (fact === null) {
    return fail(ERROR_CODES.FACT_NOT_FOUND, '事实不存在', { id });
  }
  if (fact.status === 'active') {
    return ok(fact);
  }

  const next = transition(fact.status, 'confirm');
  if (!next.ok) {
    return fail(next.error.code, next.error.message, next.error.detail);
  }

  const now = ctx.clock.nowIso();
  try {
    ctx.db.transaction(() => {
      updateFactStatus(ctx.db, id, next.data, now, null);
      appendEvent(ctx.db, {
        id: ctx.newId(),
        factId: id,
        action: 'confirm',
        payload: { from: fact.status },
        actor: 'user',
        ts: now,
      });
    });
  } catch (error) {
    return fail(ERROR_CODES.INTERNAL, '确认事实失败', {
      reason: error instanceof Error ? error.message : 'unknown',
    });
  }

  return ok({ ...fact, status: next.data, updatedAt: now, supersededBy: null });
}
