import { randomUUID } from 'node:crypto';
import { ok, type Result } from '../../domain/result.js';
import { dispatch, type DispatchOptions, type DispatchResult } from './runner.js';
import { locateCli, type CliLocation } from './locator.js';

export type { DispatchResult } from './runner.js';

export interface CliAdapterStatus {
  readonly available: boolean;
  readonly kind?: 'npm' | 'bundled';
  readonly scriptPath?: string;
  readonly reason?: string;
}

let cached: CliLocation | null = null;
let cachedAt = 0;
const CACHE_TTL_MS = 30_000;

/** 定位结果缓存 30 秒：CLI 可能被卸载或升级，不宜进程内永久记忆 */
function resolveLocation(): Result<CliLocation> {
  const now = Date.now();
  if (cached !== null && now - cachedAt < CACHE_TTL_MS) return ok(cached);
  const located = locateCli();
  if (!located.ok) {
    cached = null;
    return located;
  }
  cached = located.data;
  cachedAt = now;
  return located;
}

export function status(): CliAdapterStatus {
  const located = resolveLocation();
  if (!located.ok) return { available: false, reason: located.error.message };
  return {
    available: true,
    kind: located.data.kind,
    scriptPath: located.data.scriptPath,
  };
}

/** 由任务 id 派生稳定的会话 id：同一任务追问命中同一上下文，不同任务互不干扰 */
export function sessionIdFor(taskId: string): string {
  const safe = taskId.replace(/[^a-zA-Z0-9_-]/gu, '-').slice(0, 48);
  return `baton-${safe.length > 0 ? safe : randomUUID()}`;
}

export async function runTask(
  options: Omit<DispatchOptions, 'sessionId'> & { readonly taskId?: string | undefined },
): Promise<Result<DispatchResult>> {
  const located = resolveLocation();
  if (!located.ok) return located;

  const sessionId = sessionIdFor(options.taskId ?? randomUUID());
  return dispatch(located.data, { ...options, sessionId });
}

/** 供测试替换缓存 */
export function resetLocationCache(): void {
  cached = null;
  cachedAt = 0;
}
