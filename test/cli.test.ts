import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const CLI = join(HERE, '..', '..', 'bin', 'baton.mjs');

interface CliResult {
  readonly status: number | null;
  readonly stdout: string;
  readonly stderr: string;
}

function runCli(args: readonly string[], cwd: string): CliResult {
  const result = spawnSync(process.execPath, [CLI, ...args], {
    cwd,
    encoding: 'utf8',
  });
  return {
    status: result.status,
    stdout: result.stdout ?? '',
    stderr: result.stderr ?? '',
  };
}

/** 从 add 输出里取出 ULID */
function extractId(stdout: string): string {
  const match = /([0-9A-HJKMNP-TV-Z]{26})/.exec(stdout);
  if (match === null || match[1] === undefined) {
    throw new Error(`无法从输出中提取 id：${stdout}`);
  }
  return match[1];
}

let projectDir = '';
let emptyDir = '';

before(() => {
  projectDir = mkdtempSync(join(tmpdir(), 'baton-cli-'));
  emptyDir = mkdtempSync(join(tmpdir(), 'baton-empty-'));
  const init = runCli(['init'], projectDir);
  assert.equal(init.status, 0, `init 失败：${init.stderr}`);
});

after(() => {
  rmSync(projectDir, { recursive: true, force: true });
  rmSync(emptyDir, { recursive: true, force: true });
});

describe('帮助与分发', () => {
  test('无参数打印用法并成功退出', () => {
    const r = runCli([], emptyDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /baton — 跨 CLI 工具/);
  });

  test('--help 等价于无参数', () => {
    const r = runCli(['--help'], emptyDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /baton init/);
  });

  test('未知命令返回退出码 2', () => {
    const r = runCli(['frobnicate'], emptyDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /未知命令/);
  });
});

describe('init', () => {
  test('创建 .baton/board.db', () => {
    assert.equal(existsSync(join(projectDir, '.baton', 'board.db')), true);
  });

  test('重复执行幂等', () => {
    const r = runCli(['init'], projectDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /项目已存在/);
  });

  test('init 不修改 .gitignore', () => {
    assert.equal(existsSync(join(projectDir, '.gitignore')), false);
  });
});

describe('未初始化目录', () => {
  test('list 返回退出码 1 并提示先 init', () => {
    const r = runCli(['list'], emptyDir);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /BATON_E_NOT_INITIALIZED/);
    assert.match(r.stderr, /baton init/);
  });

  test('add 同样被拒绝', () => {
    const r = runCli(['add', '一条约束'], emptyDir);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /BATON_E_NOT_INITIALIZED/);
  });
});

describe('add', () => {
  test('添加事实并回显 id', () => {
    const r = runCli(['add', '测试文件与源码同目录'], projectDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /已添加/);
    assert.equal(extractId(r.stdout).length, 26);
  });

  test('缺内容时返回退出码 2', () => {
    const r = runCli(['add'], projectDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /BATON_E_USAGE/);
  });

  test('file 作用域缺 --ref 返回退出码 2', () => {
    const r = runCli(['add', '某接口', '--scope', 'file'], projectDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /BATON_E_SCOPE_INVALID/);
  });

  test('非法 kind 返回退出码 2', () => {
    const r = runCli(['add', '某事实', '--kind', '随便'], projectDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /--kind/);
  });

  test('重复 key 返回退出码 1 并带 existingId', () => {
    const first = runCli(['add', '第一条内容', '--key', 'dup:one'], projectDir);
    assert.equal(first.status, 0);
    const second = runCli(['add', '第二条内容', '--key', 'dup:one'], projectDir);
    assert.equal(second.status, 1);
    assert.match(second.stderr, /BATON_E_CONFLICT_EXISTS/);
    assert.match(second.stderr, /existingId/);
  });
});

describe('list', () => {
  test('默认列出全部事实', () => {
    const r = runCli(['list'], projectDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /测试文件与源码同目录/);
    assert.match(r.stdout, /显示 \d+ 条/);
  });

  test('--json 输出可解析且结构完整', () => {
    const r = runCli(['list', '--json'], projectDir);
    assert.equal(r.status, 0);
    const payload = JSON.parse(r.stdout) as {
      items: { id: string; kind: string; status: string }[];
      total: number;
    };
    assert.equal(Array.isArray(payload.items), true);
    assert.equal(payload.items.length > 0, true);
    assert.equal(typeof payload.total, 'number');
    assert.equal(payload.items[0]?.kind, '约束');
  });

  test('--kind 过滤只返回该类型', () => {
    const r = runCli(['list', '--kind', '决策', '--json'], projectDir);
    assert.equal(r.status, 0);
    const payload = JSON.parse(r.stdout) as { items: { kind: string }[] };
    assert.equal(payload.items.every((f) => f.kind === '决策'), true);
  });

  test('非法 --status 返回退出码 2', () => {
    const r = runCli(['list', '--status', '瞎写'], projectDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /--status/);
  });

  test('--limit 非数字返回退出码 2', () => {
    const r = runCli(['list', '--limit', 'abc'], projectDir);
    assert.equal(r.status, 2);
    assert.match(r.stderr, /--limit/);
  });
});

describe('confirm 与 retract', () => {
  test('confirm 已生效事实时幂等成功', () => {
    const added = runCli(['add', '幂等确认用例', '--key', 'demo:confirm'], projectDir);
    const id = extractId(added.stdout);
    const r = runCli(['confirm', id], projectDir);
    assert.equal(r.status, 0);
    assert.match(r.stdout, /已确认/);
  });

  test('confirm 不存在的 id 返回退出码 1', () => {
    const r = runCli(['confirm', '不存在'], projectDir);
    assert.equal(r.status, 1);
    assert.match(r.stderr, /BATON_E_FACT_NOT_FOUND/);
  });

  test('retract 后状态变为已撤销且不可确认', () => {
    const added = runCli(['add', '待撤销的事实', '--key', 'demo:retract'], projectDir);
    const id = extractId(added.stdout);

    const retracted = runCli(['retract', id, '--reason', '已过时'], projectDir);
    assert.equal(retracted.status, 0);
    assert.match(retracted.stdout, /已撤销/);

    const listed = runCli(['list', '--status', '已撤销', '--json'], projectDir);
    const payload = JSON.parse(listed.stdout) as { items: { id: string }[] };
    assert.equal(payload.items.some((f) => f.id === id), true);

    const confirmAgain = runCli(['confirm', id], projectDir);
    assert.equal(confirmAgain.status, 1);
    assert.match(confirmAgain.stderr, /BATON_E_STATE_INVALID/);
  });
});
