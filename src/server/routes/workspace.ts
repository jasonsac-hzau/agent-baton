import type { IncomingMessage, ServerResponse } from 'node:http';
import { existsSync, statSync } from 'node:fs';
import { ERROR_CODES } from '../../shared/codes.js';
import { fail, ok, type Result } from '../../domain/result.js';
import { discoverWorkspaces, invalidateDiscovery } from '../../workspace/discover.js';
import { normalizeWorkspacePath, workspaceKey } from '../../workspace/paths.js';
import {
  addWorkspace,
  findRecord,
  loadRegistry,
  removeWorkspace,
  saveRegistry,
  setActive,
  type Registry,
} from '../../workspace/registry.js';

type SendJson = (res: ServerResponse, status: number, body: unknown) => void;

export interface WorkspaceDeps {
  readonly sendJson: SendJson;
  /** 启动时的工作目录，注册表为空时作为兜底 */
  readonly fallbackRoot: string;
}

const MAX_BODY_BYTES = 8 * 1024;

async function readJsonBody(req: IncomingMessage): Promise<Record<string, unknown> | null> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    const buf = chunk as Buffer;
    size += buf.length;
    if (size > MAX_BODY_BYTES) return null;
    chunks.push(buf);
  }
  try {
    const parsed: unknown = JSON.parse(Buffer.concat(chunks).toString('utf8'));
    return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}

function isDirectory(path: string): boolean {
  try {
    return statSync(path).isDirectory();
  } catch {
    return false;
  }
}

/** 请求里的 workspace 参数 → 绝对路径；缺省时用注册表 active，再退到启动目录 */
export function resolveWorkspacePath(url: URL, fallbackRoot: string): Result<string> {
  const raw = url.searchParams.get('workspace');
  if (raw !== null && raw.trim().length > 0) {
    const path = normalizeWorkspacePath(raw);
    if (!isDirectory(path)) {
      return fail(ERROR_CODES.USAGE, `工作区不存在或不是目录：${path}`, { workspace: raw });
    }
    return ok(path);
  }

  const registry = loadRegistry();
  if (registry.activePath !== null) {
    const path = normalizeWorkspacePath(registry.activePath);
    if (isDirectory(path)) return ok(path);
  }
  return ok(normalizeWorkspacePath(fallbackRoot));
}

function listPayload(registry: Registry) {
  const discovered = discoverWorkspaces();
  const registeredKeys = new Set(registry.items.map((item) => workspaceKey(item.path)));
  const byKey = new Map(discovered.map((item) => [workspaceKey(item.path), item]));

  const items = registry.items.map((item) => {
    const trace = byKey.get(workspaceKey(item.path));
    return {
      path: item.path,
      alias: item.alias,
      addedAt: item.addedAt,
      lastOpenedAt: item.lastOpenedAt,
      registered: true,
      exists: existsSync(item.path),
      markers: trace?.markers ?? null,
      traces: trace?.traces ?? [],
      sessions: trace?.sessions ?? 0,
      lastActiveMs: trace?.lastActiveMs ?? 0,
    };
  });

  const candidates = discovered
    .filter((item) => !registeredKeys.has(workspaceKey(item.path)))
    .map((item) => ({
      path: item.path,
      alias: item.name,
      addedAt: '',
      lastOpenedAt: '',
      registered: false,
      exists: true,
      markers: item.markers,
      traces: item.traces,
      sessions: item.sessions,
      lastActiveMs: item.lastActiveMs,
    }));

  return { active: registry.activePath, items, candidates };
}

/** 命中返回 true，由调用方停止后续路由匹配 */
export async function handleWorkspaceRequest(
  url: URL,
  req: IncomingMessage,
  res: ServerResponse,
  deps: WorkspaceDeps,
): Promise<boolean> {
  if (url.pathname === '/api/v1/workspaces' && req.method === 'GET') {
    deps.sendJson(res, 200, { ok: true, ...listPayload(loadRegistry()) });
    return true;
  }

  if (url.pathname === '/api/v1/workspaces' && req.method === 'POST') {
    const body = await readJsonBody(req);
    const raw = typeof body?.path === 'string' ? body.path.trim() : '';
    if (raw.length === 0) {
      deps.sendJson(res, 400, { error: { code: ERROR_CODES.USAGE, message: 'path 不能为空' } });
      return true;
    }
    const path = normalizeWorkspacePath(raw);
    if (!isDirectory(path)) {
      deps.sendJson(res, 400, {
        error: { code: ERROR_CODES.USAGE, message: `目录不存在：${path}` },
      });
      return true;
    }
    const alias = typeof body?.alias === 'string' ? body.alias : undefined;
    const next = addWorkspace(loadRegistry(), path, alias);
    saveRegistry(next);
    invalidateDiscovery();
    deps.sendJson(res, 200, { ok: true, ...listPayload(next) });
    return true;
  }

  if (url.pathname === '/api/v1/workspaces/active' && req.method === 'POST') {
    const body = await readJsonBody(req);
    const raw = typeof body?.path === 'string' ? body.path.trim() : '';
    const registry = loadRegistry();
    if (raw.length === 0) {
      deps.sendJson(res, 400, { error: { code: ERROR_CODES.USAGE, message: 'path 不能为空' } });
      return true;
    }
    if (findRecord(registry, raw) === null) {
      deps.sendJson(res, 404, {
        error: { code: ERROR_CODES.USAGE, message: '该工作区未纳管，请先添加' },
      });
      return true;
    }
    const next = setActive(registry, raw);
    saveRegistry(next);
    deps.sendJson(res, 200, { ok: true, active: next.activePath });
    return true;
  }

  if (url.pathname === '/api/v1/workspaces' && req.method === 'DELETE') {
    const raw = url.searchParams.get('path') ?? '';
    if (raw.length === 0) {
      deps.sendJson(res, 400, { error: { code: ERROR_CODES.USAGE, message: 'path 不能为空' } });
      return true;
    }
    const next = removeWorkspace(loadRegistry(), raw);
    saveRegistry(next);
    deps.sendJson(res, 200, { ok: true, ...listPayload(next) });
    return true;
  }

  return false;
}
