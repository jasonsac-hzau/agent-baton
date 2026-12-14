import { existsSync, readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { sessionsRoot as dshSessionsRoot, SESSION_FILE_NAME } from '../adapters/dsh/locator.js';
import { listWorkspaces as listDatalensWorkspaces } from '../adapters/datalens/locator.js';
import { workbuddyProjectsDir } from '../adapters/workbuddy/locator.js';
import { scanMarkers, type WorkspaceMarkers } from './markers.js';
import { normalizeWorkspacePath, workspaceKey, workspaceName } from './paths.js';
import { probeDshCwd, probeWorkbuddyCwd } from './probe.js';

/**
 * 工作区发现：把三个工具的数据源扫成一张「目录 → 痕迹」表。
 *
 * 只用文件头（32–160KB）+ 首帧解压，不解析全量会话；实测 23 个目录在 1 秒内完成。
 * 结果缓存 60 秒，避免每次点开选择器都重扫。
 */

const CACHE_TTL_MS = 60_000;
const MAX_WORKSPACES = 200;

export interface ToolTrace {
  readonly tool: string;
  readonly sessions: number;
  readonly lastActiveMs: number;
}

export interface DiscoveredWorkspace {
  readonly path: string;
  readonly name: string;
  readonly markers: WorkspaceMarkers;
  readonly traces: readonly ToolTrace[];
  readonly sessions: number;
  readonly lastActiveMs: number;
}

interface Cache {
  at: number;
  data: readonly DiscoveredWorkspace[];
}

let cache: Cache | null = null;

export function invalidateDiscovery(): void {
  cache = null;
}

function safeReaddir(dir: string): readonly string[] {
  try {
    return readdirSync(dir);
  } catch {
    return [];
  }
}

function mtimeOf(file: string): number {
  try {
    return statSync(file).mtimeMs;
  } catch {
    return 0;
  }
}

interface Hit {
  readonly path: string;
  readonly tool: string;
  readonly lastActiveMs: number;
}

function workbuddyHits(): Hit[] {
  const root = workbuddyProjectsDir();
  if (!existsSync(root)) return [];

  const hits: Hit[] = [];
  for (const bucket of safeReaddir(root)) {
    const bucketDir = join(root, bucket);
    for (const file of safeReaddir(bucketDir)) {
      if (!file.endsWith('.jsonl')) continue;
      const full = join(bucketDir, file);
      const cwd = probeWorkbuddyCwd(full);
      if (cwd === null) continue;
      hits.push({ path: cwd, tool: 'workbuddy', lastActiveMs: mtimeOf(full) });
    }
  }
  return hits;
}

function dshHits(): Hit[] {
  const root = dshSessionsRoot();
  if (!existsSync(root)) return [];

  const hits: Hit[] = [];
  for (const bucket of safeReaddir(root)) {
    const bucketDir = join(root, bucket);
    for (const session of safeReaddir(bucketDir)) {
      const file = join(bucketDir, session, SESSION_FILE_NAME);
      if (!existsSync(file)) continue;
      const cwd = probeDshCwd(file);
      if (cwd === null) continue;
      hits.push({ path: cwd, tool: 'dsh', lastActiveMs: mtimeOf(file) });
    }
  }
  return hits;
}

function datalensHits(): Hit[] {
  return listDatalensWorkspaces().map((item) => ({
    path: item.workspace,
    tool: 'datalens',
    lastActiveMs: item.lastActiveMs,
  }));
}

function groupHits(hits: readonly Hit[]): DiscoveredWorkspace[] {
  const groups = new Map<string, { path: string; traces: Map<string, ToolTrace> }>();

  for (const hit of hits) {
    const key = workspaceKey(hit.path);
    const existing = groups.get(key);
    if (existing === undefined) {
      groups.set(key, {
        path: normalizeWorkspacePath(hit.path),
        traces: new Map([[hit.tool, { tool: hit.tool, sessions: 1, lastActiveMs: hit.lastActiveMs }]]),
      });
      continue;
    }
    const trace = existing.traces.get(hit.tool);
    existing.traces.set(hit.tool, {
      tool: hit.tool,
      sessions: (trace?.sessions ?? 0) + 1,
      lastActiveMs: Math.max(trace?.lastActiveMs ?? 0, hit.lastActiveMs),
    });
  }

  const out: DiscoveredWorkspace[] = [];
  for (const group of groups.values()) {
    const traces = [...group.traces.values()].sort((a, b) => b.lastActiveMs - a.lastActiveMs);
    out.push({
      path: group.path,
      name: workspaceName(group.path),
      markers: scanMarkers(group.path),
      traces,
      sessions: traces.reduce((sum, item) => sum + item.sessions, 0),
      lastActiveMs: traces.reduce((max, item) => Math.max(max, item.lastActiveMs), 0),
    });
  }

  return out.sort((a, b) => b.lastActiveMs - a.lastActiveMs).slice(0, MAX_WORKSPACES);
}

export function discoverWorkspaces(force = false): readonly DiscoveredWorkspace[] {
  if (!force && cache !== null && Date.now() - cache.at < CACHE_TTL_MS) return cache.data;
  const data = groupHits([...workbuddyHits(), ...dshHits(), ...datalensHits()]);
  cache = { at: Date.now(), data };
  return data;
}
