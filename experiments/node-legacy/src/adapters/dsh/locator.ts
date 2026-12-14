import { existsSync, readdirSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
import { fail, ok, type Result } from '../../domain/result.js';
import { ERROR_CODES } from '../../shared/codes.js';

export const DSH_DIR_NAME = 'sessions';
export const SESSION_FILE_NAME = 'session.v4.jsonl.zstd';

/**
 * dsh 的项目目录编码：盘符与分隔符压平，空格转 `~0020`，两侧加 `--`。
 * `C:\sac\sac-sheep` → `--C-sac-sac-sheep--`；`C:\sac\dsh bot` → `--C-sac-dsh~0020bot--`
 */
export function encodeProjectPath(rootPath: string): string {
  const normalized = resolve(rootPath).replace(/\\/gu, '/');
  const flattened = normalized
    .replace(/^([A-Za-z]):/u, '$1')
    .replace(/[/:]/gu, '-')
    .replace(/ /gu, '~0020');
  return `--${flattened}--`;
}

export function sessionsRoot(): string {
  return join(homedir(), '.dsh', DSH_DIR_NAME);
}

export interface DshSession {
  readonly path: string;
  readonly sessionId: string;
  readonly size: number;
  readonly mtimeMs: number;
}

/** 取该项目下最新的会话文件；dsh 每个会话一个子目录 */
export function findLatestSession(rootPath: string): DshSession | null {
  const dir = join(sessionsRoot(), encodeProjectPath(rootPath));
  if (!existsSync(dir)) return null;

  let latest: DshSession | null = null;
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const file = join(dir, entry.name, SESSION_FILE_NAME);
    if (!existsSync(file)) continue;
    const stat = statSync(file);
    if (latest === null || stat.mtimeMs > latest.mtimeMs) {
      latest = { path: file, sessionId: entry.name, size: stat.size, mtimeMs: stat.mtimeMs };
    }
  }
  return latest;
}

export function listSessions(rootPath: string): readonly DshSession[] {
  const dir = join(sessionsRoot(), encodeProjectPath(rootPath));
  if (!existsSync(dir)) return [];
  const out: DshSession[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (!entry.isDirectory()) continue;
    const file = join(dir, entry.name, SESSION_FILE_NAME);
    if (!existsSync(file)) continue;
    const stat = statSync(file);
    out.push({ path: file, sessionId: entry.name, size: stat.size, mtimeMs: stat.mtimeMs });
  }
  return out.sort((a, b) => b.mtimeMs - a.mtimeMs);
}

/** 会话目录不存在时给出可操作的错误 */
export function requireSession(rootPath: string): Result<DshSession> {
  const latest = findLatestSession(rootPath);
  if (latest === null) {
    return fail(ERROR_CODES.STREAM_UNREADABLE, '未找到该项目在 dsh 下的会话', {
      expected: join(sessionsRoot(), encodeProjectPath(rootPath)),
    });
  }
  return ok(latest);
}
