import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { buildMessages } from '../src/domain/messages.js';
import type { StreamEvent } from '../src/shared/event.js';

function ev(partial: Partial<StreamEvent> & { ts: string; kind: StreamEvent['kind'] }): StreamEvent {
  return {
    seq: partial.seq ?? 1,
    ts: partial.ts,
    kind: partial.kind,
    target: partial.target ?? '',
    summary: partial.summary ?? '',
    ref: '',
    agent: partial.agent ?? 'workbuddy',
    session: 's',
    ...(partial.content === undefined ? {} : { content: partial.content }),
  };
}

describe('消息投影', () => {
  test('提问与回复优先用全文，缺省回退摘要', () => {
    const result = buildMessages(
      [
        {
          agent: 'workbuddy',
          events: [
            ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'ask', summary: '摘要', content: '完整提问' }),
            ev({ ts: '2026-12-08T10:01:00.000Z', kind: 'reply', seq: 2, summary: '摘要', content: '完整回复' }),
            ev({ ts: '2026-12-08T10:02:00.000Z', kind: 'reply', seq: 3, summary: '只有摘要' }),
          ],
        },
      ],
      { limit: 10 },
    );
    assert.deepEqual(result.messages.map((m) => m.text), ['完整提问', '完整回复', '只有摘要']);
  });

  test('连续工具事件合并成一张卡片', () => {
    const result = buildMessages(
      [
        {
          agent: 'dsh',
          events: [
            ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'mod', target: 'a.ts' }),
            ev({ ts: '2026-12-08T10:00:30.000Z', kind: 'mod', target: 'b.ts', seq: 2 }),
            ev({ ts: '2026-12-08T10:01:00.000Z', kind: 'cmd', target: 'npm', summary: 'exit code 1', seq: 3 }),
            ev({ ts: '2026-12-08T10:02:00.000Z', kind: 'reply', seq: 4, summary: '好了' }),
          ],
        },
      ],
      { limit: 10 },
    );
    assert.equal(result.messages.length, 2);
    assert.equal(result.messages[0]?.role, 'tool');
    assert.equal(result.messages[0]?.tools.length, 3);
    assert.equal(result.messages[0]?.tools[2]?.failed, true);
  });

  test('dec / fact 不产生消息', () => {
    const result = buildMessages(
      [{ agent: 'x', events: [ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'dec' })] }],
      { limit: 10 },
    );
    assert.equal(result.messages.length, 0);
  });

  test('多 agent 合并后按时间升序', () => {
    const result = buildMessages(
      [
        { agent: 'dsh', events: [ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'ask' })] },
        { agent: 'workbuddy', events: [ev({ ts: '2026-12-08T09:59:00.000Z', kind: 'ask' })] },
      ],
      { limit: 10 },
    );
    assert.deepEqual(result.messages.map((m) => m.agent), ['workbuddy', 'dsh']);
  });

  test('since 只返回更新的消息，并给出 cursor', () => {
    const events = Array.from({ length: 4 }, (_, i) =>
      ev({ ts: `2026-12-08T10:0${i}:00.000Z`, kind: 'ask', seq: i }),
    );
    const page = buildMessages([{ agent: 'a', events }], {
      limit: 10,
      since: '2026-12-08T10:01:00.000Z',
    });
    assert.deepEqual(page.messages.map((m) => m.ts), [
      '2026-12-08T10:02:00.000Z',
      '2026-12-08T10:03:00.000Z',
    ]);
    assert.equal(page.cursor, '2026-12-08T10:03:00.000Z');
    assert.equal(page.hasMore, false);
  });

  test('since 无新消息时返回空数组并保留游标', () => {
    const events = [ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'ask' })];
    const page = buildMessages([{ agent: 'a', events }], {
      limit: 10,
      since: '2026-12-08T10:00:00.000Z',
    });
    assert.equal(page.messages.length, 0);
    assert.equal(page.cursor, '2026-12-08T10:00:00.000Z');
  });

  test('首次加载（无 since）返回全量并带 cursor', () => {
    const events = [ev({ ts: '2026-12-08T10:00:00.000Z', kind: 'ask' })];
    const page = buildMessages([{ agent: 'a', events }], { limit: 10 });
    assert.equal(page.messages.length, 1);
    assert.equal(page.cursor, '2026-12-08T10:00:00.000Z');
    assert.equal(page.hasMore, false);
  });

  test('before 游标与 hasMore', () => {
    const events = Array.from({ length: 5 }, (_, i) =>
      ev({ ts: `2026-12-08T10:0${i}:00.000Z`, kind: 'ask', seq: i }),
    );
    const page = buildMessages([{ agent: 'a', events }], { limit: 2 });
    assert.equal(page.messages.length, 2);
    assert.equal(page.hasMore, true);
    assert.equal(page.messages[1]?.ts, '2026-12-08T10:04:00.000Z');

    const older = buildMessages([{ agent: 'a', events }], {
      limit: 2,
      before: '2026-12-08T10:03:00.000Z',
    });
    assert.equal(older.messages[1]?.ts, '2026-12-08T10:02:00.000Z');
  });
});
