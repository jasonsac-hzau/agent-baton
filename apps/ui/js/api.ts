import type {
  FocusResponse,
  MessagesResponse,
  RouteResponse,
  WorkspacesResponse,
} from './types.js';

const TOKEN_KEY = 'baton-token';

export function token(): string {
  return sessionStorage.getItem(TOKEN_KEY) || '';
}

export function captureToken(): void {
  const param = new URLSearchParams(location.search).get('token');
  if (param) sessionStorage.setItem(TOKEN_KEY, param);
}

/**
 * 桌面端（Wails WebView，同源 http://wails.localhost）数据接口走 bindings；
 * 浏览器直连（`baton serve`，127.0.0.1 + Bearer token）走 HTTP。
 *
 * 用 hostname 判别而不是 try-import：浏览器模式下 bindings 模块在顶层 import
 * "/wails/runtime.js"，静态导入会当场 404；所以桌面分支用动态 import。
 */
export function isDesktop(): boolean {
  return location.hostname === 'wails.localhost';
}

// ── HTTP 路径（serve / 浏览器调试） ──────────────────────────────────────────

async function request(path: string, options: RequestInit = {}) {
  const res = await fetch(path, {
    ...options,
    headers: { Authorization: `Bearer ${token()}`, ...((options.headers as Record<string, string> | undefined) || {}) },
  });
  // 先取文本再解析：非 JSON（多半是页面没连到 sidecar，拿到了 HTML 兜底页）时
  // 保留原文长度供调用方判断，不要让 null 静默流到业务层炸成 TypeError
  const raw = await res.text();
  let data: any = null;
  try {
    data = raw.length > 0 ? JSON.parse(raw) : null;
  } catch {
    data = null;
  }
  return { res, data, raw };
}

export function getJson(path: string) {
  return request(path);
}

export function postJson(path: string, body: unknown) {
  return request(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
}

// ── 数据接口：桌面走 bindings，浏览器走 HTTP（统一成同一返回形状） ────────────

/** 统一结果：ok=false 时 error 是面向用户的文案（不含错误码前缀） */
export interface ApiResult<T> {
  ok: boolean;
  status: number;
  data?: T;
  error?: string;
}

function errorText(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  // bindings 抛出的错误形如 "BATON_E_USAGE: 目录不存在"：界面只展示冒号后的部分
  const index = raw.indexOf(': ');
  return index >= 0 && raw.startsWith('BATON_E_') ? raw.slice(index + 2) : raw;
}

/** 动态加载生成的 bindings（仅桌面模式；模块缓存由浏览器负责） */
async function svc(): Promise<any> {
  const spec = './bindings/baton/internal/server/index.js';
  const mod = await import(/* @vite-ignore */ spec);
  return mod.Service;
}

function httpResult<T>(res: Response, data: any): ApiResult<T> {
  if (res.ok && data !== null && data !== undefined) {
    return { ok: true, status: res.status, data: data as T };
  }
  return {
    ok: false,
    status: res.status,
    error: data?.error?.message ?? `请求失败（${res.status}）`,
  };
}

function wsQuery(workspace: string): string {
  return workspace ? `&workspace=${encodeURIComponent(workspace)}` : '';
}

export async function apiWorkspaces(): Promise<ApiResult<WorkspacesResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).Workspaces();
      return { ok: true, status: 200, data };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await getJson('/api/v1/workspaces');
  return httpResult<WorkspacesResponse>(res, data);
}

export async function apiAddWorkspace(path: string): Promise<ApiResult<WorkspacesResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).AddWorkspace(path, '');
      return { ok: true, status: 200, data };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await postJson('/api/v1/workspaces', { path });
  return httpResult<WorkspacesResponse>(res, data);
}

export async function apiSetActive(path: string): Promise<ApiResult<{ active: string | null }>> {
  if (isDesktop()) {
    try {
      const active = await (await svc()).SetActive(path);
      return { ok: true, status: 200, data: { active } };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await postJson('/api/v1/workspaces/active', { path });
  return httpResult<{ active: string | null }>(res, data);
}

export async function apiMessages(
  workspace: string,
  agent: string,
  limit: number,
  since: string,
): Promise<ApiResult<MessagesResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).Messages(workspace, agent, limit, '', since);
      return { ok: true, status: 200, data };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const extra = since.length > 0 ? `&since=${encodeURIComponent(since)}` : '';
  const { res, data } = await getJson(
    `/api/v1/messages?agent=${agent}&limit=${limit}${wsQuery(workspace)}${extra}`,
  );
  return httpResult<MessagesResponse>(res, data);
}

export async function apiRoute(workspace: string, task: string): Promise<ApiResult<RouteResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).Route(workspace, task);
      return { ok: true, status: 200, data };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await getJson(`/api/v1/route?task=${encodeURIComponent(task)}${wsQuery(workspace)}`);
  return httpResult<RouteResponse>(res, data);
}

export async function apiFocus(agent: string): Promise<ApiResult<FocusResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).Focus(agent);
      return { ok: true, status: 200, data };
    } catch (err) {
      // 窗口未打开时 message 形如「未找到 workbuddy 的窗口」：沿用旧语义把它当 404 提示
      const message = errorText(err);
      return { ok: false, status: message.includes('未找到') ? 404 : 0, error: message };
    }
  }
  const { res, data } = await postJson('/api/v1/focus', { agent });
  return httpResult<FocusResponse>(res, data);
}
