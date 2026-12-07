import { strict as assert } from 'node:assert';
import { describe, test } from 'node:test';
import { buildCleanEnv, parseCliOutput } from '../src/adapters/codebuddy-cli/runner.js';
import { sessionIdFor, status } from '../src/adapters/codebuddy-cli/index.js';
import type { CliLocation } from '../src/adapters/codebuddy-cli/locator.js';

const LOCATION: CliLocation = {
  kind: 'bundled',
  nodePath: 'C:/node.exe',
  scriptPath: 'C:/cli/bin/codebuddy',
  env: { CODEBUDDY_FORCE_LITE_WB_BUNDLE: '1' },
};

describe('CLI 输出解析', () => {
  test('取最后一条带 result 的记录', () => {
    const stdout = JSON.stringify([
      { type: 'message', role: 'user', content: [] },
      { result: '收到', session_id: 'baton-1', usage: { input_tokens: 6113, output_tokens: 33 } },
    ]);
    const parsed = parseCliOutput(stdout);
    assert.equal(parsed?.reply, '收到');
    assert.equal(parsed?.sessionId, 'baton-1');
    assert.equal(parsed?.usage.input, 6113);
  });

  test('容忍非数组的单个对象', () => {
    const parsed = parseCliOutput(JSON.stringify({ result: 'ok', session_id: 's' }));
    assert.equal(parsed?.reply, 'ok');
  });

  test('空输出与非 JSON 返回 null', () => {
    assert.equal(parseCliOutput('   '), null);
    assert.equal(parseCliOutput('Authentication required'), null);
  });

  test('缺少 usage 时归零而不是 NaN', () => {
    const parsed = parseCliOutput(JSON.stringify([{ result: 'x', session_id: 's' }]));
    assert.deepEqual(parsed?.usage, { input: 0, output: 0 });
  });
});

describe('子进程环境构造', () => {
  test('剔除宿主注入的 CODEBUDDY_ / WORKBUDDY_ 变量', () => {
    const previous = { ...process.env };
    process.env.CODEBUDDY_DISABLE_USER_STATE = '1';
    process.env.WORKBUDDY_APP_VERSION = '5.12.3';
    process.env.PATH = previous.PATH;

    const env = buildCleanEnv(LOCATION);

    assert.equal(env.CODEBUDDY_DISABLE_USER_STATE, undefined, '必须剔除，否则鉴权失败');
    assert.equal(env.WORKBUDDY_APP_VERSION, undefined);
    assert.equal(env.PATH, previous.PATH, '必须保留 PATH');

    process.env = previous;
  });

  test('注入定位器要求的变量', () => {
    const env = buildCleanEnv(LOCATION);
    assert.equal(env.CODEBUDDY_FORCE_LITE_WB_BUNDLE, '1');
  });
});

describe('会话 id 派生', () => {
  test('同一任务 id 稳定命中同一会话', () => {
    assert.equal(sessionIdFor('task-1'), sessionIdFor('task-1'));
  });

  test('不同任务互不相同', () => {
    assert.notEqual(sessionIdFor('task-1'), sessionIdFor('task-2'));
  });

  test('清理非法字符并限长', () => {
    const id = sessionIdFor('a/b c:d'.repeat(20));
    assert.ok(id.startsWith('baton-'));
    assert.ok(id.length <= 54, `长度 ${id.length} 超限`);
    assert.ok(/^[a-zA-Z0-9_-]+$/u.test(id.slice('baton-'.length)));
  });
});

describe('适配器状态', () => {
  test('本机应能定位到 CLI（npm 版或桌面端自带）', () => {
    const current = status();
    assert.equal(current.available, true, `未找到 CLI：${current.reason ?? ''}`);
    assert.ok(current.kind === 'npm' || current.kind === 'bundled');
    assert.ok((current.scriptPath ?? '').length > 0);
  });
});
