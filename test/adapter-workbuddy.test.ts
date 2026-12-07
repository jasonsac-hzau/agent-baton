import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { mapRecord, type RecordContext } from '../src/adapters/workbuddy/mapping.js';
import { collapseEvents } from '../src/domain/collapse.js';
import type { StreamEvent } from '../src/shared/event.js';

const ROOT = 'C:/sac/agent-baton';
const BASE_TS = Date.parse('2026-12-06T13:00:00.000Z');

function ctx(seq = 1): RecordContext {
  return { rootPath: ROOT, agent: 'workbuddy', session: 's1', seq };
}

function toolCall(name: string, args: Record<string, unknown>, ts = BASE_TS): unknown {
  return {
    type: 'function_call',
    id: 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee',
    timestamp: ts,
    name,
    arguments: JSON.stringify(args),
  };
}

function reasoningRecord(text: string, ts = BASE_TS): unknown {
  return { type: 'reasoning', id: 'r1', timestamp: ts, rawContent: [{ type: 'reasoning_text', text }] };
}

function messageRecord(role: string, text: string, ts = BASE_TS): unknown {
  return { type: 'message', id: 'm1', timestamp: ts, role, content: [{ type: 'input_text', text }] };
}

function expectEvent(raw: unknown, options = { includeDecisions: false }) {
  const outcome = mapRecord(raw, ctx(), options);
  assert.equal(outcome.kind, 'event', `期望事件，实际丢弃：${outcome.kind === 'drop' ? outcome.reason : ''}`);
  if (outcome.kind !== 'event') throw new Error('unreachable');
  return outcome.event;
}

function expectDrop(raw: unknown, options = { includeDecisions: false }) {
  const outcome = mapRecord(raw, ctx(), options);
  assert.equal(outcome.kind, 'drop');
  if (outcome.kind !== 'drop') throw new Error('unreachable');
  return outcome.reason;
}

describe('工具调用映射', () => {
  test('Edit 映射为 mod，目标是相对路径，摘要为空', () => {
    const event = expectEvent(toolCall('Edit', { file_path: 'C:\\sac\\agent-baton\\src\\db\\driver.ts' }));
    assert.equal(event.kind, 'mod');
    assert.equal(event.target, 'src/db/driver.ts');
    assert.equal(event.summary, '');
  });

  test('Write 同样映射为 mod', () => {
    assert.equal(expectEvent(toolCall('Write', { file_path: `${ROOT}/a.ts` })).kind, 'mod');
  });

  test('Bash 映射为 cmd，目标取真实命令名而非 cd', () => {
    const event = expectEvent(
      toolCall('Bash', { command: 'cd "C:/sac/agent-baton" && python - <<PY\nprint(1)', description: '采样结构' }),
    );
    assert.equal(event.kind, 'cmd');
    assert.equal(event.target, 'python');
    assert.equal(event.summary, '采样结构');
  });

  test('Read 映射为 read，目标为文件相对路径', () => {
    const event = expectEvent(toolCall('Read', { file_path: `${ROOT}/docs/README.md` }));
    assert.equal(event.kind, 'read');
    assert.equal(event.target, 'docs/README.md');
    assert.equal(event.summary, '');
  });

  test('AskUserQuestion 映射为 ask', () => {
    assert.equal(expectEvent(toolCall('AskUserQuestion', {})).kind, 'ask');
  });

  test('未映射工具被丢弃并记录工具名', () => {
    assert.equal(expectDrop(toolCall('DeferExecuteTool', {})), 'unmapped-tool:DeferExecuteTool');
    assert.equal(expectDrop(toolCall('ToolSearch', {})), 'unmapped-tool:ToolSearch');
  });

  test('摘要命中密钥模式时整条丢弃', () => {
    const reason = expectDrop(toolCall('Bash', { command: 'export KEY=sk-abcdefghijklmnop', description: 'sk-abcdefghijklmnop' }));
    assert.equal(reason, 'secret-pattern');
  });
});

describe('记录类型分派', () => {
  test('function_call_result 丢弃', () => {
    assert.equal(expectDrop({ type: 'function_call_result', timestamp: BASE_TS }), 'result-of-call');
  });

  test('file-history-snapshot 丢弃（与写入重复）', () => {
    assert.equal(expectDrop({ type: 'file-history-snapshot', timestamp: BASE_TS }), 'duplicate-of-write');
  });

  test('助手消息映射为 reply，摘要取首句', () => {
    const event = expectEvent(messageRecord('assistant', '这是一段回复。后面还有更多内容。'));
    assert.equal(event.kind, 'reply');
    assert.equal(event.summary, '这是一段回复');
  });

  test('会话元数据丢弃', () => {
    assert.equal(expectDrop({ type: 'session-meta', timestamp: BASE_TS }), 'session-metadata');
  });

  test('未知类型记录具体类型名', () => {
    assert.equal(expectDrop({ type: 'mystery', timestamp: BASE_TS }), 'unknown-type:mystery');
  });

  test('缺少合法时间戳时丢弃', () => {
    assert.equal(expectDrop({ type: 'message', role: 'user', content: [] }), 'invalid-timestamp');
  });
});

describe('用户消息', () => {
  test('用户消息映射为 ask', () => {
    const event = expectEvent(messageRecord('user', '继续，批 B 先跑 adapter.ts 看看能解析多少条'));
    assert.equal(event.kind, 'ask');
    assert.match(event.summary, /批 B/);
  });

  test('剥离 system-reminder 注入块后取真实内容', () => {
    const raw = messageRecord(
      'user',
      '<system-reminder data-role="user-context"><current-expert>吴八哥</current-expert></system-reminder>\n实际的问题在这里',
    );
    const event = expectEvent(raw);
    assert.equal(event.summary, '实际的问题在这里');
  });

  test('剥离后为空的消息丢弃', () => {
    assert.equal(
      expectDrop(messageRecord('user', '<system-reminder>只有注入内容</system-reminder>')),
      'empty-message-after-strip',
    );
  });
});

describe('决策识别', () => {
  test('默认不输出决策事件', () => {
    assert.equal(expectDrop(reasoningRecord('用户决定：先做批 A 再做批 B')), 'decisions-disabled');
  });

  test('开启后识别用户意图句', () => {
    const event = expectEvent(reasoningRecord('用户决定：先用本地 Web 开发，后续套壳'), {
      includeDecisions: true,
    });
    assert.equal(event.kind, 'dec');
    assert.match(event.summary, /用户决定/);
  });

  test('开启后仍丢弃纯过程叙述', () => {
    assert.equal(
      expectDrop(reasoningRecord('现在写 parser.ts，然后跑测试'), { includeDecisions: true }),
      'reasoning-not-decision',
    );
  });

  test('开启后丢弃 Markdown 标题与列表项', () => {
    assert.equal(
      expectDrop(reasoningRecord('## 用户决定的方案如下'), { includeDecisions: true }),
      'reasoning-not-decision',
    );
    assert.equal(
      expectDrop(reasoningRecord('- 用户决定先做批 A'), { includeDecisions: true }),
      'reasoning-not-decision',
    );
  });
});

describe('事件聚合', () => {
  function ev(seq: number, kind: StreamEvent['kind'], target: string, offsetMs: number): StreamEvent {
    return {
      seq,
      ts: new Date(BASE_TS + offsetMs).toISOString(),
      kind,
      target,
      summary: '',
      ref: '',
      agent: 'workbuddy',
      session: 's1',
    };
  }

  test('同一文件在窗口内连续修改合并为一条', () => {
    const events = [
      ev(1, 'mod', 'src/a.ts', 0),
      ev(2, 'mod', 'src/a.ts', 60_000),
      ev(3, 'mod', 'src/a.ts', 120_000),
    ];
    const collapsed = collapseEvents(events);
    assert.equal(collapsed.length, 1);
    assert.equal(collapsed[0]?.repeat, 3);
  });

  test('超出窗口不合并', () => {
    const events = [ev(1, 'mod', 'src/a.ts', 0), ev(2, 'mod', 'src/a.ts', 10 * 60_000)];
    assert.equal(collapseEvents(events).length, 2);
  });

  test('不同文件不合并', () => {
    const events = [ev(1, 'mod', 'src/a.ts', 0), ev(2, 'mod', 'src/b.ts', 1000)];
    assert.equal(collapseEvents(events).length, 2);
  });

  test('中间插入其它类型会打断合并', () => {
    const events = [
      ev(1, 'mod', 'src/a.ts', 0),
      ev(2, 'cmd', 'npm', 1000),
      ev(3, 'mod', 'src/a.ts', 2000),
    ];
    assert.equal(collapseEvents(events).length, 3);
  });
});
