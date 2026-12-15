/**
 * 前端领域类型：与 docs/20-spec/API.md V1.0 的响应体一一对应。
 *
 * 为什么单列一个文件：这些形状同时被 app / messages / contacts / minimap /
 * editor 的响应解析用到，散在各文件里就会出现「一处改了另一处还是旧形状」。
 * 改接口时先改这里，tsc 会把所有不一致的引用点报出来。
 */

/** 三个被观察的工具。顺序即界面里好友列表的顺序 */
export const AGENTS = ['workbuddy', 'dsh', 'datalens'] as const;

export type Agent = (typeof AGENTS)[number];

/** 当前视图：群聊或某个单聊 */
export type View = 'group' | Agent;

export function isAgent(value: string): value is Agent {
  return (AGENTS as readonly string[]).includes(value);
}

export interface ToolEntry {
  kind: string;
  target: string;
  summary: string;
  failed: boolean;
}

export interface Message {
  id: string;
  role: string;
  agent: string;
  ts: string;
  text: string;
  tools: ToolEntry[];
}

export interface Activity {
  agent: string;
  events: number;
  lastEventAt: string | null;
  running: boolean;
}

export interface Conflict {
  target: string;
  agents: string[];
  firstAt: string;
  lastAt: string;
}

export interface Skipped {
  agent: string;
  reason: string;
}

export interface SystemLine {
  ts: string;
  text: string;
}

export interface WorkspaceTrace {
  tool: string;
  sessions: number;
  lastActiveMs: number;
}

export interface WorkspaceItem {
  path: string;
  alias: string;
  addedAt?: string;
  lastOpenedAt?: string;
  registered?: boolean;
  exists?: boolean;
  traces?: WorkspaceTrace[];
  sessions?: number;
  lastActiveMs?: number;
}

/** GET /workspaces（以及 POST/DELETE 的同形响应） */
export interface WorkspacesResponse {
  ok: boolean;
  active: string | null;
  items: WorkspaceItem[];
  candidates: WorkspaceItem[];
}

/** GET /messages */
export interface MessagesResponse {
  ok: boolean;
  workspace: string;
  agent: string;
  messages: Message[];
  hasMore: boolean;
  mode: 'full' | 'incremental';
  cursor: string;
  activity: Activity[];
  conflicts: Conflict[];
  skipped: Skipped[];
}

export interface RouteScore {
  agent: string;
  score: number;
  reasons: string[];
}

/** GET /route */
export interface RouteResponse {
  ok: boolean;
  task: string;
  recommendation: string | null;
  scores: RouteScore[];
  skipped: Skipped[];
  note: string;
}

/** POST /focus */
export interface FocusResponse {
  ok: boolean;
  agent?: string;
  title?: string;
  activated?: boolean;
}

export interface ApiError {
  code: string;
  message: string;
  detail?: unknown;
}

export interface ErrorResponse {
  error?: ApiError;
}

/** 好友列表（contacts.ts 的渲染输入） */
export interface ContactItem {
  key: string;
  kind: 'group' | 'agent';
  title: string;
  subtitle: string;
  time: string;
  unread: number;
  running: boolean;
  active: boolean;
}

/** app.js 的全局状态；renderStream / renderMinimap 只读其中一部分（见各自参数类型） */
export type StreamView = {
  messages: Message[];
  system: SystemLine[];
  /** 当前视图，system 行需要知道叫谁 */
  view: string;
};

export interface AppState extends StreamView {
  workspace: string;
  workspaces: WorkspaceItem[];
  candidates: WorkspaceItem[];
  view: View;
  allMessages: Message[];
  activity: Activity[];
  conflicts: Conflict[];
  skipped: Skipped[];
  error: string;
  notice: string;
  updatedAt: string;
  sending: boolean;
  sig: string;
  seen: Record<string, string>;
  cursors: Record<string, string>;
}
