import type {
  ExternalWorkspacesResponse,
  HarnessAccountResponse,
  HarnessConfigResponse,
  HarnessConfigUpdate,
  HarnessDiscoverRequest,
  HarnessDiscoverResponse,
  HarnessEvent,
  HarnessEventsResponse,
  HarnessRunOptions,
  HarnessRunResponse,
  HarnessUsageResponse,
  FocusResponse,
  FsListResponse,
  FsReadResponse,
  FsStatResponse,
  FsWriteResponse,
  HarnessSessionResponse,
  HarnessSessionsResponse,
  HarnessPickWorkspaceResponse,
  HarnessStreamInfoResponse,
  HarnessWorkspacesResponse,
  MessagesResponse,
  RouteBacktestResponse,
  RouteResponse,
  WorkspacesResponse,
} from './types.js';

const TOKEN_KEY = 'baton-token';

export function token(): string {
  try {
    return sessionStorage.getItem(TOKEN_KEY) || '';
  } catch {
    return '';
  }
}

export function captureToken(): void {
  try {
    const param = new URLSearchParams(location.search).get('token');
    if (param) sessionStorage.setItem(TOKEN_KEY, param);
  } catch {
    /* 隐私模式下不持久化 */
  }
}

/**
 * 桌面端（Wails WebView，同源 http://wails.localhost）数据接口走 bindings；
 * 浏览器直连（`baton serve`，127.0.0.1 + Bearer token）走 HTTP。
 */
export function isDesktop(): boolean {
  return typeof location !== 'undefined' && location.hostname === 'wails.localhost';
}

/** 统一结果：ok=false 时 error 是面向用户的文案（不含错误码前缀） */
export interface ApiResult<T> {
  ok: boolean;
  status: number;
  data?: T;
  error?: string;
}

function authHeaders(extra: Record<string, string> = {}): Record<string, string> {
  const current = token();
  const headers: Record<string, string> = { ...extra };
  if (current.length > 0) headers.Authorization = `Bearer ${current}`;
  return headers;
}

async function request(path: string, options: RequestInit = {}) {
  const res = await fetch(path, {
    ...options,
    headers: authHeaders((options.headers as Record<string, string> | undefined) ?? {}),
  });
  const raw = await res.text();
  let data: any = null;
  try {
    data = raw.length > 0 ? JSON.parse(raw) : null;
  } catch {
    data = null;
  }
  return { res, data, raw };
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

function errorText(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  const index = raw.indexOf(': ');
  return index >= 0 && raw.startsWith('BATON_E_') ? raw.slice(index + 2) : raw;
}

/** 动态加载生成的 bindings（仅桌面模式） */
async function svc(): Promise<any> {
  const spec = './bindings/baton/internal/server/index.js';
  const mod = await import(/* @vite-ignore */ spec);
  return mod.Service;
}

function wsQuery(workspace: string): string {
  return workspace ? `&workspace=${encodeURIComponent(workspace)}` : '';
}

// ── 工作区 ──────────────────────────────────────────────────────────────────

export async function apiWorkspaces(): Promise<ApiResult<WorkspacesResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).Workspaces() };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/workspaces');
  return httpResult<WorkspacesResponse>(res, data);
}

export async function apiAddWorkspace(path: string, alias = ''): Promise<ApiResult<WorkspacesResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).AddWorkspace(path, alias) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/workspaces', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path, alias }),
  });
  return httpResult<WorkspacesResponse>(res, data);
}

export async function apiRemoveWorkspace(path: string): Promise<ApiResult<WorkspacesResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).RemoveWorkspace(path) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request(`/api/v1/workspaces?path=${encodeURIComponent(path)}`, { method: 'DELETE' });
  return httpResult<WorkspacesResponse>(res, data);
}

export async function apiSetActive(path: string): Promise<ApiResult<{ ok?: boolean; active: string | null }>> {
  if (isDesktop()) {
    try {
      const active = await (await svc()).SetActive(path);
      return { ok: true, status: 200, data: { ok: true, active: active ?? null } };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/workspaces/active', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
  return httpResult<{ ok?: boolean; active: string | null }>(res, data);
}

// ── 消息传递（外部工具） ────────────────────────────────────────────────────

export async function apiMessages(
  workspace: string,
  agent: string,
  limit: number,
  options: { before?: string; since?: string } = {},
): Promise<ApiResult<MessagesResponse>> {
  const before = options.before ?? '';
  const since = options.since ?? '';
  if (isDesktop()) {
    try {
      const data = await (await svc()).Messages(workspace, agent, limit, before, since);
      return { ok: true, status: 200, data };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const params = new URLSearchParams({ agent, limit: String(limit) });
  if (workspace) params.set('workspace', workspace);
  if (before) params.set('before', before);
  if (since) params.set('since', since);
  const { res, data } = await request(`/api/v1/messages?${params.toString()}`);
  return httpResult<MessagesResponse>(res, data);
}

export async function apiFocus(agent: string): Promise<ApiResult<FocusResponse>> {
  if (isDesktop()) {
    try {
      const data = await (await svc()).Focus(agent);
      return { ok: true, status: 200, data };
    } catch (err) {
      const message = errorText(err);
      return { ok: false, status: message.includes('未找到') ? 404 : 0, error: message };
    }
  }
  const { res, data } = await request('/api/v1/focus', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ agent }),
  });
  return httpResult<FocusResponse>(res, data);
}

// ── 路由推荐 ────────────────────────────────────────────────────────────────

export async function apiRoute(workspace: string, task: string): Promise<ApiResult<RouteResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).Route(workspace, task) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request(`/api/v1/route?task=${encodeURIComponent(task)}${wsQuery(workspace)}`);
  return httpResult<RouteResponse>(res, data);
}

export async function apiRouteBacktest(workspace: string): Promise<ApiResult<RouteBacktestResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).RouteBacktest(workspace) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const query = workspace ? `?workspace=${encodeURIComponent(workspace)}` : '';
  const { res, data } = await request(`/api/v1/route/backtest${query}`);
  return httpResult<RouteBacktestResponse>(res, data);
}

// ── 本软件 Harness 会话 ─────────────────────────────────────────────────────

export async function apiHarnessSessions(): Promise<ApiResult<HarnessSessionsResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).HarnessSessions() };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/harness/sessions');
  return httpResult<HarnessSessionsResponse>(res, data);
}

export async function apiCreateHarnessSession(workspace: string): Promise<ApiResult<HarnessSessionResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).CreateHarnessSession(workspace) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/harness/sessions', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ workspace }),
  });
  return httpResult<HarnessSessionResponse>(res, data);
}

export async function apiHarnessSessionMessages(id: string): Promise<ApiResult<HarnessSessionResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).HarnessSessionMessages(id) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request(`/api/v1/harness/sessions/messages?id=${encodeURIComponent(id)}`);
  return httpResult<HarnessSessionResponse>(res, data);
}

export async function apiAppendHarnessMessage(id: string, text: string): Promise<ApiResult<HarnessSessionResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).AppendHarnessMessage(id, text) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const { res, data } = await request('/api/v1/harness/sessions/messages', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id, text }),
  });
  return httpResult<HarnessSessionResponse>(res, data);
}

// ── 外部工作区会话摘要 ──────────────────────────────────────────────────────

export async function apiExternalWorkspaces(
  harness: string,
  workspace = '',
): Promise<ApiResult<ExternalWorkspacesResponse>> {
  if (isDesktop()) {
    try {
      return { ok: true, status: 200, data: await (await svc()).ExternalWorkspaces(harness, workspace) };
    } catch (err) {
      return { ok: false, status: 0, error: errorText(err) };
    }
  }
  const params = new URLSearchParams({ harness });
  if (workspace) params.set('workspace', workspace);
  const { res, data } = await request(`/api/v1/external/workspaces?${params.toString()}`);
  return httpResult<ExternalWorkspacesResponse>(res, data);
}

// ── 文件面（桌面端由 AssetHandler /api/v1/fs/* 提供，浏览器走 serve；均用 fetch） ──

export interface FsResult<T> {
  ok: boolean;
  status: number;
  data?: T;
  error?: string;
}

async function fsJson<T>(path: string, options: RequestInit = {}): Promise<FsResult<T>> {
  try {
    const res = await fetch(path, {
      ...options,
      headers: authHeaders((options.headers as Record<string, string> | undefined) ?? {}),
    });
    const raw = await res.text();
    let data: any = null;
    try {
      data = raw.length > 0 ? JSON.parse(raw) : null;
    } catch {
      data = null;
    }
    if (res.ok && data !== null && data.ok !== false) {
      return { ok: true, status: res.status, data: data as T };
    }
    return {
      ok: false,
      status: res.status,
      data: (data ?? undefined) as T | undefined,
      error: data?.error?.message ?? `请求失败（${res.status}）`,
    };
  } catch (err) {
    return { ok: false, status: 0, error: err instanceof Error ? err.message : String(err) };
  }
}

function fsQuery(workspace: string, path?: string): string {
  const params = new URLSearchParams();
  if (workspace) params.set('workspace', workspace);
  if (path !== undefined) params.set('path', path);
  return params.toString();
}

export function fsList(workspace: string, path = ''): Promise<FsResult<FsListResponse>> {
  return fsJson<FsListResponse>(`/api/v1/fs/list?${fsQuery(workspace, path)}`);
}

export function fsRead(workspace: string, path: string): Promise<FsResult<FsReadResponse>> {
  return fsJson<FsReadResponse>(`/api/v1/fs/read?${fsQuery(workspace, path)}`);
}

export function fsStat(workspace: string, path: string): Promise<FsResult<FsStatResponse>> {
  return fsJson<FsStatResponse>(`/api/v1/fs/stat?${fsQuery(workspace, path)}`);
}

export function fsWrite(
  workspace: string,
  path: string,
  text: string,
  ifMtime: number,
): Promise<FsResult<FsWriteResponse>> {
  return fsJson<FsWriteResponse>(`/api/v1/fs/write?${fsQuery(workspace, path)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text, ifMtime }),
  });
}

export async function fsRaw(workspace: string, path: string): Promise<Response> {
  return fetch(`/api/v1/fs/raw?${fsQuery(workspace, path)}`, { headers: authHeaders() });
}

// ── Harness agent 运行（HTTP/SSE；桌面端由 AssetHandler 同源分发） ────────────

async function harnessJson<T>(path: string, options: RequestInit = {}): Promise<ApiResult<T>> {
  try {
    const res = await fetch(path, {
      ...options,
      headers: authHeaders((options.headers as Record<string, string> | undefined) ?? {}),
    });
    const raw = await res.text();
    let data: any = null;
    try {
      data = raw.length > 0 ? JSON.parse(raw) : null;
    } catch {
      data = null;
    }
    return httpResult<T>(res, data);
  } catch (err) {
    return { ok: false, status: 0, error: err instanceof Error ? err.message : String(err) };
  }
}

export function apiHarnessRun(options: HarnessRunOptions): Promise<ApiResult<HarnessRunResponse>> {
  return harnessJson<HarnessRunResponse>('/api/v1/harness/sessions/run', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(options),
  });
}

export function apiHarnessEvents(sessionId: string, since = 0): Promise<ApiResult<HarnessEventsResponse>> {
  const params = new URLSearchParams({ sessionId, since: String(since) });
  return harnessJson<HarnessEventsResponse>(`/api/v1/harness/sessions/events?${params.toString()}`);
}

/** 桌面端本地 WebSocket 事件流的地址与临时 token（浏览器 serve 不调用）。 */
export function apiHarnessStreamInfo(): Promise<ApiResult<HarnessStreamInfoResponse>> {
  return harnessJson<HarnessStreamInfoResponse>('/api/v1/harness/stream-info');
}

export function apiHarnessWorkspaces(): Promise<ApiResult<HarnessWorkspacesResponse>> {
  return harnessJson<HarnessWorkspacesResponse>('/api/v1/harness/workspaces');
}

export function apiHarnessAddWorkspace(path: string): Promise<ApiResult<HarnessWorkspacesResponse>> {
  return harnessJson<HarnessWorkspacesResponse>('/api/v1/harness/workspaces', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
}

export function apiHarnessPickWorkspace(): Promise<ApiResult<HarnessPickWorkspaceResponse>> {
  return harnessJson<HarnessPickWorkspaceResponse>('/api/v1/harness/workspaces/pick', {
    method: 'POST',
  });
}

export function apiHarnessCancel(sessionId: string, turnId: string): Promise<ApiResult<{ ok: boolean }>> {
  return harnessJson<{ ok: boolean }>('/api/v1/harness/sessions/cancel', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sessionId, turnId }),
  });
}

export function apiHarnessInput(sessionId: string, text: string, kind = 'followup'): Promise<ApiResult<{ ok: boolean }>> {
  return harnessJson<{ ok: boolean }>('/api/v1/harness/sessions/input', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sessionId, text, kind }),
  });
}

export function apiHarnessUsage(sessionId: string): Promise<ApiResult<HarnessUsageResponse>> {
  return harnessJson<HarnessUsageResponse>(`/api/v1/harness/sessions/usage?sessionId=${encodeURIComponent(sessionId)}`);
}

export function apiHarnessApproval(
  sessionId: string,
  approvalId: string,
  decision: 'allowed-once' | 'rejected' | 'always',
): Promise<ApiResult<{ ok: boolean; decision: string }>> {
  return harnessJson<{ ok: boolean; decision: string }>('/api/v1/harness/approvals', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ sessionId, approvalId, decision }),
  });
}

/**
 * 订阅 Harness SSE 事件流（fetch + ReadableStream，支持 Authorization 头）。
 * 流结束时返回；网络/HTTP 错误抛出，由调用方决定重连或降级轮询。
 */
export async function streamHarnessEvents(
  sessionId: string,
  since: number,
  onEvent: (event: HarnessEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const params = new URLSearchParams({ sessionId, since: String(since), follow: '1' });
  const res = await fetch(`/api/v1/harness/sessions/events?${params.toString()}`, {
    headers: authHeaders({ Accept: 'text/event-stream' }),
    signal,
  });
  if (!res.ok) {
    let message = `事件流连接失败（${res.status}）`;
    try {
      const raw = await res.text();
      const parsed = JSON.parse(raw);
      if (parsed?.error?.message) message = parsed.error.message;
    } catch {
      /* ignore */
    }
    throw new Error(message);
  }
  if (res.body === null) throw new Error('当前环境不支持流式读取');
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  const dispatchFrame = (frame: string) => {
    const dataLines: string[] = [];
    for (const line of frame.split('\n')) {
      if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart());
    }
    if (dataLines.length === 0) return;
    try {
      const parsed = JSON.parse(dataLines.join('\n')) as HarnessEvent;
      if (parsed && typeof parsed.seq === 'number' && typeof parsed.type === 'string') onEvent(parsed);
    } catch {
      /* 忽略无法解析的帧 */
    }
  };
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    buffer = buffer.replace(/\r\n/g, '\n');
    let boundary = buffer.indexOf('\n\n');
    while (boundary >= 0) {
      const frame = buffer.slice(0, boundary);
      buffer = buffer.slice(boundary + 2);
      dispatchFrame(frame);
      boundary = buffer.indexOf('\n\n');
    }
  }
  if (buffer.trim().length > 0) dispatchFrame(buffer);
}

// ── Harness 模型提供商配置 / 账户余额（HTTP；桌面端由 AssetHandler 同源分发） ──

export function apiHarnessConfig(): Promise<ApiResult<HarnessConfigResponse>> {
  return harnessJson<HarnessConfigResponse>('/api/v1/harness/config');
}

export function apiHarnessSaveConfig(update: HarnessConfigUpdate): Promise<ApiResult<HarnessConfigResponse>> {
  return harnessJson<HarnessConfigResponse>('/api/v1/harness/config', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update),
  });
}

export function apiHarnessDiscover(req: HarnessDiscoverRequest): Promise<ApiResult<HarnessDiscoverResponse>> {
  return harnessJson<HarnessDiscoverResponse>('/api/v1/harness/config/discover', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req),
  });
}

export function apiHarnessAccount(providerId = ''): Promise<ApiResult<HarnessAccountResponse>> {
  const query = providerId ? `?providerId=${encodeURIComponent(providerId)}` : '';
  return harnessJson<HarnessAccountResponse>(`/api/v1/harness/account${query}`);
}
