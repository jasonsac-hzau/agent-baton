import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import {
  canTransition,
  isTerminal,
  requiresResolve,
  transition,
} from '../src/domain/state-machine.js';
import { ERROR_CODES } from '../src/shared/codes.js';

describe('事实状态机', () => {
  test('pending 确认后变为 active', () => {
    const r = transition('pending', 'confirm');
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data, 'active');
  });

  test('pending 撤销后变为 retracted', () => {
    const r = transition('pending', 'retract');
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data, 'retracted');
  });

  test('采集冲突使 pending 变为 conflicted', () => {
    const r = transition('pending', 'conflict');
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data, 'conflicted');
  });

  test('active 可被取代、撤销、判定过期', () => {
    const supersede = transition('active', 'supersede');
    const retract = transition('active', 'retract');
    const stale = transition('active', 'stale');
    assert.equal(supersede.ok && supersede.data, 'superseded');
    assert.equal(retract.ok && retract.data, 'retracted');
    assert.equal(stale.ok && stale.data, 'stale');
  });

  test('conflicted 必须通过 resolve 处理', () => {
    assert.equal(requiresResolve('conflicted'), true);
    assert.equal(canTransition('conflicted', 'confirm'), false);
    const r = transition('conflicted', 'resolve');
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data, 'active');
  });

  test('stale 可复活', () => {
    const r = transition('stale', 'revive');
    assert.equal(r.ok, true);
    if (r.ok) assert.equal(r.data, 'active');
  });

  test('retracted 是终态，任何动作都被拒绝', () => {
    assert.equal(isTerminal('retracted'), true);
    for (const action of ['confirm', 'retract', 'supersede', 'revive', 'resolve'] as const) {
      const r = transition('retracted', action);
      assert.equal(r.ok, false);
      if (!r.ok) assert.equal(r.error.code, ERROR_CODES.STATE_INVALID);
    }
  });

  test('superseded 是终态，不可复活', () => {
    assert.equal(isTerminal('superseded'), true);
    const r = transition('superseded', 'revive');
    assert.equal(r.ok, false);
  });

  test('非法转移返回 STATE_INVALID 且带上下文', () => {
    const r = transition('pending', 'supersede');
    assert.equal(r.ok, false);
    if (!r.ok) {
      assert.equal(r.error.code, ERROR_CODES.STATE_INVALID);
      assert.deepEqual(r.error.detail, { from: 'pending', action: 'supersede' });
    }
  });
});
