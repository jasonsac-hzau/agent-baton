import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import {
  aggregateTurns,
  recentTurns,
  summarizeTurn,
} from '../src/domain/turns.js';
import type { EventKind, StreamEvent } from '../src/shared/event.js';

let seq = 0;

function ev(kind: EventKind, ts: string, target = '', summary = ''): StreamEvent {
  seq += 1;
  return { seq, ts, kind, target, summary, ref: '', agent: 'workbuddy', session: 's1' };
}

const T = (m: number): string => `2026-12-07T10:${String(m).padStart(2, '0')}:00.000Z`;

describe('轮次聚合', () => {
  test('单个 ask 与其后步骤归为同一轮', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', '开始做 P1'),
      ev('mod', T(2), 'src/a.ts'),
      ev('cmd', T(3), 'npm', '跑测试'),
    ]);
    assert.equal(turns.length, 1);
    assert.equal(turns[0]?.steps.length, 2);
    assert.equal(turns[0]?.endedAt, T(3));
  });

  test('两个 ask 切成两轮', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', '第一件事'),
      ev('mod', T(2), 'a.ts'),
      ev('ask', T(5), '', '第二件事'),
      ev('mod', T(6), 'b.ts'),
    ]);
    assert.equal(turns.length, 2);
    assert.equal(turns[0]?.steps.length, 1);
    assert.equal(turns[1]?.steps.length, 1);
  });

  test('首个 ask 之前的事件被丢弃', () => {
    const turns = aggregateTurns([
      ev('mod', T(1), 'old.ts'),
      ev('ask', T(2), '', '开始'),
      ev('mod', T(3), 'new.ts'),
    ]);
    assert.equal(turns.length, 1);
    assert.equal(turns[0]?.steps.length, 1);
  });

  test('只有 ask 的空轮保留，endedAt 为 null', () => {
    const turns = aggregateTurns([ev('ask', T(1), '', '问了一句')]);
    assert.equal(turns.length, 1);
    assert.equal(turns[0]?.steps.length, 0);
    assert.equal(turns[0]?.endedAt, null);
  });

  test('空事件集返回空数组', () => {
    assert.deepEqual(aggregateTurns([]), []);
  });

  test('文件数按去重计算，操作数含读取与命令', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', '改两个文件'),
      ev('mod', T(2), 'a.ts'),
      ev('mod', T(3), 'a.ts'),
      ev('mod', T(4), 'b.ts'),
      ev('cmd', T(5), 'npm'),
      ev('read', T(6), 'c.ts'),
    ]);
    const turn = turns[0];
    assert.equal(turn?.fileCount, 2);
    assert.equal(turn?.toolCalls, 5);
  });

  test('失败按摘要弱信号计数', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', '跑测试'),
      ev('cmd', T(2), 'npm', 'verify 失败'),
      ev('cmd', T(3), 'npm', '构建通过'),
    ]);
    assert.equal(turns[0]?.failures, 1);
  });

  test('轮 id 由会话与序号构成且唯一', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', 'a'),
      ev('ask', T(2), '', 'b'),
    ]);
    assert.equal(turns[0]?.id, 's1-0');
    assert.equal(turns[1]?.id, 's1-1');
  });
});

describe('辅助函数', () => {
  test('recentTurns 返回尾部 N 轮', () => {
    const turns = aggregateTurns([
      ev('ask', T(1), '', 'a'),
      ev('ask', T(2), '', 'b'),
      ev('ask', T(3), '', 'c'),
    ]);
    assert.deepEqual(recentTurns(turns, 2).map((t) => t.userInput.summary), ['b', 'c']);
  });

  test('recentTurns 对超长 limit 返回全部', () => {
    const turns = aggregateTurns([ev('ask', T(1), '', 'a')]);
    assert.equal(recentTurns(turns, 99).length, 1);
  });

  test('summarizeTurn 只对话时返回固定文案', () => {
    const turns = aggregateTurns([ev('ask', T(1), '', 'a'), ev('reply', T(2), '', '好的')]);
    assert.equal(summarizeTurn(turns[0]!), '仅对话');
  });
});
