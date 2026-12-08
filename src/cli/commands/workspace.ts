import { existsSync, statSync } from 'node:fs';
import { resolve } from 'node:path';
import { discoverWorkspaces } from '../../workspace/discover.js';
import { normalizeWorkspacePath, workspaceKey } from '../../workspace/paths.js';
import {
  addWorkspace,
  findRecord,
  loadRegistry,
  saveRegistry,
  setActive,
} from '../../workspace/registry.js';
import { asBoolean, parseCommandArgs } from '../args.js';
import { reportFailure, usageFailure } from '../errors.js';
import { pad, printLine } from '../output.js';

const USAGE = `用法：
  baton workspace                         列出已纳管工作区与候选
  baton workspace add <路径> [--alias <名>]  纳管一个目录并设为当前
  baton workspace use <路径>               切换当前工作区
  baton workspace scan [--json]           扫描三个工具，列出有痕迹的目录`;

function describe(count: number, ms: number): string {
  if (count === 0) return '无会话';
  const when = ms > 0 ? new Date(ms).toISOString().slice(0, 16).replace('T', ' ') : '—';
  return `${count} 会话 · ${when}`;
}

function runList(json: boolean): number {
  const registry = loadRegistry();
  const discovered = discoverWorkspaces(true);
  const registeredKeys = new Set(registry.items.map((item) => workspaceKey(item.path)));
  const traces = new Map(discovered.map((item) => [workspaceKey(item.path), item]));

  if (json) {
    printLine(
      JSON.stringify(
        {
          active: registry.activePath,
          items: registry.items.map((item) => {
            const trace = traces.get(workspaceKey(item.path));
            return { ...item, traces: trace?.traces ?? [], sessions: trace?.sessions ?? 0 };
          }),
        },
        null,
        2,
      ),
    );
    return 0;
  }

  if (registry.items.length === 0) {
    printLine('还没有纳管任何工作区。用 baton workspace add <路径> 添加。');
  } else {
    printLine('已纳管：');
    for (const item of registry.items) {
      const trace = traces.get(workspaceKey(item.path));
      const mark = registry.activePath === item.path ? '*' : ' ';
      const tags = (trace?.traces ?? []).map((t) => `${t.tool}×${t.sessions}`).join(' ');
      printLine(`${mark} ${pad(item.alias, 22)} ${item.path}`);
      printLine(`  ${describe(trace?.sessions ?? 0, trace?.lastActiveMs ?? 0)}  ${tags}`);
    }
  }

  const extra = discovered.filter((item) => !registeredKeys.has(workspaceKey(item.path))).slice(0, 10);
  if (extra.length > 0) {
    printLine('');
    printLine(`发现但未纳管（${extra.length}）：`);
    for (const item of extra) {
      const tags = item.traces.map((t) => `${t.tool}×${t.sessions}`).join(' ');
      printLine(`  ${pad(item.name, 22)} ${item.path}`);
      printLine(`  ${describe(item.sessions, item.lastActiveMs)}  ${tags}`);
    }
    printLine('  用 baton workspace add <路径> 纳管');
  }
  return 0;
}

function runScan(json: boolean): number {
  const discovered = discoverWorkspaces(true);
  if (json) {
    printLine(JSON.stringify(discovered, null, 2));
    return 0;
  }
  printLine(`共发现 ${discovered.length} 个有痕迹的目录：`);
  for (const item of discovered) {
    const tags = item.traces.map((t) => `${t.tool}×${t.sessions}`).join(' ');
    printLine(`  ${pad(item.name, 20)} ${describe(item.sessions, item.lastActiveMs)}  ${tags}`);
    printLine(`    ${item.path}`);
  }
  return 0;
}

export function runWorkspace(args: readonly string[], cwd: string): number {
  const parsed = parseCommandArgs(args, { json: { type: 'boolean', default: false }, alias: { type: 'string' } }, true);
  if (parsed === null) return reportFailure(usageFailure(USAGE), false);

  const json = asBoolean(parsed.values.json);
  const [sub, target] = parsed.positionals;
  const alias = typeof parsed.values.alias === 'string' ? parsed.values.alias : undefined;

  if (sub === undefined) return runList(json);
  if (sub === 'scan') return runScan(json);

  if (sub === 'add' || sub === 'use') {
    if (target === undefined) return reportFailure(usageFailure(`${sub} 需要目录路径`), json);
    const path = normalizeWorkspacePath(resolve(cwd, target));
    if (!existsSync(path) || !statSync(path).isDirectory()) {
      return reportFailure(
        { code: 'BATON_E_USAGE', message: `目录不存在：${path}` },
        json,
      );
    }

    const registry = loadRegistry();
    if (sub === 'add') {
      const next = addWorkspace(registry, path, alias);
      saveRegistry(next);
      if (json) printLine(JSON.stringify({ ok: true, active: next.activePath }, null, 2));
      else printLine(`已纳管并设为当前：${path}`);
      return 0;
    }

    if (findRecord(registry, path) === null) {
      return reportFailure(
        { code: 'BATON_E_USAGE', message: '该工作区未纳管，先用 add' },
        json,
      );
    }
    const next = setActive(registry, path);
    saveRegistry(next);
    if (json) printLine(JSON.stringify({ ok: true, active: next.activePath }, null, 2));
    else printLine(`当前工作区：${path}`);
    return 0;
  }

  return reportFailure(usageFailure(USAGE), json);
}
