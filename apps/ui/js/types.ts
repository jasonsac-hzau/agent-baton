/**
 * 前端领域类型：与 docs/20-spec/API.md V1.1 的响应体一一对应。
 *
 * 改接口时先改这里，tsc 会把所有不一致的引用点报出来。
 */

/** 三个被观察的外部工具。顺序即界面里好友列表的顺序 */
export const AGENTS = ['workbuddy', 'dsh', 'datalens'] as const;

export type Agent = (typeof AGENTS)[number];

/** 当前消息页：本软件 Harness 或某个外部好友 / 群聊 */
export type ChatTarget = 'harness' | 'group' | Agent;

export function isAgent(value: string): value is Agent {
  return (AGENTS as readonly string[]).includes(value);
}

export interface MessageTool {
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
  reasoning?: string;
  intermediate?: boolean;
  pending?: boolean;
  tools: MessageTool[];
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

export interface WorkspaceMarkers {
  managed?: boolean;
  tools?: string[] | null;
  conventions?: string[] | null;
  isGitRepo?: boolean;
}

export interface WorkspaceTrace {
  tool: string;
  sessions: number;
  lastActiveMs: number;
}

export interface WorkspaceItem {
  path: string;
  alias: string;
  addedAt: string;
  lastOpenedAt: string;
  registered: boolean;
  exists: boolean;
  markers: WorkspaceMarkers | null;
  traces: WorkspaceTrace[] | null;
  sessions: number;
  lastActiveMs: number;
}

export interface WorkspacesResponse {
  ok: boolean;
  active: string | null;
  items: WorkspaceItem[];
  candidates: WorkspaceItem[];
}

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

export interface FocusResponse {
  ok: boolean;
  agent?: string;
  title?: string;
  activated?: boolean;
}

export interface RouteScore {
  agent: string;
  score: number;
  reasons: string[];
}

export interface RouteResponse {
  ok: boolean;
  task: string;
  recommendation: string | null;
  scores: RouteScore[];
  skipped: Skipped[];
  note: string;
}

export interface RouteBacktestAgent {
  agent: string;
  total: number;
  matched: number;
  rate: number;
}

export interface RouteBacktestResponse {
  ok: boolean;
  evaluable: boolean;
  reason?: string;
  agents?: string[];
  overall?: number;
  sample?: number;
  perAgent?: RouteBacktestAgent[];
  note?: string;
}

export interface HarnessSessionSummary {
  id: string;
  workspace: string;
  title: string;
  createdAt: string;
  updatedAt: string;
  preview: string;
  messageCount: number;
}

export interface HarnessSessionDetail extends HarnessSessionSummary {
  messages: Message[];
}

export interface HarnessWorkspaceGroup {
  workspace: string;
  alias: string;
  sessions: HarnessSessionSummary[];
}

export interface HarnessWorkspaceItem {
  path: string;
  alias: string;
  addedAt: string;
  lastOpenedAt: string;
  exists: boolean;
}

export interface HarnessWorkspacesResponse {
  ok: boolean;
  active: string | null;
  items: HarnessWorkspaceItem[];
}

export interface HarnessPickWorkspaceResponse {
  ok: boolean;
  path: string;
}

export interface HarnessSessionsResponse {
  ok: boolean;
  active: string | null;
  groups: HarnessWorkspaceGroup[];
}

export interface HarnessSessionResponse {
  ok: boolean;
  session: HarnessSessionDetail;
}

export interface ExternalSessionSummary {
  id: string;
  title: string;
  updatedAt: string;
}

export interface ExternalWorkspaceGroup {
  workspace: string;
  alias: string;
  registered: boolean;
  active: boolean;
  sessions: ExternalSessionSummary[];
}

export interface ExternalWorkspacesResponse {
  ok: boolean;
  harness: string;
  groups: ExternalWorkspaceGroup[];
}

export interface FsEntry {
  name: string;
  path: string;
  type: 'dir' | 'file';
  size: number;
  mtime: number;
  ext: string;
}

export interface FsListResponse {
  ok: boolean;
  root: string;
  path: string;
  entries: FsEntry[];
}

export interface FsReadResponse {
  ok: boolean;
  kind: 'text' | 'too-large' | 'binary' | 'image' | 'pdf' | 'media';
  root?: string;
  path?: string;
  size?: number;
  mtime?: number;
  text?: string;
  lines?: number;
  eol?: string;
  mime?: string;
  ext?: string;
  reason?: string;
}

export interface FsStatResponse {
  ok: boolean;
  size: number;
  mtime: number;
  dir: boolean;
}

export interface FsWriteResponse {
  ok: boolean;
  root?: string;
  mtime: number;
  size?: number;
  error?: { code: string; message: string };
  current?: { text: string; mtime: number };
}

/** 侧栏「工作区与会话」分组的会话条目（与摘要同形） */
export type HarnessSessionItem = HarnessSessionSummary;

// ── Harness agent 运行接口（API.md V1.2 草案） ───────────────────────────────

export interface HarnessUsage {
  requests: number;
  inputTokens: number;
  cachedInputTokens: number;
  outputTokens: number;
  totalTokens: number;
  compactions: number;
  compactionSavedTokens: number;
  toolCalls: number;
  toolFailures: number;
  turnCount: number;
}

export interface HarnessEvent {
  v: number;
  seq: number;
  ts: string;
  type: string;
  turnId?: string;
  data?: Record<string, any>;
}

export interface HarnessRunResponse {
  ok: boolean;
  sessionId: string;
  turnId: string;
  workspace: string;
  mode: string;
  model: string;
}

export interface HarnessEventsResponse {
  ok: boolean;
  sessionId: string;
  events: HarnessEvent[];
  lastSeq: number;
  active: boolean;
  activeTurnId?: string;
  usage: HarnessUsage;
}

export interface HarnessStreamInfoResponse {
  ok: boolean;
  url: string;
  token: string;
}

export interface HarnessWSClientMessage {
  op: 'subscribe' | 'unsubscribe';
  sessionId: string;
  since?: number;
}

export interface HarnessWSServerMessage {
  type: 'event' | 'error';
  sessionId?: string;
  event?: HarnessEvent;
  message?: string;
}

export interface HarnessUsageResponse {
  ok: boolean;
  sessionId: string;
  usage: HarnessUsage;
  active: boolean;
  activeTurnId?: string;
}

export interface HarnessLayerTokens {
  layer: string;
  tokens: number;
}

export interface HarnessRunOptions {
  sessionId: string;
  workspace?: string;
  text: string;
  mode?: string;
  provider?: string;
  model?: string;
}

// ── Harness 多来源模型配置 / Key / 余额（Codex 风格配置与凭据分离） ──────────

export interface HarnessModelMeta {
  displayName?: string;
  contextWindow?: number;
  maxOutputTokens?: number;
}

export interface HarnessModelInfo extends HarnessModelMeta {
  slug: string;
  source?: string;
}

export interface HarnessProviderState {
  id: string;
  label: string;
  kind: 'openai-compatible' | 'anthropic' | string;
  baseUrl: string;
  models: string[];
  selectedModel: string;
  envKey?: string;
  defaultEnvKey?: string;
  envKeyInstructions?: string;
  headers?: Record<string, string>;
  envHeaders?: Record<string, string>;
  timeoutMs?: number;
  credentialSaved?: boolean;
  keyConfigured: boolean;
  keySource: string;
  keyMasked?: string;
  modelCatalog?: HarnessModelInfo[];
  isCustom: boolean;
  active: boolean;
}

export interface HarnessCatalog {
  activeProvider: string;
  activeModel: string;
  providers: HarnessProviderState[];
  warnings?: string[];
}

export interface HarnessConfigResponse {
  ok: boolean;
  config: HarnessCatalog;
}

export interface HarnessProviderPatch {
  id: string;
  label?: string;
  kind?: string;
  baseUrl?: string;
  envKey?: string;
  envKeyInstructions?: string;
  headers?: Record<string, string>;
  envHeaders?: Record<string, string>;
  timeoutMs?: number;
  modelMeta?: Record<string, HarnessModelMeta>;
  models?: string[];
  model?: string;
  /** 旧版兼容字段；新前端改用 credential 块 */
  apiKey?: string;
  clearKey?: boolean;
}

export interface HarnessCredentialPatch {
  providerId?: string;
  apiKey?: string;
  clear?: boolean;
}

export interface HarnessConfigUpdate {
  activeProvider?: string;
  activeModel?: string;
  provider?: HarnessProviderPatch;
  credential?: HarnessCredentialPatch;
}

export interface HarnessBalanceInfo {
  display: string;
  amount?: number;
  currency?: string;
  updatedAt?: string;
}

export interface HarnessSubscriptionQuota {
  id: string;
  label?: string;
  status?: string;
  usedPercent: number;
  remainingPercent: number;
  windowMinutes?: number;
  resetsAt?: string;
}

export interface HarnessSubscriptionInfo {
  planType?: string;
  nextResetAt?: string;
  note?: string;
  quotas?: HarnessSubscriptionQuota[];
}

export interface HarnessDiscoverRequest {
  providerId?: string;
  baseUrl?: string;
  kind?: string;
  envKey?: string;
  apiKey?: string;
  headers?: Record<string, string>;
  envHeaders?: Record<string, string>;
  timeoutMs?: number;
}

export interface HarnessDiscoverResult {
  providerId?: string;
  endpoint: string;
  connected: boolean;
  latencyMs: number;
  models?: HarnessModelInfo[];
  error?: string;
}

export interface HarnessDiscoverResponse {
  ok: boolean;
  result: HarnessDiscoverResult;
}

export interface HarnessAccountInfo {
  providerId: string;
  providerLabel: string;
  kind: 'api-key' | 'subscription' | 'unknown' | string;
  balance?: HarnessBalanceInfo;
  subscription?: HarnessSubscriptionInfo;
  note?: string;
  error?: string;
  updatedAt?: string;
}

export interface HarnessAccountResponse {
  ok: boolean;
  account: HarnessAccountInfo;
}
