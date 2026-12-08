import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { zstdCompressSync } from 'node:zlib';
import { describe, test } from 'node:test';
import { scanMarkers } from '../src/workspace/markers.js';
import { normalizeWorkspacePath, workspaceKey, workspaceName } from '../src/workspace/paths.js';
import { probeDshCwd, probeWorkbuddyCwd } from '../src/workspace/probe.js';
import {
  addWorkspace,
  findRecord,
  removeWorkspace,
  setActive,
  type Registry,
} from '../src/workspace/registry.js';

const dir = mkdtempSync(join(tmpdir(), 'baton-ws-'));
const EMPTY: Registry = { version: 1, activePath: null, items: [] };

describe('路径归一化', () => {
  test('正反斜杠与尾斜杠统一', () => {
    assert.equal(normalizeWorkspacePath('C:\\a\\b\\'), 'C:/a/b');
  });

  test('相对路径转绝对', () => {
    assert.ok(normalizeWorkspacePath('.').includes('/'));
  });

  test('比较键忽略大小写', () => {
    assert.equal(workspaceKey('C:/A/B'), workspaceKey('c:/a/b'));
  });

  test('展示名取末级目录', () => {
    assert.equal(workspaceName('C:/a/b'), 'b');
  });
});

describe('标记扫描', () => {
  test('识别工具目录与约定文件', () => {
    const root = join(dir, 'marked');
    mkdirSync(join(root, '.workbuddy'), { recursive: true });
    mkdirSync(join(root, '.baton'), { recursive: true });
    writeFileSync(join(root, 'AGENTS.md'), '# x');
    const markers = scanMarkers(root);
    assert.equal(markers.managed, true);
    assert.deepEqual([...markers.tools].sort(), ['baton', 'workbuddy']);
    assert.deepEqual([...markers.conventions], ['AGENTS.md']);
    assert.equal(markers.isGitRepo, false);
  });

  test('空目录返回空痕迹', () => {
    const root = join(dir, 'empty');
    mkdirSync(root, { recursive: true });
    const markers = scanMarkers(root);
    assert.deepEqual([...markers.tools], []);
    assert.equal(markers.managed, false);
  });
});

describe('注册表', () => {
  const a = join(dir, 'ws-a');
  const b = join(dir, 'ws-b');
  mkdirSync(a, { recursive: true });
  mkdirSync(b, { recursive: true });

  test('添加后自动成为当前', () => {
    const next = addWorkspace(EMPTY, a, '项目甲');
    assert.equal(next.activePath, normalizeWorkspacePath(a));
    assert.equal(next.items[0]?.alias, '项目甲');
  });

  test('重复添加不产生第二条，只刷新时间', () => {
    const once = addWorkspace(EMPTY, a);
    const twice = addWorkspace(once, a.toUpperCase().replace(/\\/gu, '/'));
    assert.equal(twice.items.length, 1);
  });

  test('切换当前只影响 active', () => {
    const two = addWorkspace(addWorkspace(EMPTY, a), b);
    const switched = setActive(two, a);
    assert.equal(switched.activePath, normalizeWorkspacePath(a));
    assert.equal(switched.items.length, 2);
  });

  test('移除当前工作区后回退到第一个', () => {
    const two = addWorkspace(addWorkspace(EMPTY, a), b);
    const removed = removeWorkspace(two, b);
    assert.equal(removed.items.length, 1);
    assert.equal(removed.activePath, normalizeWorkspacePath(a));
  });

  test('未纳管的路径查不到', () => {
    assert.equal(findRecord(addWorkspace(EMPTY, a), b), null);
  });
});

describe('会话内 cwd 反查', () => {
  test('WorkBuddy：从文件头取 cwd 并反转义', () => {
    const file = join(dir, 'wb.jsonl');
    const line = JSON.stringify({ type: 'function_call', cwd: 'C:\\proj\\x' });
    writeFileSync(file, `${line}\n${line}\n`);
    assert.equal(probeWorkbuddyCwd(file), 'C:\\proj\\x');
  });

  test('WorkBuddy：没有 cwd 时返回 null', () => {
    const file = join(dir, 'wb-empty.jsonl');
    writeFileSync(file, '{"type":"message"}\n');
    assert.equal(probeWorkbuddyCwd(file), null);
  });

  test('dsh：多帧 zstd 只解首帧也能命中', () => {
    const file = join(dir, 'dsh.zstd');
    const frame = (cwd: string) => zstdCompressSync(Buffer.from(`${JSON.stringify({ cwd })}\n`));
    writeFileSync(file, Buffer.concat([frame('C:\\a'), frame('C:\\b')]));
    assert.equal(probeDshCwd(file), 'C:\\a');
  });

  test('dsh：文件截断或非 zstd 时返回 null', () => {
    const file = join(dir, 'broken.zstd');
    writeFileSync(file, Buffer.from('not-zstd'));
    assert.equal(probeDshCwd(file), null);
  });
});

test.after(() => {
  rmSync(dir, { recursive: true, force: true });
});
