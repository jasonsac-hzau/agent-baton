import { strict as assert } from 'node:assert';
import { appendFileSync, mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, describe, test } from 'node:test';
import { findLatestSession, listWorkspaces, sessionsRoot } from '../src/adapters/datalens/locator.js';
import { clearDatalensCache, parseDatalensSession } from '../src/adapters/datalens/parser.js';

const dir = mkdtempSync(join(tmpdir(), 'baton-datalens-'));
const previousAppData = process.env.APPDATA;

after(() => {
  if (previousAppData === undefined) delete process.env.APPDATA;
  else process.env.APPDATA = previousAppData;
  rmSync(dir, { recursive: true, force: true });
});

function record(value: unknown): string {
  return `${JSON.stringify(value)}\n`;
}

/** 每次按真实文件大小构造，size 为 0 时解析器会认为无新增 */
function sessionFor(logPath: string) {
  return {
    logPath,
    metaPath: join(dir, 'meta.json'),
    sessionId: 'session-test',
    workspace: 'C:/proj',
    title: '测试会话',
    size: statSync(logPath).size,
    mtimeMs: 0,
  };
}

describe('DataLens 记录映射', () => {
  test('header / truncate / 结构性记录被丢弃', async () => {
    const file = join(dir, 'shapes.jsonl');
    writeFileSync(
      file,
      record({ v: 1, t: 'header', id: 'session-x', title: 'T', workspace: 'C:/proj' }) +
        record({ v: 1, t: 'truncate', keep: 5 }) +
        record({ v: 1, t: 'turn', id: 't1', phase: 'start' }) +
        record({ v: 1, t: 'meta', id: 'm1' }),
      'utf8',
    );
    clearDatalensCache();
    const result = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });
    assert.equal(result.events.length, 0);
    assert.equal(result.stats.parsed, 0);
  });

  test('user/assistant 映射为 ask/reply，reply 带全文', async () => {
    const file = join(dir, 'chat.jsonl');
    writeFileSync(
      file,
      record({ v: 1, t: 'msg', mid: 'm1', m: { role: 'user', content: '查一下 Neo4j 连接', ts: 1_790_000_000_000 } }) +
        record({
          v: 1,
          t: 'msg',
          mid: 'm2',
          m: { role: 'assistant', content: '先看端口。\n再看配置。', ts: 1_790_000_001_000 },
        }),
      'utf8',
    );
    clearDatalensCache();
    const result = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });
    assert.equal(result.events.length, 2);
    assert.equal(result.events[0]?.kind, 'ask');
    assert.equal(result.events[0]?.summary, '查一下 Neo4j 连接');
    assert.equal(result.events[1]?.kind, 'reply');
    assert.equal(result.events[1]?.summary, '先看端口。');
    assert.equal(result.events[1]?.content, '先看端口。\n再看配置。');
  });

  test('tool 消息按工具名分类，命令取可执行名', async () => {
    const file = join(dir, 'tools.jsonl');
    writeFileSync(
      file,
      record({
        v: 1,
        t: 'msg',
        mid: 'm1',
        m: { role: 'tool', name: 'run_command', content: '命令：x', arguments: { command: 'cd /tmp && node app.js' }, ts: 1_790_000_000_000, status: 'ok' },
      }) +
        record({
          v: 1,
          t: 'msg',
          mid: 'm2',
          m: { role: 'tool', name: 'edit_file', content: '已改', arguments: { path: 'src/a.ts' }, ts: 1_790_000_001_000 },
        }) +
        record({
          v: 1,
          t: 'msg',
          mid: 'm3',
          m: { role: 'tool', name: 'read_file', content: '内容', arguments: { path: 'src/b.ts' }, ts: 1_790_000_002_000 },
        }) +
        record({
          v: 1,
          t: 'msg',
          mid: 'm4',
          m: { role: 'tool', name: 'ask_user', content: '问', arguments: {}, ts: 1_790_000_003_000 },
        }),
      'utf8',
    );
    clearDatalensCache();
    const result = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });
    assert.deepEqual(result.events.map((e) => e.kind), ['cmd', 'mod', 'read']);
    assert.equal(result.events[0]?.target, 'node');
    assert.equal(result.events[1]?.target, 'src/a.ts');
  });

  test('追加内容只解析新增部分，seq 延续', async () => {
    const file = join(dir, 'append.jsonl');
    writeFileSync(file, record({ v: 1, t: 'msg', mid: 'm1', m: { role: 'user', content: '第一条', ts: 1_790_000_000_000 } }), 'utf8');
    clearDatalensCache();
    await parseDatalensSession(sessionFor(file), { agent: 'datalens' });

    appendFileSync(file, record({ v: 1, t: 'msg', mid: 'm2', m: { role: 'assistant', content: '第二条', ts: 1_790_000_001_000 } }), 'utf8');
    const next = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });

    assert.equal(next.events.length, 2);
    assert.deepEqual(next.events.map((e) => e.seq), [1, 2]);
    assert.ok(next.parsedBytes > 0);
  });

  test('末尾半行不消费', async () => {
    const file = join(dir, 'partial.jsonl');
    const line = record({ v: 1, t: 'msg', mid: 'm1', m: { role: 'user', content: '半行', ts: 1_790_000_000_000 } });
    writeFileSync(file, line.slice(0, Math.floor(line.length / 2)), 'utf8');
    clearDatalensCache();

    const first = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });
    assert.equal(first.events.length, 0);

    appendFileSync(file, line.slice(Math.floor(line.length / 2)), 'utf8');
    const second = await parseDatalensSession(sessionFor(file), { agent: 'datalens' });
    assert.equal(second.events.length, 1);
  });
});

describe('DataLens 会话定位', () => {
  const appData = join(dir, 'appdata');
  const workspace = 'C:/proj';

  test('按 ws.json 的工作区匹配，取最新会话', () => {
    process.env.APPDATA = appData;
    const bucket = join(appData, 'CandySweet', 'CaDt-DataLens', 'ai-sessions', 'abcd1234');
    const older = join(bucket, 'session-old');
    const newer = join(bucket, 'session-new');
    mkdirSync(older, { recursive: true });
    mkdirSync(newer, { recursive: true });
    writeFileSync(join(bucket, 'ws.json'), JSON.stringify({ workspace }), 'utf8');
    writeFileSync(join(older, 'session.v1.jsonl'), record({ v: 1, t: 'header' }), 'utf8');
    writeFileSync(join(newer, 'session.v1.jsonl'), record({ v: 1, t: 'header' }), 'utf8');
    writeFileSync(join(newer, 'meta.json'), JSON.stringify({ title: '最新会话' }), 'utf8');

    assert.equal(sessionsRoot(), join(appData, 'CandySweet', 'CaDt-DataLens', 'ai-sessions'));
    const found = findLatestSession(workspace);
    assert.equal(found?.sessionId, 'session-new');
    assert.equal(found?.title, '最新会话');
    assert.equal(listWorkspaces()[0]?.workspace, workspace);
  });

  test('工作区不匹配时返回 null（不串项目）', () => {
    process.env.APPDATA = appData;
    assert.equal(findLatestSession('C:/another'), null);
  });
});
