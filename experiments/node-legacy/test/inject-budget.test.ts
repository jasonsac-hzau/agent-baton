import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import {
  estimateTokens,
  rankFacts,
  selectForInjection,
} from '../src/domain/inject-budget.js';
import type { Fact, FactKind } from '../src/shared/fact.js';

function makeFact(id: string, kind: FactKind, value: string, updatedAt: string): Fact {
  return {
    id,
    projectId: 'p1',
    scope: 'project',
    scopeRef: '',
    kind,
    key: `k-${id}`,
    value,
    confidence: 1,
    status: 'active',
    sourceTool: 'manual',
    sourceSession: '',
    createdAt: updatedAt,
    updatedAt,
    supersededBy: null,
  };
}

describe('注入预算', () => {
  test('中文按字计数，英文按 4 字符 1 token', () => {
    assert.equal(estimateTokens('中文'), 2);
    assert.equal(estimateTokens('abcd'), 1);
    assert.equal(estimateTokens(''), 0);
  });

  test('排序优先约束，其次决策', () => {
    const facts = [
      makeFact('a', '陷阱', '陷阱内容', '2026-12-04T00:00:00.000Z'),
      makeFact('b', '约束', '约束内容', '2026-12-01T00:00:00.000Z'),
      makeFact('c', '决策', '决策内容', '2026-12-03T00:00:00.000Z'),
    ];
    assert.deepEqual(rankFacts(facts).map((f) => f.id), ['b', 'c', 'a']);
  });

  test('同权重时新事实优先', () => {
    const facts = [
      makeFact('old', '约束', '旧', '2026-12-01T00:00:00.000Z'),
      makeFact('new', '约束', '新', '2026-12-04T00:00:00.000Z'),
    ];
    assert.deepEqual(rankFacts(facts).map((f) => f.id), ['new', 'old']);
  });

  test('预算充足时全部选中', () => {
    const facts = [makeFact('a', '约束', '短', '2026-12-04T00:00:00.000Z')];
    const out = selectForInjection({ facts, maxTokens: 100 });
    assert.equal(out.selected.length, 1);
    assert.equal(out.truncated.length, 0);
  });

  test('预算不足时截断低优先级项并记录 id', () => {
    const facts = [
      makeFact('c1', '约束', '约束需要占用的内容', '2026-12-04T00:00:00.000Z'),
      makeFact('t1', '陷阱', '陷阱需要占用的内容', '2026-12-04T00:00:00.000Z'),
    ];
    const out = selectForInjection({ facts, maxTokens: 20 });
    assert.deepEqual(out.selected.map((f) => f.id), ['c1']);
    assert.deepEqual(out.truncated, ['t1']);
  });

  test('全部超预算时返回空集而不是超发', () => {
    const facts = [makeFact('c1', '约束', '很长'.repeat(50), '2026-12-04T00:00:00.000Z')];
    const out = selectForInjection({ facts, maxTokens: 10 });
    assert.equal(out.selected.length, 0);
    assert.deepEqual(out.truncated, ['c1']);
    assert.equal(out.usedTokens, 0);
  });

  test('空输入不报错', () => {
    const out = selectForInjection({ facts: [], maxTokens: 100 });
    assert.equal(out.selected.length, 0);
    assert.equal(out.usedTokens, 0);
  });
});
