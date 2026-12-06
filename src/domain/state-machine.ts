import type { FactStatus } from '../shared/fact.js';
import { ERROR_CODES } from '../shared/codes.js';
import { fail, ok, type Result } from './result.js';

export const FACT_ACTIONS = [
  'confirm',
  'retract',
  'conflict',
  'supersede',
  'stale',
  'revive',
  'resolve',
] as const;
export type FactAction = (typeof FACT_ACTIONS)[number];

type TransitionTable = Readonly<Record<FactStatus, Readonly<Partial<Record<FactAction, FactStatus>>>>>;

/**
 * 状态转移表，与 docs/10-architecture/DATA-MODEL.md §4 一一对应。
 * 空对象表示终态，任何 action 都不合法。
 */
const TRANSITIONS: TransitionTable = {
  pending: {
    confirm: 'active',
    retract: 'retracted',
    conflict: 'conflicted',
  },
  active: {
    retract: 'retracted',
    supersede: 'superseded',
    stale: 'stale',
    conflict: 'conflicted',
  },
  conflicted: {
    resolve: 'active',
    retract: 'retracted',
    supersede: 'superseded',
  },
  stale: {
    revive: 'active',
    retract: 'retracted',
    supersede: 'superseded',
  },
  superseded: {},
  retracted: {},
};

export function canTransition(from: FactStatus, action: FactAction): boolean {
  return TRANSITIONS[from][action] !== undefined;
}

export function transition(from: FactStatus, action: FactAction): Result<FactStatus> {
  const next = TRANSITIONS[from][action];
  if (next === undefined) {
    return fail(
      ERROR_CODES.STATE_INVALID,
      `状态 ${from} 不允许执行 ${action}`,
      { from, action },
    );
  }
  return ok(next);
}

export function isTerminal(status: FactStatus): boolean {
  return Object.keys(TRANSITIONS[status]).length === 0;
}

/** 只有这两种状态可被用户确认 */
export function isConfirmable(status: FactStatus): boolean {
  return status === 'pending';
}

/** 冲突必须走 resolve，不能直接 confirm */
export function requiresResolve(status: FactStatus): boolean {
  return status === 'conflicted';
}
