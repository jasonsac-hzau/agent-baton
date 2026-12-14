import type { ServerResponse } from 'node:http';
import { collectMessages, collectTimeline } from '../data.js';
import { resolveWorkspacePath } from './workspace.js';

/**
 * 读视图端点：`/timeline`（并行时间线）与 `/messages`（聊天记录）。
 *
 * 两者都依赖同一个 `workspace` 参数解析，放在一起可以共用一次目录校验。
 * 返回 true 表示已处理，调用方停止后续匹配。
 */
export interface ViewDeps {
  readonly projectRoot: string;
  readonly sendJson: (res: ServerResponse, status: number, body: unknown) => void;
}

function parseLimit(url: URL, fallback: number): number {
  const raw = Number.parseInt(url.searchParams.get('limit') ?? String(fallback), 10);
  if (Number.isNaN(raw)) return fallback;
  return Math.min(Math.max(raw, 1), 200);
}

export async function handleViewRequest(
  url: URL,
  res: ServerResponse,
  deps: ViewDeps,
): Promise<boolean> {
  const isTimeline = url.pathname === '/api/v1/timeline';
  const isMessages = url.pathname === '/api/v1/messages';
  if (!isTimeline && !isMessages) return false;

  const resolved = resolveWorkspacePath(url, deps.projectRoot);
  if (!resolved.ok) {
    deps.sendJson(res, 400, { error: { code: resolved.error.code, message: resolved.error.message } });
    return true;
  }

  if (isTimeline) {
    const payload = await collectTimeline(resolved.data, {
      agents: ['workbuddy', 'dsh', 'datalens'],
      limit: parseLimit(url, 200),
    });
    deps.sendJson(res, 200, { ok: true, ...payload });
    return true;
  }

  const before = url.searchParams.get('before');
  const since = url.searchParams.get('since');
  const payload = await collectMessages(resolved.data, {
    agent: url.searchParams.get('agent') ?? 'all',
    limit: parseLimit(url, 60),
    ...(before === null ? {} : { before }),
    ...(since === null || since.length === 0 ? {} : { since }),
  });
  deps.sendJson(res, 200, { ok: true, ...payload });
  return true;
}
