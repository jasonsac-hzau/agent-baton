import { existsSync, readdirSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';

/**
 * 工具目录的项目名编码：去盘符冒号、分隔符转连字符、空格转 ~0020。
 * C:\sac\agent-baton → C-sac-agent-baton
 */
export function encodeProjectPath(rootPath: string): string {
  const posix = rootPath.replace(/\\/g, '/');
  return posix
    .replace(/^([A-Za-z]):/, '$1')
    .replace(/\//g, '-')
    .replace(/ /g, '~0020');
}

export function workbuddyProjectsDir(): string {
  return join(homedir(), '.workbuddy', 'projects');
}

export interface SessionFile {
  readonly path: string;
  readonly sessionId: string;
  readonly mtimeMs: number;
  readonly sizeBytes: number;
}

function sessionIdFromFile(fileName: string): string {
  return fileName.endsWith('.jsonl') ? fileName.slice(0, -'.jsonl'.length) : fileName;
}

/** 列出某项目的全部会话文件，按修改时间降序 */
export function listSessions(rootPath: string): SessionFile[] {
  const dir = join(workbuddyProjectsDir(), encodeProjectPath(rootPath));
  if (!existsSync(dir)) return [];

  const files: SessionFile[] = [];
  for (const entry of readdirSync(dir)) {
    if (!entry.endsWith('.jsonl')) continue;
    const full = join(dir, entry);
    const info = statSync(full);
    if (!info.isFile()) continue;
    files.push({
      path: full,
      sessionId: sessionIdFromFile(entry),
      mtimeMs: info.mtimeMs,
      sizeBytes: info.size,
    });
  }

  return files.sort((a, b) => b.mtimeMs - a.mtimeMs);
}

/** 取最近写入的会话，信息流默认跟随它 */
export function findLatestSession(rootPath: string): SessionFile | null {
  const sessions = listSessions(rootPath);
  return sessions[0] ?? null;
}
