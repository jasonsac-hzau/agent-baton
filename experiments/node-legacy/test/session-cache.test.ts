import { strict as assert } from 'node:assert';
import { mkdtempSync, writeFileSync, appendFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, describe, test } from 'node:test';
import { readSessionIncremental, clearSessionCache } from '../src/server/session-cache.js';

const ROOT = '/proj';
const sessionDir = mkdtempSync(join(tmpdir(), 'baton-cache-'));
const sessionFile = join(sessionDir, 'session.jsonl');

after(() => {
  rmSync(sessionDir, { recursive: true, force: true });
});

function askRecord(index: number): string {
  return `${JSON.stringify({
    type: 'message',
    role: 'user',
    timestamp: 1_700_000_000_000 + index * 1000,
    id: `m-${index}`,
    content: [{ type: 'text', text: `第 ${index} 轮提问的内容` }],
  })}\n`;
}

const OPTIONS = { rootPath: ROOT, agent: 'workbuddy', session: 's-1' };

describe('会话增量读取', () => {
  test('首次读取解析全部行，重复读取不再读盘', async () => {
    clearSessionCache();
    writeFileSync(sessionFile, askRecord(1) + askRecord(2), 'utf8');

    const first = await readSessionIncremental(sessionFile, OPTIONS);
    assert.equal(first.state.events.length, 2);
    assert.ok(first.parsedBytes > 0);

    const second = await readSessionIncremental(sessionFile, OPTIONS);
    assert.equal(second.state.events.length, 2);
    assert.equal(second.parsedBytes, 0, '文件未变化时不应再读磁盘');
  });

  test('追加内容只解析新增行，历史事件保留', async () => {
    clearSessionCache();
    writeFileSync(sessionFile, askRecord(1), 'utf8');
    await readSessionIncremental(sessionFile, OPTIONS);

    appendFileSync(sessionFile, askRecord(2) + askRecord(3), 'utf8');
    const next = await readSessionIncremental(sessionFile, OPTIONS);

    assert.equal(next.state.events.length, 3, '新增两行应追加到已有事件之后');
    assert.deepEqual(
      next.state.events.map((e) => e.seq),
      [1, 2, 3],
      'seq 必须延续真实行号，不能从 1 重新开始',
    );
    assert.equal(next.state.totalLines, 3);
  });

  test('末尾半行不消费，补全后才计入', async () => {
    clearSessionCache();
    const full = askRecord(1);
    const half = full.slice(0, Math.floor(full.length / 2));
    writeFileSync(sessionFile, half, 'utf8');

    const first = await readSessionIncremental(sessionFile, OPTIONS);
    assert.equal(first.state.events.length, 0, '不完整的行必须丢弃');

    appendFileSync(sessionFile, full.slice(half.length), 'utf8');
    const second = await readSessionIncremental(sessionFile, OPTIONS);
    assert.equal(second.state.events.length, 1, '补全后应被解析');
  });

  test('文件被截断时重建缓存而不是报错', async () => {
    clearSessionCache();
    writeFileSync(sessionFile, askRecord(1) + askRecord(2) + askRecord(3), 'utf8');
    await readSessionIncremental(sessionFile, OPTIONS);

    writeFileSync(sessionFile, askRecord(9), 'utf8');
    const after = await readSessionIncremental(sessionFile, OPTIONS);

    assert.equal(after.state.events.length, 1);
    assert.equal(after.state.events[0]?.seq, 1);
  });
});
