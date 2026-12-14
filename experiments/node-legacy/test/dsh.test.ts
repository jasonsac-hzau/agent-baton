import { strict as assert } from 'node:assert';
import { mkdtempSync, writeFileSync, appendFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, describe, test } from 'node:test';
import { zstdCompressSync } from 'node:zlib';
import { encodeProjectPath } from '../src/adapters/dsh/locator.js';
import { readFrames } from '../src/adapters/dsh/frames.js';
import { mapDshRecord } from '../src/adapters/dsh/mapping.js';
import { scoreAgents, type AgentStats } from '../src/domain/route.js';

const CTX = { agent: 'dsh', session: 's-1', seq: 1 };
const dir = mkdtempSync(join(tmpdir(), 'baton-dsh-'));
after(() => rmSync(dir, { recursive: true, force: true }));

function frame(records: readonly unknown[]): Buffer {
  const text = records.map((r) => JSON.stringify(r)).join('\n') + '\n';
  return zstdCompressSync(Buffer.from(text, 'utf8'));
}

function expectEvent(record: unknown) {
  const outcome = mapDshRecord(record, CTX);
  assert.equal(outcome.kind, 'event', `期望事件，实际 ${JSON.stringify(outcome)}`);
  return outcome.kind === 'event' ? outcome.event : null;
}

describe('dsh 项目路径编码', () => {
  test('盘符与分隔符压平', () => {
    assert.equal(encodeProjectPath('C:\\sac\\sac-sheep'), '--C-sac-sac-sheep--');
  });
  test('空格转 ~0020', () => {
    assert.equal(encodeProjectPath('C:\\sac\\dsh bot'), '--C-sac-dsh~0020bot--');
  });
});

describe('dsh 事件映射', () => {
  test('用户消息映射为 ask 并带全文', () => {
    const event = expectEvent({
      type: 'user/message',
      time: 1_790_000_000_000,
      data: { content: [{ type: 'text', text: '读一下工作区内的文件' }] },
    });
    assert.equal(event?.kind, 'ask');
    assert.equal(event?.summary, '读一下工作区内的文件');
    assert.equal(event?.content, '读一下工作区内的文件');
  });

  test('宿主采样提示不算用户消息', () => {
    const outcome = mapDshRecord(
      {
        type: 'user/message',
        time: 1_790_000_000_000,
        data: { content: [{ type: 'text', text: 'Time sampled while preparing turn 102, step 37: 20%' }] },
      },
      CTX,
    );
    assert.equal(outcome.kind, 'drop');
    if (outcome.kind === 'drop') assert.equal(outcome.reason, 'harness-noise');
  });

  test('助手消息映射为 reply 并带全文', () => {
    const event = expectEvent({
      type: 'assistant/message',
      time: 1_790_000_000_000,
      data: { message: { role: 'assistant', content: [{ type: 'text', text: '好的，我先列目录。' }] } },
    });
    assert.equal(event?.kind, 'reply');
    assert.equal(event?.content, '好的，我先列目录。');
  });

  test('pwsh 命令映射为 cmd，目标取可执行名', () => {
    const event = expectEvent({
      type: 'tool/call',
      time: 1_790_000_000_000,
      data: { name: 'pwsh', callId: 'call_00_x', arguments: { command: 'Get-ChildItem -Force', description: '列目录' } },
    });
    assert.equal(event?.kind, 'cmd');
    assert.equal(event?.target, 'Get-ChildItem');
    assert.equal(event?.summary, '列目录');
  });

  test('变量赋值前缀被跳过', () => {
    const event = expectEvent({
      type: 'tool/call',
      time: 1_790_000_000_000,
      data: { name: 'pwsh', arguments: { command: "$py='C:\\\\Python\\\\python.exe'; & $py script.py" } },
    });
    assert.equal(event?.target, '&');
  });

  test('arguments 为 JSON 字符串时也能解析', () => {
    const event = expectEvent({
      type: 'tool/call',
      time: 1_790_000_000_000,
      data: { name: 'read', arguments: '{"path":"src/index.ts"}' },
    });
    assert.equal(event?.target, 'src/index.ts');
  });

  test('edit 映射为 mod，write 同样', () => {
    const edit = expectEvent({
      type: 'tool/call',
      time: 1_790_000_000_000,
      data: { name: 'edit', arguments: { path: 'src/a.ts' } },
    });
    assert.equal(edit?.kind, 'mod');
    const write = expectEvent({
      type: 'tool/call',
      time: 1_790_000_000_000,
      data: { name: 'write', arguments: { path: 'src/b.ts' } },
    });
    assert.equal(write?.kind, 'mod');
  });

  test('结构性事件与未知工具被丢弃', () => {
    assert.equal(mapDshRecord({ type: 'turn/start', data: { turn: 1 } }, CTX).kind, 'drop');
    assert.equal(
      mapDshRecord({ type: 'tool/call', data: { name: 'job_kill' } }, CTX).kind,
      'drop',
    );
  });
});

describe('dsh 多帧增量读取', () => {
  test('拼接帧可全部解出，游标只推进完整帧', async () => {
    const file = join(dir, 'session.v4.jsonl.zstd');
    writeFileSync(file, frame([{ type: 'turn/start', data: { turn: 1 } }]), 'binary');

    const first = await readFrames(file, 0);
    assert.equal(first.frames, 1);
    assert.equal(first.lines.length, 1);

    appendFileSync(file, frame([{ type: 'user/message', data: { content: [] } }]), 'binary');
    const second = await readFrames(file, first.nextOffset);
    assert.equal(second.frames, 1, '只应解出新追加的那一帧');

    const again = await readFrames(file, second.nextOffset);
    assert.equal(again.frames, 0, '无新增时不应重复解码');
  });

  test('末尾半帧不推进游标', async () => {
    const file = join(dir, 'partial.v4.jsonl.zstd');
    const whole = frame([{ type: 'user/message', data: { content: [{ type: 'text', text: 'x' }] } }]);
    const half = whole.subarray(0, Math.floor(whole.length / 2));
    writeFileSync(file, half, 'binary');

    const result = await readFrames(file, 0);
    assert.equal(result.lines.length, 0, '不完整帧必须丢弃');
    assert.equal(result.nextOffset, 0, '游标不能前进');
  });
});

describe('工具路由打分', () => {
  const wb: AgentStats = { agent: 'workbuddy', turns: 50, steps: 900, files: 180, failures: 12, replies: 120 };
  const dsh: AgentStats = { agent: 'dsh', turns: 12, steps: 600, files: 40, failures: 30, replies: 30 };

  test('重构类任务偏向改动量大、失败率低的一方', () => {
    const scores = scoreAgents([wb, dsh], '重构 adapters，多文件拆分');
    assert.equal(scores[0]?.agent, 'workbuddy');
  });

  test('每条建议都带可核对的数字', () => {
    const scores = scoreAgents([wb, dsh], '重构');
    assert.ok((scores[0]?.reasons.length ?? 0) >= 2);
    assert.match(scores[0]?.reasons.join(' ') ?? '', /\d/u);
  });

  test('样本不足时明确标注', () => {
    const small: AgentStats = { agent: 'x', turns: 2, steps: 10, files: 1, failures: 0, replies: 1 };
    const scores = scoreAgents([small], '重构');
    assert.match(scores[0]?.reasons.join(' ') ?? '', /样本偏少/u);
  });

  test('没有任何数据时返回空数组', () => {
    assert.deepEqual(scoreAgents([], '重构'), []);
  });
});
