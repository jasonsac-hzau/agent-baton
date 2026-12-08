import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';

/**
 * CaDt-DataLens 的会话布局（源码 `internal/sessionstore` + `internal/appdata`）：
 *
 *   %APPDATA%\CandySweet\CaDt-DataLens\ai-sessions\
 *     ├─ <ws8>\            # 工作区分桶，桶内 ws.json 记录 {"workspace":"C:/..."}
 *     │   └─ session-xxxx\ # 每个会话一个目录
 *     │       ├─ meta.json
 *     │       └─ session.v1.jsonl
 *     └─ _unbound\          # 未绑定工作区的会话
 */
const VENDOR = 'CandySweet';
const APP = 'CaDt-DataLens';
const SESSIONS_DIR = 'ai-sessions';
const LOG_NAME = 'session.v1.jsonl';
const META_NAME = 'meta.json';
const WS_NAME = 'ws.json';

export interface DatalensSession {
  readonly logPath: string;
  readonly metaPath: string;
  readonly sessionId: string;
  readonly workspace: string;
  readonly title: string;
  readonly size: number;
  readonly mtimeMs: number;
}

function appDataRoot(): string {
  const appData = process.env.APPDATA;
  return appData !== undefined && appData.length > 0
    ? join(appData, VENDOR, APP)
    : join(homedir(), 'AppData', 'Roaming', VENDOR, APP);
}

export function sessionsRoot(): string {
  return join(appDataRoot(), SESSIONS_DIR);
}

/** 统一成小写正斜杠，用于比较工作区路径 */
function normalizePath(value: string): string {
  return resolve(value).replace(/\\/gu, '/').toLowerCase();
}

function readJson(filePath: string): Record<string, unknown> | null {
  try {
    const parsed: unknown = JSON.parse(readFileSync(filePath, 'utf8'));
    return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}

interface Bucket {
  readonly dir: string;
  readonly workspace: string | null;
}

function listBuckets(root: string): Bucket[] {
  if (!existsSync(root)) return [];
  const buckets: Bucket[] = [];
  for (const entry of readdirSync(root, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const dir = join(root, entry.name);
    const ws = readJson(join(dir, WS_NAME));
    const workspace = typeof ws?.workspace === 'string' ? ws.workspace : null;
    buckets.push({ dir, workspace });
  }
  return buckets;
}

function sessionsInBucket(bucket: Bucket, workspace: string): DatalensSession[] {
  const out: DatalensSession[] = [];
  for (const entry of readdirSync(bucket.dir, { withFileTypes: true })) {
    if (!entry.isDirectory() || !entry.name.startsWith('session-')) continue;
    const dir = join(bucket.dir, entry.name);
    const logPath = join(dir, LOG_NAME);
    if (!existsSync(logPath)) continue;
    const metaPath = join(dir, META_NAME);
    const meta = readJson(metaPath);
    const stat = statSync(logPath);
    out.push({
      logPath,
      metaPath,
      sessionId: entry.name,
      workspace,
      title: typeof meta?.title === 'string' ? meta.title : entry.name,
      size: stat.size,
      mtimeMs: stat.mtimeMs,
    });
  }
  return out;
}

export interface LocateOptions {
  /** 允许在找不到精确匹配时退到最近会话（面板只看最近活动，不要求强绑定） */
  readonly fallbackToAny?: boolean | undefined;
}

export function findLatestSession(projectRoot: string, options: LocateOptions = {}): DatalensSession | null {
  const root = sessionsRoot();
  if (!existsSync(root)) return null;

  const target = normalizePath(projectRoot);
  const buckets = listBuckets(root);
  const matched = buckets.filter(
    (bucket) => bucket.workspace !== null && normalizePath(bucket.workspace) === target,
  );
  const pools = matched.length > 0 ? matched : options.fallbackToAny === true ? buckets : [];

  const all = pools.flatMap((bucket) => sessionsInBucket(bucket, bucket.workspace ?? ''));
  if (all.length === 0) return null;
  return all.sort((a, b) => b.mtimeMs - a.mtimeMs)[0] ?? null;
}

/** 供诊断与工作区发现：列出所有带工作区的桶，含会话数与最后活动时间 */
export function listWorkspaces(): Array<{ workspace: string; sessions: number; lastActiveMs: number }> {
  return listBuckets(sessionsRoot())
    .filter((bucket) => bucket.workspace !== null)
    .map((bucket) => {
      const sessions = sessionsInBucket(bucket, bucket.workspace as string);
      return {
        workspace: bucket.workspace as string,
        sessions: sessions.length,
        lastActiveMs: sessions.reduce((max, item) => Math.max(max, item.mtimeMs), 0),
      };
    });
}
