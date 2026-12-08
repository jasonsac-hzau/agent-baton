import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { buildTimeline } from '../src/domain/timeline.js';
import type { StreamEvent } from '../src/shared/event.js';

function ev(partial: Partial<StreamEvent> & { ts: string; kind: StreamEvent['kind'] }): StreamEvent {
  return {
    id: `${partial.kind}-${partial.ts}`,
    kind: partial.kind,
    ts: partial.ts,
    seq: partial.seq ?? 1,
    agent: partial.agent ?? 'x',
    session: 's',
    target: partial.target ?? '',
    summary: partial.summary ?? '',
    ref: '',
  } as StreamEvent;
}

const NOW = Date.parse('2026-12-08T12:00:00.000Z');

describe('时间线合并', () => {
  test('按时间升序合并两个 agent', () => {
    const result = buildTimeline(
      [
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T11:59:00.000Z', kind: 'mod' })] },
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T11:58:00.000Z', kind: 'cmd' })] },
      ],
      { nowMs: NOW },
    );
    assert.deepEqual(
      result.events.map((item) => item.agent),
      ['dsh', 'workbuddy'],
    );
  });

  test('limit 保留最后 N 条', () => {
    const events = Array.from({ length: 5 }, (_, i) =>
      ev({ ts: `2026-12-08T11:5${i}:00.000Z`, kind: 'read', seq: i }),
    );
    const result = buildTimeline([{ agent: 'a', events }], { limit: 2, nowMs: NOW });
    assert.equal(result.events.length, 2);
    assert.equal(result.events[1]?.seq, 4);
  });
});

describe('活跃度', () => {
  test('90 秒内有事件算运行中', () => {
    const result = buildTimeline(
      [
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T11:59:30.000Z', kind: 'mod' })] },
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T11:50:00.000Z', kind: 'cmd' })] },
      ],
      { nowMs: NOW },
    );
    assert.equal(result.activity.find((a) => a.agent === 'workbuddy')?.running, true);
    assert.equal(result.activity.find((a) => a.agent === 'dsh')?.running, false);
  });

  test('没有事件的 agent 不算运行中', () => {
    const result = buildTimeline([{ agent: 'datalens', events: [] }], { nowMs: NOW });
    assert.equal(result.activity[0]?.running, false);
    assert.equal(result.activity[0]?.lastEventAt, null);
  });
});

describe('并行冲突', () => {
  test('两个 agent 十分钟内改同一文件 → 冲突', () => {
    const result = buildTimeline(
      [
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T11:55:00.000Z', kind: 'mod', target: 'src/a.ts' })] },
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T11:58:00.000Z', kind: 'mod', target: 'src/a.ts' })] },
      ],
      { nowMs: NOW },
    );
    assert.equal(result.conflicts.length, 1);
    assert.deepEqual([...result.conflicts[0]!.agents].sort(), ['dsh', 'workbuddy']);
  });

  test('超出时间窗不算冲突', () => {
    const result = buildTimeline(
      [
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'mod', target: 'src/a.ts' })] },
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T11:58:00.000Z', kind: 'mod', target: 'src/a.ts' })] },
      ],
      { nowMs: NOW },
    );
    assert.equal(result.conflicts.length, 0);
  });

  test('同一 agent 重复改同一文件不算冲突', () => {
    const events = [
      ev({ ts: '2026-12-08T11:55:00.000Z', kind: 'mod', target: 'src/a.ts', seq: 1 }),
      ev({ ts: '2026-12-08T11:56:00.000Z', kind: 'mod', target: 'src/a.ts', seq: 2 }),
    ];
    const result = buildTimeline([{ agent: 'workbuddy', events }], { nowMs: NOW });
    assert.equal(result.conflicts.length, 0);
  });

  test('命令撞同一目标不算冲突（只统计修改）', () => {
    const result = buildTimeline(
      [
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T11:55:00.000Z', kind: 'cmd', target: 'npm' })] },
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T11:56:00.000Z', kind: 'cmd', target: 'npm' })] },
      ],
      { nowMs: NOW },
    );
    assert.equal(result.conflicts.length, 0);
  });
});
