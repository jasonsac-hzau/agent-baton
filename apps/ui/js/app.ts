/**
 * Baton 控制台前端入口。
 *
 * 新布局（ChatGPT 桌面端风格）：
 *   左侧栏：工作区卡片 / 文件树（可折叠）/ 消息传递（可折叠）/ 功能模块 / 工作区（共享滚动）
 *   中间：Harness 消息（本软件 Harness 或消息传递好友页）/ 路由推荐 / 外部工作区 / 设置
 *   右侧：文件内容面板（可拖分隔条）
 *
 * 所有数据来自 /api/v1/*（浏览器）或 Wails bindings（桌面）；本文件不含 mock 数据。
 * 时间线 / 轮次不设独立前端模块（信息在群聊消息中体现）。
 */

import {
  apiAddWorkspace, apiCreateHarnessSession, apiExternalWorkspaces,
  apiFocus, apiHarnessAccount, apiHarnessAddWorkspace, apiHarnessPickWorkspace, apiHarnessSaveConfig, apiHarnessSessionMessages, apiHarnessSessions, apiMessages, apiRemoveWorkspace,
  apiRoute, apiRouteBacktest, apiSetActive, apiWorkspaces, captureToken,
} from './api.js';
import { renderFriendList, type FriendItem } from './contacts.js';
import { byId, closest, qs, qsa } from './dom.js';
import { createFilePane } from './filepane.js';
import { createFileTree } from './filetree.js';
import { icon } from './icons.js';
import { initWindowChrome } from './desktop-bridge.js';
import { createHarnessAgent, type HarnessAgent, type HarnessStatus } from './harness-agent.js';
import { enhanceSelects } from './dropdown.js';
import {
  CONTEXT_RING_CIRCUMFERENCE, accountSummaryView, contextRingDashOffset, contextUsage,
  draftGreeting, harnessHasModels, modelSelectionAvailable, modelTriggerView, modelUsageKey,
  normalizeModelUsage, preferredModelSelection, renderContextPanelHtml, renderModelList,
  renderModelProviderList, renderWorkspacePickerList, resolveModelMenuProvider,
} from './harness-chrome.js';
import { renderThreadHtml } from './messages.js';
import { ProviderSettings } from './provider-settings.js';
import {
  apply as applySettings, bindSettingsPage, get as getSetting, GROUPS, renderSettingsPage, set as setSetting,
} from './settings.js';
import type {
  Activity, Agent, ChatTarget, Conflict, ExternalWorkspaceGroup, HarnessAccountInfo, HarnessCatalog,
  HarnessSessionDetail, HarnessSessionSummary, HarnessWorkspaceGroup, Message,
  RouteBacktestResponse, RouteResponse, Skipped, WorkspaceItem, WorkspacesResponse,
  HarnessWorkspacesResponse,
} from './types.js';
import { AGENTS, isAgent } from './types.js';
import { autoGrow, collapseSpace, esc, hhmm, toast } from './util.js';

type ModuleId = 'harness' | 'route' | 'workspaces' | 'settings';

interface SettingsSectionDef {
  id: string;
  label: string;
}

const SETTINGS_SECTIONS: SettingsSectionDef[] = [
  { id: 'provider', label: '模型与提供商' },
  ...GROUPS.map((group) => ({ id: group, label: group })),
];

interface ModuleDef {
  id: ModuleId;
  iconName: string;
  label: string;
  hint: string;
}

const MODULES: ModuleDef[] = [
  { id: 'harness', iconName: 'message', label: 'Harness 消息', hint: '本软件 Harness 的消息交互区' },
  { id: 'route', iconName: 'route', label: '路由推荐', hint: '按历史表现推荐执行工具' },
  { id: 'workspaces', iconName: 'folders', label: '外部工作区', hint: '按外部 Harness 分类的工作区与会话' },
];

const AGENT_COLORS: Record<string, string> = { workbuddy: '#7fb0ff', dsh: '#c19cff', datalens: '#6fd3a2' };
const HARNESS_LABEL: Record<string, string> = { workbuddy: 'WorkBuddy', dsh: 'dsh', datalens: 'DataLens' };
const FRIEND_TITLES: Record<string, string> = { group: '群聊', workbuddy: 'workbuddy', dsh: 'dsh', datalens: 'datalens' };

interface FriendState {
  key: 'group' | Agent;
  title: string;
  preview: string;
  time: string;
  running: boolean;
  skipped: string;
}

interface ExternalCache {
  messages: Message[];
  activity: Activity[];
  conflicts: Conflict[];
  skipped: Skipped[];
  cursor: string;
  loaded: boolean;
}

interface ExternalDataState {
  loading: boolean;
  error: string;
  groups: ExternalWorkspaceGroup[];
}

const SEEN_KEY = 'baton:seen:v1';
const MODEL_USAGE_KEY = 'baton:modelUsage:v1';

const state = {
  module: 'harness' as ModuleId,
  chatTarget: 'harness' as ChatTarget,
  target: 'workbuddy' as Agent,
  activeWs: '',
  workspaces: [] as WorkspaceItem[],
  candidates: [] as WorkspaceItem[],
  collapsed: false,
  treeOpen: false,
  msgOpen: true,
  wsCollapsed: {} as Record<string, boolean>,
  extCollapsed: {} as Record<string, boolean>,
  harnessGroups: [] as HarnessWorkspaceGroup[],
  harnessWorkspace: '',
  harnessSession: '',
  harnessDraft: false,
  draftWorkspace: '',
  draftProvider: '',
  draftModel: '',
  draftSending: false,
  harnessMessages: [] as Message[],
  harnessCatalog: null as HarnessCatalog | null,
  harnessProvider: '',
  harnessModel: '',
  harnessAccount: null as HarnessAccountInfo | null,
  harnessAccountLoading: false,
  harnessModelMenuOpen: false,
  harnessModelFocus: '',
  harnessModelQuery: '',
  harnessModelSaving: false,
  harnessWorkspaceMenuOpen: false,
  harnessWorkspaceQuery: '',
  harnessContextPinned: false,
  modelUsage: {} as Record<string, number>,
  friends: [] as FriendState[],
  cache: {} as Record<string, ExternalCache>,
  externalData: {
    workbuddy: { loading: true, error: '', groups: [] },
    dsh: { loading: true, error: '', groups: [] },
    datalens: { loading: true, error: '', groups: [] },
  } as Record<Agent, ExternalDataState>,
  routeCards: {} as Record<string, RouteResponse[]>,
  collapsedProcess: {} as Record<string, boolean>,
  routeResult: null as RouteResponse | null,
  routeBacktest: null as RouteBacktestResponse | null,
  seen: {} as Record<string, string>,
};

let providerSettings: ProviderSettings | null = null;
let settingsSection = 'provider';

const harnessAgent: HarnessAgent = createHarnessAgent({
  onUpdate: (sessionId) => { handleHarnessUpdate(sessionId); },
  onTurnClosed: (sessionId) => { void handleHarnessTurnClosed(sessionId); },
  toast: (message) => toast(message),
});

function wsKey(path: string): string {
  return path.replace(/\\/g, '/').replace(/\/+$/u, '').toLowerCase();
}

function workspaceAlias(path = state.activeWs): string {
  const hit = state.workspaces.find((item) => wsKey(item.path) === wsKey(path));
  return hit?.alias ?? '';
}

function workspaceItem(path: string): WorkspaceItem | null {
  return state.workspaces.find((item) => wsKey(item.path) === wsKey(path)) ?? null;
}

function isHarnessContext(): boolean {
  return state.module === 'harness' && state.chatTarget === 'harness';
}

function baseName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/u, '');
  const index = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
  return index >= 0 ? trimmed.slice(index + 1) : trimmed;
}

function harnessWorkspaceAlias(path: string): string {
  if (path === '') return '';
  const group = state.harnessGroups.find((item) => wsKey(item.workspace) === wsKey(path));
  if (group !== undefined && group.alias !== '') return group.alias;
  return baseName(path) || path;
}

function displayedHarnessWorkspace(): string {
  return state.harnessDraft && state.draftWorkspace !== '' ? state.draftWorkspace : state.harnessWorkspace;
}

function currentTreeWorkspace(): string {
  return isHarnessContext() ? displayedHarnessWorkspace() : state.activeWs;
}

function currentTreeAlias(): string {
  if (isHarnessContext()) {
    const workspace = displayedHarnessWorkspace();
    return workspace === '' ? '' : harnessWorkspaceAlias(workspace);
  }
  return workspaceAlias(state.activeWs);
}

let treeWorkspaceReady = false;

async function syncTreeWorkspace(): Promise<void> {
  const workspace = currentTreeWorkspace();
  const current = fileTree.getWorkspace();
  if (treeWorkspaceReady && current === workspace) return;
  if (treeWorkspaceReady && current !== '' && wsKey(current) !== wsKey(workspace)) {
    if (!filePane.confirmDiscard()) return;
    filePane.resetForWorkspace();
  }
  await fileTree.setWorkspace(workspace, currentTreeAlias());
  treeWorkspaceReady = true;
}

function readModelUsage(): Record<string, number> {
  try {
    return normalizeModelUsage(JSON.parse(localStorage.getItem(MODEL_USAGE_KEY) || '{}'));
  } catch {
    return {};
  }
}

function recordModelUsage(provider: string, model: string): void {
  if (provider === '' || model === '') return;
  const key = modelUsageKey(provider, model);
  state.modelUsage[key] = (state.modelUsage[key] ?? 0) + 1;
  try {
    localStorage.setItem(MODEL_USAGE_KEY, JSON.stringify(state.modelUsage));
  } catch {
    /* 隐私模式忽略 */
  }
}

function chromeProviderId(): string {
  return state.harnessDraft ? state.draftProvider : state.harnessProvider;
}

function chromeModelId(): string {
  return state.harnessDraft ? state.draftModel : state.harnessModel;
}

function draftWorkspaceAlias(path = state.draftWorkspace): string {
  return path === '' ? '' : harnessWorkspaceAlias(path);
}

function reconcileDraftModel(): void {
  if (!state.harnessDraft) return;
  if (modelSelectionAvailable(state.harnessCatalog, state.draftProvider, state.draftModel)) return;
  const preferred = preferredModelSelection(state.harnessCatalog, state.modelUsage);
  if (preferred !== null) {
    state.draftProvider = preferred.provider;
    state.draftModel = preferred.model;
  } else {
    state.draftProvider = '';
    state.draftModel = '';
  }
}

function initFriendsState(): void {
  state.friends = (['group', ...AGENTS] as Array<'group' | Agent>).map((key) => ({
    key,
    title: FRIEND_TITLES[key] ?? key,
    preview: '加载中…',
    time: '',
    running: false,
    skipped: '',
  }));
}

function resetFriendsState(): void {
  initFriendsState();
}

function resetExternalData(): void {
  for (const agent of AGENTS) {
    state.externalData[agent] = { loading: true, error: '', groups: [] };
  }
}

// ============================================================================
// 轻提示 / 剪贴板 / 顶栏
// ============================================================================

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    /* 非安全上下文/未授权时退回 execCommand */
  }
  try {
    const area = document.createElement('textarea');
    area.value = text;
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  } catch {
    return false;
  }
}

function isModuleNavActive(id: string): boolean {
  if (state.module === 'harness') return id === 'harness' && state.chatTarget === 'harness';
  return id === state.module;
}

function contactMeta(target: string): string {
  if (target === 'group') {
    const active = (state.cache['all']?.activity ?? []).filter((item) => item.events > 0).length;
    return `3 个工具 · ${active} 个有活动`;
  }
  if (target === 'workbuddy') return '单聊 · 工具会话';
  if (target === 'dsh') return '单聊 · 工具会话';
  return '未接入';
}

function setTopbar(): void {
  // 浏览器模式无标题栏；桌面端标题栏只显示当前视图标题（其余字段已移除）。
  const title = qs<HTMLElement>('#tbTitle');
  if (title === null) return;
  if (state.module === 'harness' && state.chatTarget === 'harness') {
    if (state.harnessDraft) {
      title.textContent = '新会话';
      return;
    }
    const summary = findHarnessSessionSummary(state.harnessSession);
    title.textContent = summary?.title || 'Harness';
    return;
  }
  if (state.module === 'route') {
    title.textContent = '路由推荐';
    return;
  }
  if (state.module === 'workspaces') {
    title.textContent = '外部工作区';
    return;
  }
  title.textContent = 'Baton';
}

function syncView(): void {
  const viewId = state.module === 'harness' ? 'view-harness' : `view-${state.module}`;
  qsa<HTMLElement>('.view').forEach((view) => view.classList.toggle('active', view.id === viewId));
  qsa<HTMLElement>('[data-module]').forEach((button) => {
    button.classList.toggle('active', isModuleNavActive(button.dataset.module ?? ''));
  });
  renderFriends();
  renderHarnessSidebar();
  renderWsHeader();
  renderWsMenu();
  setTopbar();
}

// ============================================================================
// 设置弹窗（覆盖主窗口；左侧设置模块 / 右侧详情）
// ============================================================================

function renderSettingsModalNav(): void {
  const nav = qs<HTMLElement>('#settingsNavList');
  if (nav === null) return;
  nav.innerHTML = SETTINGS_SECTIONS.map((section) => `
    <button class="settings-nav-item${section.id === settingsSection ? ' active' : ''}" type="button" data-settings-section="${esc(section.id)}">
      ${icon(section.id === 'provider' ? 'layers' : 'settings', 15)}
      <span>${esc(section.label)}</span>
    </button>`).join('');
}

function selectSettingsModalSection(id: string): void {
  settingsSection = SETTINGS_SECTIONS.some((section) => section.id === id) ? id : 'provider';
  const providerPane = qs<HTMLElement>('#settingsPaneProvider');
  const generalPane = qs<HTMLElement>('#settingsPaneGeneral');
  if (providerPane !== null) providerPane.hidden = settingsSection !== 'provider';
  if (generalPane !== null) generalPane.hidden = settingsSection === 'provider';
  qsa<HTMLElement>('#settingsList .set-group').forEach((section) => {
    section.hidden = settingsSection === 'provider' || section.dataset.settingsGroup !== settingsSection;
  });
  qsa<HTMLElement>('#settingsNavList .settings-nav-item').forEach((button) => {
    button.classList.toggle('active', button.dataset.settingsSection === settingsSection);
  });
}

function openSettingsModal(section = 'provider'): void {
  const modal = qs<HTMLElement>('#settingsModal');
  if (modal === null) return;
  modal.hidden = false;
  renderSettingsModalNav();
  selectSettingsModalSection(section);
  byId<HTMLElement>('settingsNav').classList.add('active');
}

function closeSettingsModal(): void {
  const modal = qs<HTMLElement>('#settingsModal');
  if (modal === null || modal.hidden) return;
  modal.hidden = true;
  byId<HTMLElement>('settingsNav').classList.remove('active');
  closeWsMenu();
  if (state.harnessModelMenuOpen) closeHarnessModelMenu();
  if (state.harnessContextPinned) closeHarnessContext();
}

// ============================================================================
// 左侧栏：折叠模块 / 工作区卡片 / 功能模块 / 工作区与会话
// ============================================================================

function applyAccordions(): void {
  byId<HTMLElement>('fileTreeBody').hidden = !state.treeOpen;
  byId<HTMLElement>('treeAcc').classList.toggle('open', state.treeOpen);
  byId<HTMLElement>('treeToggle').setAttribute('aria-expanded', String(state.treeOpen));

  byId<HTMLElement>('friendList').hidden = !state.msgOpen;
  byId<HTMLElement>('msgAcc').classList.toggle('open', state.msgOpen);
  byId<HTMLElement>('msgToggle').setAttribute('aria-expanded', String(state.msgOpen));
}

function toggleTree(): void {
  state.treeOpen = !state.treeOpen;
  applyAccordions();
}

function toggleMessagePassing(): void {
  state.msgOpen = !state.msgOpen;
  applyAccordions();
}

function renderModuleNav(): void {
  byId<HTMLElement>('moduleNav').innerHTML = '<div class="sb-label">功能模块</div>' + MODULES.map((module) => `
    <button class="nav-item${isModuleNavActive(module.id) ? ' active' : ''}" data-module="${module.id}" type="button" title="${esc(module.hint)}">
      ${icon(module.iconName, 18)}
      <span class="nav-label">${esc(module.label)}</span>
    </button>`).join('');
}

function renderWsHeader(): void {
  if (isHarnessContext()) {
    const path = displayedHarnessWorkspace();
    const alias = path ? harnessWorkspaceAlias(path) : '';
    byId<HTMLElement>('wsName').textContent = alias || '选择工作区';
    byId<HTMLElement>('wsPath').textContent = path || '点击选择本地文件夹';
    byId<HTMLElement>('wsAvatar').textContent = path ? alias.slice(0, 1).toUpperCase() : '+';
    const treeMeta = qs<HTMLElement>('#treeMeta');
    if (treeMeta !== null) treeMeta.textContent = currentTreeAlias();
    return;
  }
  const ws = workspaceItem(state.activeWs);
  byId<HTMLElement>('wsName').textContent = ws ? ws.alias : '未选择工作区';
  byId<HTMLElement>('wsPath').textContent = ws ? ws.path : '在「外部工作区」中纳管目录';
  byId<HTMLElement>('wsAvatar').textContent = (ws ? ws.alias : '?').slice(0, 1).toUpperCase();
  const treeMeta = qs<HTMLElement>('#treeMeta');
  if (treeMeta !== null) treeMeta.textContent = currentTreeAlias();
}

function renderWsMenu(): void {
  if (isHarnessContext()) {
    const activePath = displayedHarnessWorkspace();
    const options = state.harnessGroups.map((group) => `
      <button class="ws-opt" type="button" data-ws-set="${esc(group.workspace)}" role="menuitem" title="${esc(group.workspace)}">
        <span class="ws-opt-main"><span>${esc(group.alias)}</span><code>${esc(group.workspace)}</code></span>
        ${wsKey(group.workspace) === wsKey(activePath) ? `<span class="check">${icon('check', 15)}</span>` : ''}
      </button>`).join('');
    byId<HTMLElement>('wsMenu').innerHTML = (options || '<div class="muted small" style="padding:8px">暂无工作区</div>') + `
      <div class="ws-menu-sep"></div>
      <button class="ws-menu-manage" type="button">
        ${icon('folder', 15)}<span>选择文件夹…</span>
      </button>`;
    return;
  }
  const options = state.workspaces.map((item) => `
    <button class="ws-opt" type="button" data-ws-set="${esc(item.path)}" role="menuitem">
      <span class="ws-opt-main"><span>${esc(item.alias)}</span><code>${esc(item.path)}</code></span>
      ${wsKey(item.path) === wsKey(state.activeWs) ? `<span class="check">${icon('check', 15)}</span>` : ''}
    </button>`).join('');
  byId<HTMLElement>('wsMenu').innerHTML = (options || '<div class="muted small" style="padding:8px">暂无已纳管工作区</div>') + `
    <div class="ws-menu-sep"></div>
    <button class="ws-menu-manage" type="button">
      ${icon('folders', 15)}<span>管理工作区…</span>
    </button>`;
}

function toggleWsMenu(force?: boolean): void {
  const menu = byId<HTMLElement>('wsMenu');
  const wrap = byId<HTMLElement>('wsWrap');
  const button = byId<HTMLElement>('wsBtn');
  const open = force !== undefined ? force : menu.hidden;
  if (open) renderWsMenu();
  menu.hidden = !open;
  wrap.classList.toggle('open', open);
  button.setAttribute('aria-expanded', String(open));
}

function closeWsMenu(): void {
  if (byId<HTMLElement>('wsMenu').hidden) return;
  toggleWsMenu(false);
}

function setCollapsed(value: boolean): void {
  state.collapsed = value;
  byId<HTMLElement>('app').classList.toggle('collapsed', value);
  byId<HTMLElement>('expandBtn').hidden = !value;
}

// ============================================================================
// 消息传递（好友列表 + 外部消息）
// ============================================================================

function readSeen(): Record<string, string> {
  try {
    return JSON.parse(localStorage.getItem(SEEN_KEY) || '{}') as Record<string, string>;
  } catch {
    return {};
  }
}

function seenKey(agent: string): string {
  return `${wsKey(state.activeWs)}|${agent}`;
}

function markSeenAgents(agents: readonly string[]): void {
  const messages = state.cache['all']?.messages ?? [];
  for (const agent of agents) {
    let latest = '';
    for (const message of messages) {
      if (message.agent === agent && message.ts > latest) latest = message.ts;
    }
    state.seen[seenKey(agent)] = latest || new Date().toISOString();
  }
  try {
    localStorage.setItem(SEEN_KEY, JSON.stringify(state.seen));
  } catch {
    /* 隐私模式忽略 */
  }
}

function unreadOf(agent: string): number {
  const since = state.seen[seenKey(agent)];
  if (!since) return 0;
  let count = 0;
  for (const message of state.cache['all']?.messages ?? []) {
    if (message.agent !== agent) continue;
    if (message.role === 'user') continue;
    if (message.ts > since) count += 1;
  }
  return count;
}

function renderFriends(): void {
  const box = qs<HTMLElement>('#friendList');
  if (box === null) return;
  let totalUnread = 0;
  const items: FriendItem[] = state.friends.map((friend) => {
    const active = state.module === 'harness' && state.chatTarget === friend.key;
    const unread = friend.key === 'group'
      ? AGENTS.reduce((sum, agent) => sum + unreadOf(agent), 0)
      : unreadOf(friend.key);
    if (!active) totalUnread += unread;
    return {
      key: friend.key,
      title: friend.title,
      preview: friend.preview,
      time: friend.time,
      unread: active ? 0 : unread,
      running: friend.running,
      skipped: friend.skipped,
      active,
    };
  });
  renderFriendList(box, items);
  const meta = qs<HTMLElement>('#msgMeta');
  if (meta !== null) meta.textContent = totalUnread > 0 ? `${totalUnread} 未读` : '';
}

function mergeMessages(old: Message[], incoming: Message[]): Message[] {
  const map = new Map<string, Message>(old.map((message) => [message.id, message]));
  for (const message of incoming) map.set(message.id, message);
  const merged = [...map.values()].sort((a, b) => (a.ts === b.ts ? a.id.localeCompare(b.id) : a.ts.localeCompare(b.ts)));
  return merged.length > 400 ? merged.slice(merged.length - 400) : merged;
}

function previewOfMessage(message: Message): string {
  if (message.role === 'tool') {
    const count = Array.isArray(message.tools) ? message.tools.length : 0;
    return `${count} 次工具调用`;
  }
  return collapseSpace(message.text || '').slice(0, 36);
}

function updateFriendFromMessages(agent: string, messages: Message[], activity: Activity[], skipped: Skipped[]): void {
  const friend = state.friends.find((item) => item.key === agent);
  if (friend === undefined) return;
  const skip = skipped.find((item) => item.agent === agent);
  friend.skipped = skip ? skip.reason : '';
  friend.running = activity.some((item) => item.agent === agent && item.running);
  if (skip !== undefined) {
    friend.preview = `未接入：${skip.reason}`;
    return;
  }
  for (let index = messages.length - 1; index >= 0; index -= 1) {
    const message = messages[index];
    if (message === undefined || message.agent !== agent) continue;
    friend.preview = previewOfMessage(message);
    friend.time = hhmm(message.ts);
    return;
  }
  if (friend.preview === '加载中…') friend.preview = '暂无消息';
}

function updateGroupFriend(messages: Message[], activity: Activity[]): void {
  const friend = state.friends.find((item) => item.key === 'group');
  if (friend === undefined) return;
  friend.running = activity.some((item) => item.running);
  for (let index = messages.length - 1; index >= 0; index -= 1) {
    const message = messages[index];
    if (message === undefined) continue;
    friend.preview = previewOfMessage(message);
    friend.time = hhmm(message.ts);
    return;
  }
  if (friend.preview === '加载中…') friend.preview = '暂无消息';
}

function updateFriendsOverview(messages: Message[], activity: Activity[], skipped: Skipped[]): void {
  updateGroupFriend(messages, activity);
  for (const agent of AGENTS) updateFriendFromMessages(agent, messages, activity, skipped);
}

async function loadExternalMessages(key: string, incremental = false): Promise<void> {
  const existing = state.cache[key];
  const since = incremental ? existing?.cursor ?? '' : '';
  const res = await apiMessages(state.activeWs, key, 120, since ? { since } : {});
  if (!res.ok || res.data === undefined) return;
  const data = res.data;
  const cache: ExternalCache = existing ?? {
    messages: [], activity: [], conflicts: [], skipped: [], cursor: '', loaded: false,
  };
  const incoming = data.messages ?? [];
  if (incremental && data.mode === 'incremental' && since) {
    cache.messages = mergeMessages(cache.messages, incoming);
  } else {
    cache.messages = mergeMessages([], incoming);
  }
  cache.activity = data.activity ?? [];
  cache.conflicts = data.conflicts ?? [];
  cache.skipped = data.skipped ?? [];
  cache.cursor = data.cursor || cache.cursor;
  cache.loaded = true;
  state.cache[key] = cache;
  if (key === 'all') {
    updateFriendsOverview(cache.messages, cache.activity, cache.skipped);
    renderFriends();
  } else if (isAgent(key)) {
    updateFriendFromMessages(key, cache.messages, cache.activity, cache.skipped);
    renderFriends();
  }
  if (state.module === 'harness' && state.chatTarget !== 'harness') renderThread();
}

async function refreshOverview(): Promise<void> {
  const res = await apiMessages(state.activeWs, 'all', 120);
  if (!res.ok || res.data === undefined) return;
  const data = res.data;
  state.cache['all'] = {
    messages: mergeMessages([], data.messages ?? []),
    activity: data.activity ?? [],
    conflicts: data.conflicts ?? [],
    skipped: data.skipped ?? [],
    cursor: data.cursor || '',
    loaded: true,
  };
  updateFriendsOverview(state.cache['all'].messages, state.cache['all'].activity, state.cache['all'].skipped);
  renderFriends();
  if (state.module === 'harness' && state.chatTarget === 'group') renderThread();
}

// ============================================================================
// 本软件 Harness：会话
// ============================================================================

function harnessSessionsForWorkspace(workspace = state.harnessWorkspace): HarnessSessionSummary[] {
  const group = state.harnessGroups.find((item) => wsKey(item.workspace) === wsKey(workspace));
  return group?.sessions ?? [];
}

function harnessWorkspaceForSession(id: string): string {
  const summary = findHarnessSessionSummary(id);
  return summary?.workspace || state.harnessWorkspace;
}

function findHarnessSessionSummary(id: string): HarnessSessionSummary | null {
  for (const group of state.harnessGroups) {
    for (const session of group.sessions) {
      if (session.id === id) return session;
    }
  }
  return null;
}

function currentHarnessSummary(): HarnessSessionSummary | null {
  if (!state.harnessSession) return null;
  const inActive = harnessSessionsForWorkspace().find((item) => item.id === state.harnessSession);
  return inActive ?? findHarnessSessionSummary(state.harnessSession);
}

async function loadHarnessSessions(preserveSelection: boolean, keepWorkspace = false): Promise<void> {
  const res = await apiHarnessSessions();
  if (!res.ok || res.data === undefined) {
    if (res.status !== 401) toast(res.error ?? '加载 Harness 会话失败');
    return;
  }
  state.harnessGroups = res.data.groups ?? [];
  if (!keepWorkspace) {
    const hasWorkspace = state.harnessWorkspace !== ''
      && state.harnessGroups.some((group) => wsKey(group.workspace) === wsKey(state.harnessWorkspace));
    if (!hasWorkspace) {
      const preferred = state.harnessGroups.find((group) => (group.sessions?.length ?? 0) > 0)
        ?? state.harnessGroups[0];
      state.harnessWorkspace = preferred?.workspace ?? '';
    }
  }
  const list = harnessSessionsForWorkspace();
  if (!state.harnessDraft && (!preserveSelection || !list.some((item) => item.id === state.harnessSession))) {
    state.harnessSession = list[0]?.id ?? '';
  }
  renderHarnessSidebar();
  renderWsHeader();
  renderWsMenu();
}

function updateSessionSummary(detail: HarnessSessionDetail): void {
  for (const group of state.harnessGroups) {
    const index = group.sessions.findIndex((item) => item.id === detail.id);
    if (index < 0) continue;
    group.sessions[index] = {
      id: detail.id,
      workspace: detail.workspace,
      title: detail.title,
      createdAt: detail.createdAt,
      updatedAt: detail.updatedAt,
      preview: detail.preview,
      messageCount: detail.messageCount,
    };
    group.sessions.sort((a, b) => (a.updatedAt === b.updatedAt ? b.id.localeCompare(a.id) : b.updatedAt.localeCompare(a.updatedAt)));
    return;
  }
}

async function fetchHarnessMessages(id: string): Promise<void> {
  if (!id) {
    state.harnessMessages = [];
    renderThread();
    return;
  }
  const res = await apiHarnessSessionMessages(id);
  if (!res.ok || res.data === undefined) {
    if (res.status === 404) {
      state.harnessSession = '';
      state.harnessMessages = [];
      renderThread();
    } else {
      toast(res.error ?? '读取 Harness 会话失败');
    }
    return;
  }
  const previousId = state.harnessSession;
  if (previousId !== id && previousId !== '') {
    // 用户已切走，丢弃过期响应
    return;
  }
  state.harnessMessages = res.data.session.messages ?? [];
  updateSessionSummary(res.data.session);
  renderHarnessSidebar();
  renderThread();
  setTopbar();
}

async function loadHarnessMessages(id: string): Promise<void> {
  if (!id) {
    state.harnessMessages = [];
    renderThread();
    return;
  }
  await fetchHarnessMessages(id);
  await harnessAgent.sync(id);
  renderHarnessChrome();
  renderThread();
  updateComposerPlaceholder();
  updateSendState();
  setTopbar();
}

let harnessViewScheduled = false;

function scheduleHarnessView(): void {
  if (harnessViewScheduled) return;
  harnessViewScheduled = true;
  const raf = typeof requestAnimationFrame === 'function'
    ? requestAnimationFrame
    : (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 16);
  raf(() => {
    harnessViewScheduled = false;
    if (state.module === 'harness' && state.chatTarget === 'harness') {
      const stream = qs<HTMLElement>('#stream');
      const nearBottom = stream !== null && stream.scrollHeight - stream.scrollTop - stream.clientHeight < 180;
      renderThread();
      updateComposerPlaceholder();
      updateSendState();
      if (nearBottom && stream !== null) stream.scrollTop = stream.scrollHeight;
    } else {
      renderHarnessChrome();
    }
  });
}

function handleHarnessUpdate(sessionId: string): void {
  if (state.harnessSession !== sessionId) return;
  if (state.module === 'harness' && state.chatTarget === 'harness') scheduleHarnessView();
  else renderHarnessChrome();
}

async function handleHarnessTurnClosed(sessionId: string): Promise<void> {
  await loadHarnessSessions(true);
  if (state.harnessSession === sessionId) await fetchHarnessMessages(sessionId);
  renderHarnessSidebar();
  if (state.harnessSession === sessionId) {
    renderHarnessChrome();
    renderThread();
    updateComposerPlaceholder();
    updateSendState();
    setTopbar();
  }
  void refreshHarnessAccount();
}

function fmtShortDateTime(iso?: string): string {
  if (!iso) return '';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return `${date.getMonth() + 1}-${String(date.getDate()).padStart(2, '0')} ${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`;
}

function harnessSelection(): { provider?: string; model?: string } | undefined {
  if (!state.harnessProvider && !state.harnessModel) return undefined;
  return {
    provider: state.harnessProvider || undefined,
    model: state.harnessModel || undefined,
  };
}

function closeHarnessModelMenu(): void {
  state.harnessModelMenuOpen = false;
  state.harnessModelQuery = '';
  const picker = qs<HTMLElement>('#harnessModelPicker');
  const panel = qs<HTMLElement>('#harnessModelPanel');
  const btn = qs<HTMLButtonElement>('#harnessModelBtn');
  const search = qs<HTMLInputElement>('#harnessModelSearch');
  if (panel !== null) panel.hidden = true;
  if (picker !== null) picker.classList.remove('open');
  if (btn !== null) btn.setAttribute('aria-expanded', 'false');
  if (search !== null) search.value = '';
}

function renderHarnessModelMenu(): void {
  const catalog = state.harnessCatalog;
  const providerId = chromeProviderId();
  const modelId = chromeModelId();
  state.harnessModelFocus = resolveModelMenuProvider(catalog, providerId, state.harnessModelFocus);
  const providersEl = qs<HTMLElement>('#harnessProviderList');
  const modelsEl = qs<HTMLElement>('#harnessModelList');
  if (providersEl !== null) {
    providersEl.innerHTML = renderModelProviderList(catalog, providerId, state.harnessModelFocus);
  }
  if (modelsEl !== null) {
    modelsEl.innerHTML = renderModelList(
      catalog, providerId, state.harnessModelFocus, state.harnessModelQuery, modelId, state.modelUsage,
    );
  }
}

function toggleHarnessModelMenu(): void {
  if (state.harnessModelMenuOpen) {
    closeHarnessModelMenu();
    return;
  }
  if (!harnessHasModels(state.harnessCatalog)) {
    switchModule('settings');
    return;
  }
  closeHarnessContext();
  closeHarnessWorkspaceMenu();
  state.harnessModelMenuOpen = true;
  state.harnessModelQuery = '';
  state.harnessModelFocus = resolveModelMenuProvider(state.harnessCatalog, chromeProviderId(), '');
  const search = qs<HTMLInputElement>('#harnessModelSearch');
  if (search !== null) search.value = '';
  renderHarnessModelMenu();
  const picker = qs<HTMLElement>('#harnessModelPicker');
  const panel = qs<HTMLElement>('#harnessModelPanel');
  const btn = qs<HTMLButtonElement>('#harnessModelBtn');
  if (panel !== null) panel.hidden = false;
  if (picker !== null) picker.classList.add('open');
  if (btn !== null) btn.setAttribute('aria-expanded', 'true');
  if (search !== null) search.focus({ preventScroll: true });
}

function closeHarnessContext(): void {
  state.harnessContextPinned = false;
  const panel = qs<HTMLElement>('#harnessContextPanel');
  const btn = qs<HTMLButtonElement>('#harnessContextBtn');
  if (panel !== null) panel.hidden = true;
  if (btn !== null) btn.setAttribute('aria-expanded', 'false');
}

let harnessContextCloseTimer: number | undefined;

function openHarnessContext(pin = false): void {
  if (state.chatTarget !== 'harness') return;
  if (state.harnessModelMenuOpen) closeHarnessModelMenu();
  closeHarnessWorkspaceMenu();
  window.clearTimeout(harnessContextCloseTimer);
  if (pin) state.harnessContextPinned = true;
  const panel = qs<HTMLElement>('#harnessContextPanel');
  const btn = qs<HTMLButtonElement>('#harnessContextBtn');
  if (panel !== null) panel.hidden = false;
  if (btn !== null) btn.setAttribute('aria-expanded', 'true');
}

function scheduleHarnessContextClose(): void {
  if (state.harnessContextPinned) return;
  window.clearTimeout(harnessContextCloseTimer);
  harnessContextCloseTimer = window.setTimeout(() => {
    if (!state.harnessContextPinned) closeHarnessContext();
  }, 140);
}

function toggleHarnessContextPinned(): void {
  const panel = qs<HTMLElement>('#harnessContextPanel');
  if (panel === null) return;
  if (panel.hidden) {
    openHarnessContext(true);
  } else if (!state.harnessContextPinned) {
    state.harnessContextPinned = true;
  } else {
    closeHarnessContext();
  }
}

function renderHarnessContext(): void {
  const wrap = qs<HTMLElement>('#harnessContextWrap');
  const btn = qs<HTMLButtonElement>('#harnessContextBtn');
  const ring = qs<SVGCircleElement>('#harnessContextRing');
  const content = qs<HTMLElement>('#harnessContextContent');
  if (wrap === null || btn === null || content === null) return;
  const sessionId = state.harnessSession;
  const status = sessionId !== '' ? harnessAgent.status(sessionId) : undefined;
  const usage = contextUsage(status);
  const show = state.chatTarget === 'harness' && !state.harnessDraft
    && (state.harnessProvider !== '' || usage.hasUsage || state.harnessAccount !== null);
  wrap.hidden = !show;
  if (!show) return;
  btn.dataset.level = usage.level;
  btn.dataset.metric = 'context';
  const label = usage.hasUsage ? `上下文已用 ${usage.percent}` : '上下文窗口';
  btn.title = label;
  btn.setAttribute('aria-label', label);
  if (ring !== null) {
    ring.setAttribute('stroke-dasharray', CONTEXT_RING_CIRCUMFERENCE.toFixed(2));
    ring.setAttribute('stroke-dashoffset', contextRingDashOffset(usage.ratio).toFixed(2));
  }
  content.innerHTML = renderContextPanelHtml({
    status,
    account: state.harnessAccount,
    accountLoading: state.harnessAccountLoading,
    providerId: state.harnessProvider,
    fmtTime: fmtShortDateTime,
  });
}

function applyHarnessCatalog(catalog: HarnessCatalog): void {
  state.harnessCatalog = catalog;
  const active = catalog.activeProvider || '';
  const model = catalog.activeModel || '';
  const changed = state.harnessProvider !== active || state.harnessModel !== model;
  state.harnessProvider = active;
  state.harnessModel = model;
  if (state.harnessDraft) reconcileDraftModel();
  if (changed) {
    state.harnessAccount = null;
    state.harnessAccountLoading = false;
  }
  renderHarnessDraft();
  updateComposerPlaceholder();
  updateSendState();
  renderHarnessChrome();
  void refreshHarnessAccount();
}

async function changeHarnessModel(provider: string, model: string): Promise<void> {
  if (state.harnessModelSaving || provider === '' || model === '') return;
  const currentProvider = chromeProviderId();
  const currentModel = chromeModelId();
  if (provider === currentProvider && model === currentModel) {
    closeHarnessModelMenu();
    return;
  }
  if (state.harnessDraft) {
    state.draftProvider = provider;
    state.draftModel = model;
    closeHarnessModelMenu();
    renderHarnessChrome();
    void refreshHarnessAccount();
    return;
  }
  state.harnessModelSaving = true;
  closeHarnessModelMenu();
  const res = await apiHarnessSaveConfig({ activeProvider: provider, activeModel: model });
  state.harnessModelSaving = false;
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '切换模型失败');
    renderHarnessChrome();
    return;
  }
  applyHarnessCatalog(res.data.config);
  providerSettings?.applyCatalog(res.data.config);
}

let harnessAccountRequestSeq = 0;

async function refreshHarnessAccount(): Promise<void> {
  const providerId = chromeProviderId() || state.harnessCatalog?.activeProvider || '';
  const seq = ++harnessAccountRequestSeq;
  if (!providerId) {
    state.harnessAccount = null;
    state.harnessAccountLoading = false;
    renderHarnessChrome();
    return;
  }
  state.harnessAccountLoading = true;
  renderHarnessChrome();
  const res = await apiHarnessAccount(providerId);
  if (seq !== harnessAccountRequestSeq || providerId !== chromeProviderId()) return;
  state.harnessAccountLoading = false;
  state.harnessAccount = res.ok && res.data !== undefined ? res.data.account : null;
  renderHarnessChrome();
}

function renderHarnessBalance(): void {
  const el = qs<HTMLElement>('#harnessBalance');
  if (el === null) return;
  const view = state.chatTarget === 'harness' ? accountSummaryView(state.harnessAccount, state.harnessAccountLoading) : null;
  if (view === null || view.text === '') {
    el.hidden = true;
    el.innerHTML = '';
    el.removeAttribute('title');
    el.removeAttribute('data-tone');
    return;
  }
  el.hidden = false;
  el.dataset.tone = view.tone;
  el.title = view.title;
  el.innerHTML = `<i class="cb-dot" aria-hidden="true"></i><span>${esc(view.text)}</span>`;
}

function renderHarnessSpeed(status?: HarnessStatus): void {
  const el = qs<HTMLElement>('#harnessSpeed');
  if (el === null) return;
  if (state.chatTarget === 'harness' && !state.harnessDraft && status !== undefined && status.tokensPerSecond > 0) {
    el.hidden = false;
    el.textContent = `${status.tokensPerSecond.toFixed(1)} tok/s`;
  } else {
    el.hidden = true;
    el.textContent = '';
  }
}

function renderHarnessChrome(): void {
  const statusEl = qs<HTMLElement>('#harnessStatus');
  const approvalEl = qs<HTMLElement>('#harnessApproval');
  if (statusEl === null || approvalEl === null) return;
  const isHarness = state.chatTarget === 'harness';
  const picker = qs<HTMLElement>('#harnessModelPicker');
  if (picker !== null) picker.hidden = !isHarness;
  if (!isHarness) {
    if (state.harnessModelMenuOpen) closeHarnessModelMenu();
    closeHarnessContext();
    const contextWrap = qs<HTMLElement>('#harnessContextWrap');
    if (contextWrap !== null) contextWrap.hidden = true;
    renderHarnessBalance();
    renderHarnessSpeed();
    statusEl.hidden = true;
    statusEl.innerHTML = '';
    approvalEl.hidden = true;
    approvalEl.innerHTML = '';
    return;
  }

  const trigger = modelTriggerView(state.harnessCatalog, chromeProviderId(), chromeModelId());
  const modelBtn = qs<HTMLButtonElement>('#harnessModelBtn');
  const modelLabel = qs<HTMLElement>('#harnessModelLabel');
  if (modelLabel !== null) modelLabel.textContent = trigger.label;
  if (modelBtn !== null) {
    modelBtn.title = trigger.title;
    modelBtn.setAttribute('aria-label', trigger.title);
  }
  if (state.harnessModelMenuOpen) renderHarnessModelMenu();
  renderHarnessContext();
  renderHarnessBalance();

  if (state.harnessDraft) {
    renderHarnessSpeed();
    statusEl.hidden = true;
    statusEl.innerHTML = '';
    approvalEl.hidden = true;
    approvalEl.innerHTML = '';
    return;
  }

  const sessionId = state.harnessSession;
  const status = sessionId !== '' ? harnessAgent.status(sessionId) : undefined;
  renderHarnessSpeed(status);
  const run = sessionId !== '' ? harnessAgent.run(sessionId) : undefined;
  const pending = run?.pendingApproval ?? null;
  const parts: string[] = [];
  if (status?.error) {
    parts.push(`<span class="hs-error">${esc(status.error)}</span>`);
  } else if (status !== undefined && status.notice !== '' && status.notice !== '本轮完成') {
    if (!(pending !== null && status.notice.startsWith('等待审批'))) {
      parts.push(`<span class="hs-notice">${esc(status.notice)}</span>`);
    }
  }
  if (run?.running) parts.push('<button class="hs-cancel" type="button" data-cancel-run="1">取消</button>');
  if (parts.length === 0) {
    statusEl.hidden = true;
    statusEl.innerHTML = '';
  } else {
    statusEl.hidden = false;
    statusEl.innerHTML = parts.join('');
  }

  if (pending === null) {
    approvalEl.hidden = true;
    approvalEl.innerHTML = '';
    return;
  }
  approvalEl.hidden = false;
  const disabled = pending.submitting ? ' disabled' : '';
  const expires = pending.expiresAt ? ` · 截止 ${esc(hhmm(pending.expiresAt))}` : '';
  approvalEl.innerHTML = `
    <div class="ha-body">
      <div class="ha-title">${icon('alert', 14)} 需要审批 · ${esc(pending.tool)}</div>
      <div class="ha-risk">${esc(pending.risk)}${expires}</div>
      ${pending.command ? `<div class="ha-command">${esc(pending.command)}</div>` : ''}
    </div>
    <div class="ha-actions">
      <button class="ha-btn primary" type="button" data-approval-decision="allowed-once"${disabled}>允许一次</button>
      <button class="ha-btn" type="button" data-approval-decision="always"${disabled}>始终允许</button>
      <button class="ha-btn danger" type="button" data-approval-decision="rejected"${disabled}>拒绝</button>
    </div>`;
}

async function submitHarnessApproval(decision: 'allowed-once' | 'rejected' | 'always'): Promise<void> {
  const res = await harnessAgent.approve(state.harnessSession, decision);
  if (!res.ok) toast(res.error ?? '提交审批失败');
  else toast(decision === 'rejected' ? '已拒绝该操作' : decision === 'always' ? '已允许（本会话始终允许）' : '已允许本次');
}

async function cancelHarnessRun(): Promise<void> {
  const res = await harnessAgent.cancel(state.harnessSession);
  if (!res.ok) toast(res.error ?? '取消失败');
  else toast('已请求取消当前运行');
}

function renderHarnessSidebar(): void {
  const box = qs<HTMLElement>('#wsSessionList');
  if (box === null) return;
  if (state.harnessGroups.length === 0) {
    box.innerHTML = '<div class="hs-empty">暂无工作区，点击 + 选择本地文件夹</div>';
    return;
  }
  const onHarness = state.module === 'harness' && state.chatTarget === 'harness';
  const draftOn = onHarness && state.harnessDraft;
  box.innerHTML = state.harnessGroups.map((group) => {
    const key = wsKey(group.workspace);
    const collapsed = Boolean(state.wsCollapsed[key]);
    const activeGroup = key === wsKey(state.harnessWorkspace);
    const draftActive = draftOn && key === wsKey(state.draftWorkspace);
    const wsActive = draftActive || (!draftOn && onHarness && activeGroup);
    const sessionsHtml = collapsed ? '' : (group.sessions.length === 0
      ? '<div class="wss-empty">暂无会话</div>'
      : group.sessions.map((session) => {
          const active = !draftOn && onHarness && activeGroup && session.id === state.harnessSession;
          return `
            <button class="wss-session${active ? ' active' : ''}" type="button" data-ws-session="${esc(session.id)}" title="${esc(session.title)} · ${esc(session.preview)}">
              <span class="wss-session-title">${esc(session.title)}</span>
              <span class="wss-session-time">${esc(hhmm(session.updatedAt))}</span>
            </button>`;
        }).join(''));
    return `
      <div class="wss-group${collapsed ? ' collapsed' : ''}${wsActive ? ' draft-active' : ''}">
        <button class="wss-ws${wsActive ? ' active' : ''}" type="button" data-ws-group="${esc(group.workspace)}" aria-expanded="${!collapsed}" title="${esc(group.workspace)}">
          <span class="wss-chev">${icon(collapsed ? 'chevron-right' : 'chevron-down', 13)}</span>
          ${icon('folder', 16)}
          <span class="wss-ws-name">${esc(group.alias)}</span>
        </button>
        <div class="wss-sessions">${sessionsHtml}</div>
      </div>`;
  }).join('');
}

// ============================================================================
// 左侧栏「工作区」+ 新会话草稿页（ZCode 风格）
// ============================================================================

function draftWorkspaceOptions(): Array<{ path: string; alias: string }> {
  const seen = new Set<string>();
  const out: Array<{ path: string; alias: string }> = [];
  const push = (path: string, alias: string): void => {
    const key = wsKey(path);
    if (key === '' || seen.has(key)) return;
    seen.add(key);
    out.push({ path, alias: alias || harnessWorkspaceAlias(path) || path });
  };
  for (const group of state.harnessGroups) push(group.workspace, group.alias);
  if (state.draftWorkspace) push(state.draftWorkspace, harnessWorkspaceAlias(state.draftWorkspace));
  return out;
}

function closeHarnessWorkspaceMenu(): void {
  state.harnessWorkspaceMenuOpen = false;
  state.harnessWorkspaceQuery = '';
  const pop = qs<HTMLElement>('#harnessWorkspacePop');
  const chip = qs<HTMLButtonElement>('#harnessWorkspaceChip');
  const search = qs<HTMLInputElement>('#harnessWorkspaceSearch');
  const wrap = qs<HTMLElement>('#harnessWorkspaceWrap');
  const manual = qs<HTMLElement>('#harnessWorkspaceManual');
  const pathInput = qs<HTMLInputElement>('#harnessWorkspacePathInput');
  if (pop !== null) pop.hidden = true;
  if (chip !== null) chip.setAttribute('aria-expanded', 'false');
  if (search !== null) search.value = '';
  if (wrap !== null) wrap.classList.remove('open');
  if (manual !== null) manual.hidden = true;
  if (pathInput !== null) pathInput.value = '';
}

function renderHarnessWorkspaceMenu(): void {
  const list = qs<HTMLElement>('#harnessWorkspaceList');
  if (list === null) return;
  list.innerHTML = renderWorkspacePickerList(
    draftWorkspaceOptions(), state.draftWorkspace, state.harnessWorkspaceQuery,
  );
}

function toggleHarnessWorkspaceMenu(force?: boolean): void {
  const open = force !== undefined ? force : !state.harnessWorkspaceMenuOpen;
  if (!open) {
    closeHarnessWorkspaceMenu();
    return;
  }
  if (state.harnessModelMenuOpen) closeHarnessModelMenu();
  closeHarnessContext();
  state.harnessWorkspaceMenuOpen = true;
  state.harnessWorkspaceQuery = '';
  renderHarnessWorkspaceMenu();
  const pop = qs<HTMLElement>('#harnessWorkspacePop');
  const chip = qs<HTMLButtonElement>('#harnessWorkspaceChip');
  const wrap = qs<HTMLElement>('#harnessWorkspaceWrap');
  const search = qs<HTMLInputElement>('#harnessWorkspaceSearch');
  if (pop !== null) pop.hidden = false;
  if (chip !== null) chip.setAttribute('aria-expanded', 'true');
  if (wrap !== null) wrap.classList.add('open');
  if (search !== null) {
    search.value = '';
    search.focus({ preventScroll: true });
  }
}

async function chooseDraftWorkspace(path: string): Promise<boolean> {
  const changed = wsKey(fileTree.getWorkspace()) !== wsKey(path);
  if (changed && !filePane.confirmDiscard()) return false;
  state.draftWorkspace = path;
  if (changed) {
    filePane.resetForWorkspace();
    await fileTree.setWorkspace(path, harnessWorkspaceAlias(path));
  }
  closeHarnessWorkspaceMenu();
  closeWsMenu();
  renderHarnessDraft();
  renderHarnessSidebar();
  renderWsHeader();
  renderWsMenu();
  return true;
}

async function activateHarnessWorkspace(path: string): Promise<boolean> {
  const changed = wsKey(fileTree.getWorkspace()) !== wsKey(path);
  if (changed && !filePane.confirmDiscard()) return false;
  state.harnessWorkspace = path;
  state.wsCollapsed[wsKey(path)] = false;
  if (changed) {
    filePane.resetForWorkspace();
    await fileTree.setWorkspace(path, harnessWorkspaceAlias(path));
  }
  renderHarnessSidebar();
  renderWsHeader();
  renderWsMenu();
  return true;
}

async function selectHarnessWorkspace(path: string): Promise<void> {
  closeWsMenu();
  closeHarnessModelMenu();
  closeHarnessWorkspaceMenu();
  const ok = await activateHarnessWorkspace(path);
  if (!ok) return;
  const list = harnessSessionsForWorkspace(path);
  state.harnessSession = list[0]?.id ?? '';
  state.harnessDraft = false;
  state.draftSending = false;
  if (state.harnessSession === '') {
    await enterHarnessDraft();
    return;
  }
  await openMessagePage('harness');
}

async function addAndSelectHarnessWorkspace(rawPath: string): Promise<void> {
  const trimmed = rawPath.trim();
  if (trimmed === '') {
    toast('请输入本地文件夹路径');
    return;
  }
  const res = await apiHarnessAddWorkspace(trimmed);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '添加工作区失败');
    return;
  }
  const key = wsKey(trimmed);
  const match = (res.data.items ?? []).find((item) => wsKey(item.path) === key);
  const chosen = match?.path ?? res.data.active ?? trimmed;
  await loadHarnessSessions(true, true);
  if (state.harnessDraft) {
    await chooseDraftWorkspace(chosen);
    const input = qs<HTMLTextAreaElement>('#composerInput');
    if (input !== null) input.focus();
    return;
  }
  await selectHarnessWorkspace(chosen);
}

function showHarnessWorkspaceManual(): void {
  const manual = qs<HTMLElement>('#harnessWorkspaceManual');
  if (manual === null) return;
  manual.hidden = false;
  const input = qs<HTMLInputElement>('#harnessWorkspacePathInput');
  if (input !== null) input.focus();
}

async function pickHarnessWorkspace(): Promise<void> {
  const res = await apiHarnessPickWorkspace();
  if (res.ok && res.data !== undefined) {
    const path = res.data.path ?? '';
    if (path === '') return;
    await addAndSelectHarnessWorkspace(path);
    return;
  }
  // 浏览器调试 / 选择器不可用时，退回手动输入绝对路径（仍写入 Harness 独立注册表）。
  showHarnessWorkspaceManual();
  toast(res.error ?? '当前环境不支持系统文件夹选择，请手动输入路径');
}

function renderHarnessDraft(): void {
  const view = qs<HTMLElement>('#view-harness');
  const hero = qs<HTMLElement>('#harnessDraftHero');
  const isDraft = state.module === 'harness' && state.chatTarget === 'harness' && state.harnessDraft;
  if (view !== null) view.classList.toggle('draft', isDraft);
  if (hero !== null) hero.hidden = !isDraft;
  const wrap = qs<HTMLElement>('#harnessWorkspaceWrap');
  if (wrap !== null) wrap.hidden = !isDraft;
  const routeBtn = qs<HTMLElement>('#routeBtn');
  if (routeBtn !== null) routeBtn.hidden = isDraft;
  if (!isDraft) {
    closeHarnessWorkspaceMenu();
    return;
  }
  const alias = state.draftWorkspace ? draftWorkspaceAlias() : '';
  const greeting = qs<HTMLElement>('#draftGreeting');
  if (greeting !== null) greeting.textContent = draftGreeting(new Date().getHours());
  const sub = qs<HTMLElement>('#draftSub');
  if (sub !== null) {
    sub.textContent = alias
      ? `在 ${alias} 工作区开始新的 Harness 会话`
      : '选择工作区，开始新的 Harness 会话';
  }
  const label = qs<HTMLElement>('#harnessWorkspaceLabel');
  if (label !== null) label.textContent = alias || '选择工作区';
  const chip = qs<HTMLButtonElement>('#harnessWorkspaceChip');
  if (chip !== null) {
    chip.title = state.draftWorkspace ? `${alias} · ${state.draftWorkspace}` : '选择本地文件夹作为工作区';
  }
  if (state.harnessWorkspaceMenuOpen) renderHarnessWorkspaceMenu();
}

async function enterHarnessDraft(): Promise<void> {
  state.module = 'harness';
  state.chatTarget = 'harness';
  state.harnessDraft = true;
  state.harnessSession = '';
  state.harnessMessages = [];
  state.draftSending = false;
  closeHarnessModelMenu();
  closeHarnessWorkspaceMenu();
  closeHarnessContext();
  const options = draftWorkspaceOptions();
  state.draftWorkspace = state.harnessWorkspace || options[0]?.path || '';
  const preferred = preferredModelSelection(state.harnessCatalog, state.modelUsage);
  if (preferred !== null) {
    state.draftProvider = preferred.provider;
    state.draftModel = preferred.model;
  } else {
    state.draftProvider = state.harnessProvider;
    state.draftModel = state.harnessModel;
  }
  const input = qs<HTMLTextAreaElement>('#composerInput');
  if (input !== null) {
    input.value = '';
    autoGrow(input);
  }
  syncView();
  await syncTreeWorkspace();
  renderHarnessDraft();
  renderThread();
  updateTargetChip();
  updateComposerPlaceholder();
  updateSendState();
  renderHarnessChrome();
  void refreshHarnessAccount();
  if (input !== null) input.focus();
}

async function sendDraftMessage(raw: string): Promise<void> {
  if (state.draftSending) return;
  let workspace = state.draftWorkspace;
  if (workspace === '') {
    toast('请先选择工作区：点击左下角「选择工作区」挑选本地文件夹');
    if (!state.harnessWorkspaceMenuOpen) toggleHarnessWorkspaceMenu(true);
    return;
  }
  const provider = state.draftProvider;
  const model = state.draftModel;
  if (provider === '' || model === '' || !modelSelectionAvailable(state.harnessCatalog, provider, model)) {
    toast('请先在设置中配置并选择模型');
    openSettingsModal('provider');
    return;
  }
  state.draftSending = true;
  updateSendState();
  try {
    if (provider !== state.harnessProvider || model !== state.harnessModel) {
      const saved = await apiHarnessSaveConfig({ activeProvider: provider, activeModel: model });
      if (!saved.ok || saved.data === undefined) {
        toast(saved.error ?? '保存模型选择失败');
        return;
      }
      applyHarnessCatalog(saved.data.config);
      providerSettings?.applyCatalog(saved.data.config);
      state.draftProvider = provider;
      state.draftModel = model;
    }
    if (wsKey(workspace) !== wsKey(state.harnessWorkspace) || wsKey(workspace) !== wsKey(fileTree.getWorkspace())) {
      const switched = await activateHarnessWorkspace(workspace);
      if (!switched) return;
    }
    const res = await apiCreateHarnessSession(workspace);
    if (!res.ok || res.data === undefined) {
      toast(res.error ?? '创建会话失败');
      return;
    }
    const detail = res.data.session;
    harnessAgent.initSession(detail.id);
    state.harnessWorkspace = detail.workspace || workspace;
    state.wsCollapsed[wsKey(state.harnessWorkspace)] = false;
    await loadHarnessSessions(false);
    state.harnessDraft = false;
    state.draftSending = false;
    state.harnessSession = detail.id;
    state.harnessMessages = detail.messages ?? [];
    renderHarnessDraft();
    renderHarnessSidebar();
    renderThread();
    updateTargetChip();
    updateComposerPlaceholder();
    updateSendState();
    renderHarnessChrome();
    const input = qs<HTMLTextAreaElement>('#composerInput');
    if (input !== null) {
      input.value = '';
      autoGrow(input);
    }
    updateSendState();
    const started = await harnessAgent.startRun(detail.id, state.harnessWorkspace, raw, { provider, model });
    if (!started.ok) {
      if (input !== null) {
        input.value = raw;
        autoGrow(input);
      }
      updateSendState();
      toast(started.error ?? '启动运行失败');
      return;
    }
    recordModelUsage(provider, model);
    updateComposerPlaceholder();
    renderHarnessChrome();
    renderThread();
  } finally {
    if (state.harnessDraft) {
      state.draftSending = false;
      updateSendState();
    }
  }
}

async function openMessagePage(target: ChatTarget): Promise<void> {
  const wasDraft = state.harnessDraft;
  state.module = 'harness';
  state.chatTarget = target;
  state.target = isAgent(target) ? target : 'workbuddy';
  state.harnessDraft = false;
  if (target === 'harness') {
    if (state.harnessSession === '' || findHarnessSessionSummary(state.harnessSession) === null) {
      state.harnessSession = harnessSessionsForWorkspace()[0]?.id ?? '';
    }
    if (state.harnessSession === '') {
      await enterHarnessDraft();
      return;
    }
  }
  syncView();
  renderHarnessDraft();
  await syncTreeWorkspace();
  updateTargetChip();
  updateComposerPlaceholder();
  const stream = qs<HTMLElement>('#stream');
  if (target === 'harness') {
    renderThread();
    if (state.harnessSession) await loadHarnessMessages(state.harnessSession);
    else renderThread();
    if (wasDraft) void refreshHarnessAccount();
  } else {
    renderThread();
    const key = target === 'group' ? 'all' : target;
    await loadExternalMessages(key);
    markSeenAgents(target === 'group' ? AGENTS : [target]);
    renderFriends();
    renderThread();
  }
  closeWsMenu();
  if (stream !== null) stream.scrollTop = 0;
  highlightMinimap();
  setTopbar();
}

async function selectHarnessSession(id: string): Promise<void> {
  const summary = findHarnessSessionSummary(id);
  if (summary === null) return;
  closeHarnessModelMenu();
  closeHarnessWorkspaceMenu();
  closeWsMenu();
  if (wsKey(summary.workspace) !== wsKey(state.harnessWorkspace)) {
    const ok = await activateHarnessWorkspace(summary.workspace);
    if (!ok) return;
  }
  state.harnessSession = id;
  state.harnessDraft = false;
  state.draftSending = false;
  await openMessagePage('harness');
}

async function newHarnessSession(): Promise<void> {
  await enterHarnessDraft();
}

// ============================================================================
// 消息流渲染 / 发送 / 推荐
// ============================================================================

function renderThread(): void {
  const stream = qs<HTMLElement>('#stream');
  const minimap = qs<HTMLElement>('#minimap');
  if (stream === null || minimap === null) return;
  const target = state.chatTarget;
  let messages: Message[] = [];
  let conflicts: Conflict[] = [];
  let skipped: Skipped[] = [];
  let runningAgents: string[] = [];
  if (target === 'harness') {
    const run = harnessAgent.run(state.harnessSession);
    messages = harnessAgent.displayMessages(state.harnessSession, state.harnessMessages);
    runningAgents = run?.running ? ['harness'] : [];
  } else {
    const key = target === 'group' ? 'all' : target;
    const cache = state.cache[key];
    messages = cache?.messages ?? [];
    conflicts = target === 'group' ? cache?.conflicts ?? [] : [];
    skipped = cache?.skipped ?? [];
    const activity = cache?.activity ?? [];
    runningAgents = activity.filter((item) => item.running).map((item) => item.agent);
  }
  const result = renderThreadHtml({
    target,
    messages,
    conflicts,
    runningAgents,
    skipped,
    routeCards: state.routeCards[target] ?? [],
    collapsedProcess: state.collapsedProcess,
    workspaceAlias: isHarnessContext() ? harnessWorkspaceAlias(state.harnessWorkspace) : workspaceAlias(),
  });
  stream.innerHTML = result.html;
  minimap.innerHTML = result.dots
    .map((dot) => `<button class="mm-dot" type="button" data-jump="${dot.id}" title="${esc(dot.title)}" aria-label="${esc(dot.title)}"></button>`)
    .join('');
  renderHarnessChrome();
}

function highlightMinimap(): void {
  const stream = qs<HTMLElement>('#stream');
  const minimap = qs<HTMLElement>('#minimap');
  if (stream === null || minimap === null) return;
  const dots = qsa<HTMLElement>('.mm-dot', minimap);
  if (dots.length === 0) return;
  const streamTop = stream.getBoundingClientRect().top;
  let current = '';
  for (const element of qsa<HTMLElement>('.msg.user', stream)) {
    if (element.getBoundingClientRect().top - streamTop <= 140) current = element.id;
  }
  dots.forEach((dot) => dot.classList.toggle('on', dot.dataset.jump === current));
}

function updateTargetChip(): void {
  const chip = qs<HTMLElement>('#targetChip');
  if (chip === null) return;
  if (state.chatTarget === 'harness') {
    chip.hidden = true;
    chip.innerHTML = '';
    return;
  }
  chip.hidden = false;
  chip.classList.remove('static');
  chip.innerHTML = `${icon('message', 14)}<span>@${esc(state.target)}</span>`;
  chip.title = `当前发送对象：${state.target}（也可在输入框用 @dsh / @datalens 前缀指定）`;
}

function updateComposerPlaceholder(): void {
  const input = qs<HTMLTextAreaElement>('#composerInput');
  if (input === null) return;
  if (state.chatTarget === 'harness') {
    if (state.harnessDraft) {
      input.placeholder = '向 Baton 提问，开始新的 Harness 会话';
    } else {
      input.placeholder = harnessAgent.isRunning(state.harnessSession)
        ? '输入将加入队列'
        : '给本地 Harness 发消息';
    }
  } else if (state.chatTarget === 'group') {
    input.placeholder = '发到群聊';
  } else {
    input.placeholder = `给 ${state.chatTarget} 发消息`;
  }
}

function updateSendState(): void {
  const input = qs<HTMLTextAreaElement>('#composerInput');
  const send = qs<HTMLButtonElement>('#sendBtn');
  const hint = qs<HTMLElement>('#cpHint');
  if (input === null || send === null) return;
  const has = input.value.trim().length > 0;
  if (state.chatTarget === 'harness') {
    if (state.harnessDraft) {
      send.disabled = !has || state.draftSending;
      send.title = state.draftSending ? '正在创建会话…' : '发送并创建会话';
      send.setAttribute('aria-label', send.title);
    } else {
      const running = harnessAgent.isRunning(state.harnessSession);
      send.disabled = !has;
      send.title = running ? '加入队列（当前轮结束后处理）' : '发送到 Harness';
      send.setAttribute('aria-label', running ? '加入队列' : '发送到 Harness');
    }
    if (hint !== null) {
      hint.hidden = true;
      hint.textContent = '';
    }
    return;
  }
  send.disabled = !has;
  send.title = '复制到剪贴板';
  send.setAttribute('aria-label', '复制到剪贴板');
  if (hint !== null) {
    hint.hidden = false;
    hint.textContent = has ? 'Enter 复制到剪贴板' : 'Enter 复制';
  }
}

function resolveTarget(raw: string): { agent: Agent; text: string } | null {
  const hit = /^@(\w+)\s+/u.exec(raw);
  if (hit !== null) {
    const name = hit[1] ?? '';
    if (!isAgent(name)) return null;
    return { agent: name, text: raw.slice(hit[0].length).trim() };
  }
  return { agent: state.target, text: raw };
}

async function sendMessage(): Promise<void> {
  const input = qs<HTMLTextAreaElement>('#composerInput');
  if (input === null) return;
  const raw = input.value.trim();
  if (raw.length === 0) return;

  if (state.chatTarget === 'harness') {
    if (state.harnessDraft) {
      await sendDraftMessage(raw);
      return;
    }
    const sessionId = state.harnessSession;
    if (sessionId === '') {
      await enterHarnessDraft();
      await sendDraftMessage(raw);
      return;
    }
    if (harnessAgent.isRunning(sessionId)) {
      const res = await harnessAgent.queueInput(sessionId, raw, 'followup');
      if (!res.ok) {
        toast(res.error ?? '加入队列失败');
        return;
      }
      input.value = '';
      autoGrow(input);
      updateSendState();
      updateComposerPlaceholder();
      toast('已加入队列，将在当前轮次结束后处理');
      return;
    }
    const started = await harnessAgent.startRun(
      sessionId, harnessWorkspaceForSession(sessionId), raw, harnessSelection(),
    );
    if (!started.ok) {
      toast(started.error ?? '启动运行失败');
      return;
    }
    recordModelUsage(state.harnessProvider, state.harnessModel);
    input.value = '';
    autoGrow(input);
    updateSendState();
    updateComposerPlaceholder();
    renderHarnessChrome();
    renderThread();
    return;
  }

  const resolved = resolveTarget(raw);
  if (resolved === null) {
    toast('只能 @workbuddy / @dsh / @datalens');
    return;
  }
  const copied = await copyText(resolved.text);
  input.value = '';
  autoGrow(input);
  updateSendState();
  const verb = copied ? '已复制' : '剪贴板不可用（预览态模拟）';
  toast(`${verb} ${resolved.text.length} 字 · 双击左侧消息传递里的 ${resolved.agent} 头像切窗口，再按 Ctrl+V`);
}

async function showComposerRoute(): Promise<void> {
  const input = qs<HTMLTextAreaElement>('#composerInput');
  const task = input?.value.trim() || '把服务拉起来，前后端同源';
  const res = await apiRoute(currentTreeWorkspace(), task);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '推荐失败');
    return;
  }
  const key = state.chatTarget;
  const list = state.routeCards[key] ?? [];
  list.push(res.data);
  state.routeCards[key] = list;
  renderThread();
  const stream = qs<HTMLElement>('#stream');
  if (stream !== null) stream.scrollTo({ top: stream.scrollHeight, behavior: 'smooth' });
  toast('已按当前输入给出推荐');
}

// ============================================================================
// 本软件 Harness 与外部工作区共享的「工作区切换」与工作区数据
// ============================================================================

async function loadExternalData(): Promise<void> {
  resetExternalData();
  renderWorkspacesPage();
  await Promise.all(AGENTS.map(async (agent) => {
    const res = await apiExternalWorkspaces(agent, '');
    if (res.ok && res.data !== undefined) {
      state.externalData[agent] = { loading: false, error: '', groups: res.data.groups ?? [] };
    } else {
      state.externalData[agent] = { loading: false, error: res.error ?? '加载失败', groups: [] };
    }
    renderWorkspacesPage();
  }));
  if (state.module === 'workspaces') renderWorkspacesPage();
}

interface SwitchWorkspaceOptions {
  silentNotice?: boolean;
  refreshPage?: boolean;
}

// 外部工作区切换：只影响外部工具观察/消息页，不修改 Baton Harness 工作区或会话。
async function switchWorkspace(path: string, options: SwitchWorkspaceOptions = {}): Promise<boolean> {
  const changed = wsKey(path) !== wsKey(state.activeWs);
  if (!changed) return true;
  if (!filePane.confirmDiscard()) return false;
  const res = await apiSetActive(path);
  if (!res.ok) {
    toast(res.error ?? '切换工作区失败');
    return false;
  }
  state.activeWs = res.data?.active ?? path;
  filePane.resetForWorkspace();
  state.cache = {};
  state.routeCards = {};
  state.routeResult = null;
  resetFriendsState();
  renderWsHeader();
  renderWsMenu();
  if (!isHarnessContext()) {
    await fileTree.setWorkspace(state.activeWs, workspaceAlias());
  }
  await Promise.all([loadExternalData(), refreshOverview()]);
  if (options.refreshPage !== false) {
    if (state.module === 'harness' && state.chatTarget !== 'harness') {
      await openMessagePage(state.chatTarget);
    } else if (state.module === 'workspaces') {
      renderWorkspacesPage();
    } else if (state.module === 'route') {
      renderRouteResult();
      await loadRouteBacktest();
    }
  }
  setTopbar();
  if (options.silentNotice !== true) toast(`已切换到 ${workspaceAlias() || state.activeWs}`);
  return true;
}

async function afterWorkspaceListMutation(payload: WorkspacesResponse, notice?: string): Promise<void> {
  const previousActive = state.activeWs;
  state.workspaces = payload.items ?? [];
  state.candidates = payload.candidates ?? [];
  state.activeWs = payload.active ?? (state.workspaces[0]?.path ?? '');
  const activeChanged = wsKey(previousActive) !== wsKey(state.activeWs) || previousActive === '';
  renderWsHeader();
  renderWsMenu();
  if (activeChanged) {
    filePane.resetForWorkspace();
    state.cache = {};
    state.routeCards = {};
    state.routeResult = null;
    resetFriendsState();
    if (!isHarnessContext()) await fileTree.setWorkspace(state.activeWs, workspaceAlias());
  }
  await Promise.all([loadExternalData(), refreshOverview()]);
  if (state.module === 'harness' && state.chatTarget !== 'harness') {
    await openMessagePage(state.chatTarget);
  } else if (state.module === 'workspaces') {
    renderWorkspacesPage();
  } else if (state.module === 'route') {
    renderRouteResult();
    await loadRouteBacktest();
  }
  setTopbar();
  if (notice !== undefined) toast(notice);
}

async function addWorkspaceFromInput(): Promise<void> {
  const input = qs<HTMLInputElement>('#wsPathInput');
  if (input === null) return;
  const raw = input.value.trim();
  if (raw.length === 0) {
    toast('请输入目录绝对路径');
    input.focus();
    return;
  }
  const res = await apiAddWorkspace(raw);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '纳管失败');
    return;
  }
  input.value = '';
  const active = state.workspaces.find((item) => wsKey(item.path) === wsKey(res.data?.active ?? ''))?.alias;
  await afterWorkspaceListMutation(res.data, `已纳管 ${workspaceAlias(res.data?.active ?? '') || active || raw}`);
}

async function adoptWorkspace(path: string): Promise<void> {
  const res = await apiAddWorkspace(path);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '纳管失败');
    return;
  }
  await afterWorkspaceListMutation(res.data, `已纳管 ${workspaceAlias(res.data.active ?? path) || path}`);
}

async function removeWorkspace(path: string): Promise<void> {
  const res = await apiRemoveWorkspace(path);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '移除失败');
    return;
  }
  await afterWorkspaceListMutation(res.data, '已移除工作区');
}

async function loadInitialWorkspaces(): Promise<void> {
  const res = await apiWorkspaces();
  if (res.ok && res.data !== undefined) {
    state.workspaces = res.data.items ?? [];
    state.candidates = res.data.candidates ?? [];
    state.activeWs = res.data.active ?? (state.workspaces[0]?.path ?? '');
  } else {
    state.workspaces = [];
    state.candidates = [];
    state.activeWs = '';
    toast(res.error ?? '加载工作区失败');
  }
  renderWsHeader();
  renderWsMenu();
}

// ============================================================================
// 外部工作区页面
// ============================================================================

function renderWorkspacesPage(): void {
  const box = qs<HTMLElement>('#extWorkspaceList');
  if (box === null) return;
  box.innerHTML = AGENTS.map((agent) => {
    const data = state.externalData[agent];
    const entries = data.groups ?? [];
    const totalSessions = entries.reduce((sum, group) => sum + (group.sessions?.length ?? 0), 0);
    let body = '';
    if (data.loading) body = '<div class="ext-empty">加载中…</div>';
    else if (data.error) body = `<div class="ext-empty">${esc(data.error)}</div>`;
    else if (entries.length === 0) body = '<div class="ext-empty">该 Harness 暂无外部工作区记录</div>';
    else {
      body = entries.map((group) => {
        const key = `${agent}|${wsKey(group.workspace)}`;
        const collapsed = Boolean(state.extCollapsed[key]);
        const sessions = group.sessions ?? [];
        const sessionsHtml = collapsed ? '' : (sessions.length === 0
          ? '<div class="ext-empty ext-empty-session">该工作区下暂无会话文件</div>'
          : sessions.map((session) => `
            <div class="wss-session ext-session">
              <span class="wss-session-title">${esc(session.title)}</span>
              <span class="wss-session-time">${esc(hhmm(session.updatedAt))}</span>
            </div>`).join(''));
        let actions = '';
        if (group.active) {
          actions = '<span class="pill accent-pill">当前</span>';
        } else if (group.registered) {
          actions = `<button class="btn-soft btn-xs" type="button" data-ws-set="${esc(group.workspace)}">切换</button>
            <button class="icon-btn icon-btn-sm" type="button" data-ws-remove="${esc(group.workspace)}" title="移除纳管" aria-label="移除 ${esc(group.alias)}">${icon('x', 14)}</button>`;
        } else {
          actions = `<button class="btn-soft btn-xs" type="button" data-ws-adopt="${esc(group.workspace)}">纳管</button>`;
        }
        return `
          <div class="ext-folder${collapsed ? ' collapsed' : ''}${group.active ? ' active' : ''}">
            <div class="ext-ws-row">
              <button class="ext-toggle" type="button" data-ext-group="${esc(key)}" aria-expanded="${!collapsed}" title="展开/折叠 ${esc(group.alias)} 的会话">
                <span class="wss-chev">${icon(collapsed ? 'chevron-right' : 'chevron-down', 13)}</span>
                ${icon('folder', 16)}
                <span class="ext-ws-name">${esc(group.alias)}</span>
              </button>
              <code class="ext-ws-path">${esc(group.workspace)}</code>
              ${group.registered ? '' : '<span class="pill muted-pill">未纳管</span>'}
              <span class="ext-count">${sessions.length} 个会话</span>
              <span class="ext-actions">${actions}</span>
            </div>
            ${collapsed ? '' : `<div class="wss-sessions ext-sessions">${sessionsHtml}</div>`}
          </div>`;
      }).join('');
    }
    return `
      <section class="ext-harness" data-harness="${agent}">
        <div class="ext-harness-head" style="--agent-color:${AGENT_COLORS[agent] ?? '#aaa'}">
          <span class="ext-harness-dot"></span>
          <h2>${esc(HARNESS_LABEL[agent] ?? agent)}</h2>
          <span class="muted small">${entries.length} 个工作区 · ${totalSessions} 个会话</span>
        </div>
        <div class="ext-harness-body card">${body}</div>
      </section>`;
  }).join('');
}

// ============================================================================
// 路由推荐页面
// ============================================================================

function renderRouteResult(): void {
  const wrap = qs<HTMLElement>('#routeResult');
  if (wrap === null) return;
  const result = state.routeResult;
  if (result === null) {
    wrap.innerHTML = '';
    return;
  }
  const recommendation = result.recommendation;
  const scores = result.scores ?? [];
  wrap.innerHTML = `
    <div class="card route-result">
      <div class="rr-head">
        <span class="pill accent-pill">推荐</span>
        <h2>${recommendation ? esc(recommendation) : '数据不足'}</h2>
        ${recommendation && scores.length > 0 ? `<span class="muted">${Math.round((scores[0]?.score ?? 0) * 100)} 分</span>` : ''}
      </div>
      <div class="score-list">
        ${scores.map((score) => {
          const value = Math.max(0, Math.min(100, Math.round(score.score * 100)));
          const color = AGENT_COLORS[score.agent] ?? '#ccc';
          return `
            <div class="score-item" style="--agent-color:${color}">
              <div class="score-top">
                <span class="agent-chip" style="--agent-color:${color}">${esc(score.agent)}</span>
                <b>${value}</b>
              </div>
              <div class="bar"><i style="width:${value}%"></i></div>
              <ul>${(score.reasons ?? []).map((reason) => `<li>${esc(reason)}</li>`).join('')}</ul>
            </div>`;
        }).join('')}
      </div>
      ${(result.skipped ?? []).length > 0 ? `<div class="route-note">跳过：${result.skipped.map((item) => `${esc(item.agent)} · ${esc(item.reason)}`).join('；')}</div>` : ''}
      ${result.note ? `<div class="route-note">${esc(result.note)}</div>` : ''}
      <div class="route-note">任务：${esc(result.task)}</div>
    </div>`;
}

function renderRouteBacktest(): void {
  const wrap = qs<HTMLElement>('#routeBacktest');
  if (wrap === null) return;
  const backtest = state.routeBacktest;
  if (backtest === null) {
    wrap.innerHTML = '<div class="card backtest-card"><div class="card-head"><h3>回测</h3></div><p class="muted small" style="margin:0">加载中…</p></div>';
    return;
  }
  if (!backtest.evaluable) {
    const agents = (backtest.agents ?? []).map((agent) => esc(agent)).join('、');
    wrap.innerHTML = `
      <div class="card backtest-card">
        <div class="card-head"><h3>回测</h3><span class="pill muted-pill">不可评估</span></div>
        <p class="muted small" style="margin:0 0 6px">${esc(backtest.reason ?? '候选工具不足，无法评估区分度')}</p>
        ${agents ? `<p class="muted small" style="margin:0">具备历史数据的工具：${agents}</p>` : ''}
      </div>`;
    return;
  }
  const overall = Math.round((backtest.overall ?? 0) * 100);
  const rows = (backtest.perAgent ?? []).map((item) => `
    <div class="muted small" style="display:flex;justify-content:space-between;padding:2px 0">
      <span>${esc(item.agent)}</span><span>${Math.round(item.rate * 100)}%（${item.matched}/${item.total}）</span>
    </div>`).join('');
  wrap.innerHTML = `
    <div class="card backtest-card">
      <div class="card-head"><h3>回测</h3><span class="pill muted-pill">样本内</span></div>
      <div class="stat-row">
        <div class="stat"><b>${overall}%</b><span>总体命中率</span></div>
        <div class="stat"><b>${backtest.sample ?? 0}</b><span>样本任务</span></div>
      </div>
      ${rows}
      ${backtest.note ? `<p class="muted small" style="margin:8px 0 0">${esc(backtest.note)}</p>` : ''}
    </div>`;
}

async function loadRouteBacktest(): Promise<void> {
  const res = await apiRouteBacktest(state.activeWs);
  if (res.ok && res.data !== undefined) {
    state.routeBacktest = res.data;
  } else {
    state.routeBacktest = { ok: false, evaluable: false, reason: res.error ?? '回测加载失败' };
  }
  renderRouteBacktest();
}

async function loadRoutePage(): Promise<void> {
  state.routeBacktest = null;
  renderRouteBacktest();
  renderRouteResult();
  await loadRouteBacktest();
}

async function runRouteQuery(): Promise<void> {
  const input = qs<HTMLTextAreaElement>('#routeTask');
  if (input === null) return;
  const task = input.value.trim();
  if (task.length === 0) {
    toast('请输入任务描述');
    input.focus();
    return;
  }
  const res = await apiRoute(state.activeWs, task);
  if (!res.ok || res.data === undefined) {
    toast(res.error ?? '推荐失败');
    return;
  }
  state.routeResult = res.data;
  renderRouteResult();
}

// ============================================================================
// 模块切换 / 刷新 / 轮询
// ============================================================================

function switchModule(id: ModuleId): void {
  closeWsMenu();
  if (id === 'settings') {
    openSettingsModal('provider');
    return;
  }
  if (id === 'harness') {
    void openMessagePage('harness');
    return;
  }
  state.module = id;
  syncView();
  void syncTreeWorkspace();
  if (id === 'route') void loadRoutePage();
  else if (id === 'workspaces') renderWorkspacesPage();
}

async function refreshAll(): Promise<void> {
  await loadInitialWorkspaces();
  await Promise.all([loadHarnessSessions(true), loadExternalData(), refreshOverview()]);
  await syncTreeWorkspace();
  if (state.module === 'harness' && state.chatTarget === 'harness') {
    if (state.harnessSession) await loadHarnessMessages(state.harnessSession);
    else renderThread();
  } else if (state.module === 'harness') {
    const key = state.chatTarget === 'group' ? 'all' : state.chatTarget;
    await loadExternalMessages(key);
    renderThread();
  } else if (state.module === 'route') {
    await loadRouteBacktest();
  } else if (state.module === 'workspaces') {
    renderWorkspacesPage();
  }
  setTopbar();
}

let polling = false;

async function pollTick(): Promise<void> {
  if (polling || document.visibilityState !== 'visible') return;
  polling = true;
  try {
    if (state.module === 'harness' && state.chatTarget !== 'harness') {
      const key = state.chatTarget === 'group' ? 'all' : state.chatTarget;
      await loadExternalMessages(key, true);
      if (state.chatTarget === 'group') {
        markSeenAgents(AGENTS);
        renderFriends();
      }
    } else if (state.module === 'harness') {
      await refreshOverview();
    }
  } finally {
    polling = false;
  }
}

// ============================================================================
// 事件绑定
// ============================================================================

let filePane: ReturnType<typeof createFilePane>;
let fileTree: ReturnType<typeof createFileTree>;

function wireEvents(): void {
  byId<HTMLElement>('collapseBtn').addEventListener('click', () => setCollapsed(true));
  byId<HTMLElement>('expandBtn').addEventListener('click', () => setCollapsed(false));

  // 工作区卡片下拉
  byId<HTMLElement>('wsBtn').addEventListener('click', (event) => {
    event.stopPropagation();
    toggleWsMenu();
  });
  byId<HTMLElement>('wsMenu').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const harnessContext = isHarnessContext();
    const option = target.closest<HTMLElement>('[data-ws-set]');
    if (option !== null) {
      const path = option.dataset.wsSet ?? '';
      closeWsMenu();
      if (!path) return;
      if (harnessContext) {
        if (state.harnessDraft) {
          void chooseDraftWorkspace(path);
          return;
        }
        void selectHarnessWorkspace(path);
        return;
      }
      void switchWorkspace(path);
      return;
    }
    if (target.closest('.ws-menu-manage') !== null) {
      closeWsMenu();
      if (harnessContext) {
        void pickHarnessWorkspace();
        return;
      }
      switchModule('workspaces');
    }
  });
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null || target.closest('#wsWrap') === null) closeWsMenu();
  });

  // 功能模块导航（含底部设置）
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const nav = target.closest<HTMLElement>('[data-module]');
    if (nav !== null) {
      const id = nav.dataset.module as ModuleId | undefined;
      if (id === 'harness' || id === 'route' || id === 'workspaces' || id === 'settings') switchModule(id);
    }
  });

  // 侧栏折叠模块
  byId<HTMLElement>('treeToggle').addEventListener('click', toggleTree);
  byId<HTMLElement>('msgToggle').addEventListener('click', toggleMessagePassing);

  // 左下「工作区」+ 号：切换到新会话页面
  byId<HTMLElement>('harnessNewBtn').addEventListener('click', () => { void newHarnessSession(); });

  // 新会话页：工作区选择弹层（ZCode 风格）
  byId<HTMLButtonElement>('harnessWorkspaceChip').addEventListener('click', (event) => {
    event.stopPropagation();
    toggleHarnessWorkspaceMenu();
  });
  byId<HTMLElement>('harnessWorkspaceList').addEventListener('click', (event) => {
    const item = event.target instanceof Element ? event.target.closest<HTMLElement>('[data-draft-workspace]') : null;
    if (item === null) return;
    const path = item.dataset.draftWorkspace ?? '';
    if (path === '') return;
    void chooseDraftWorkspace(path).then((ok) => {
      if (!ok) return;
      updateComposerPlaceholder();
      const input = qs<HTMLTextAreaElement>('#composerInput');
      if (input !== null) input.focus();
    });
  });
  const workspaceSearch = byId<HTMLInputElement>('harnessWorkspaceSearch');
  workspaceSearch.addEventListener('input', () => {
    state.harnessWorkspaceQuery = workspaceSearch.value;
    renderHarnessWorkspaceMenu();
  });
  workspaceSearch.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.isComposing) {
      const first = byId<HTMLElement>('harnessWorkspaceList').querySelector<HTMLButtonElement>('.ws-picker-item');
      if (first !== null) {
        event.preventDefault();
        first.click();
      }
    } else if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      closeHarnessWorkspaceMenu();
      byId<HTMLButtonElement>('harnessWorkspaceChip').focus();
    }
  });
  byId<HTMLElement>('harnessWorkspaceManage').addEventListener('click', () => {
    void pickHarnessWorkspace();
  });
  const workspacePathInput = byId<HTMLInputElement>('harnessWorkspacePathInput');
  const submitWorkspacePath = (): void => {
    const raw = workspacePathInput.value.trim();
    if (raw === '') {
      workspacePathInput.focus();
      return;
    }
    workspacePathInput.value = '';
    void addAndSelectHarnessWorkspace(raw);
  };
  byId<HTMLElement>('harnessWorkspacePathAdd').addEventListener('click', submitWorkspacePath);
  workspacePathInput.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.isComposing) {
      event.preventDefault();
      submitWorkspacePath();
    } else if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      const manual = qs<HTMLElement>('#harnessWorkspaceManual');
      if (manual !== null) manual.hidden = true;
      workspaceSearch.focus();
    }
  });

  byId<HTMLElement>('wsSessionList').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const group = target.closest<HTMLElement>('[data-ws-group]');
    if (group !== null) {
      const path = group.dataset.wsGroup ?? '';
      if (path) {
        const key = wsKey(path);
        state.wsCollapsed[key] = !state.wsCollapsed[key];
        renderHarnessSidebar();
      }
      return;
    }
    const session = target.closest<HTMLElement>('[data-ws-session]');
    if (session !== null) {
      const id = session.dataset.wsSession ?? '';
      if (id) void selectHarnessSession(id);
    }
  });
  qs<HTMLElement>('#sbScroll')?.addEventListener('click', (event) => {
    // 点击空白处不处理；保留事件冒泡给内部委托
    void event;
  });

  // 消息传递好友列表
  const friendList = byId<HTMLElement>('friendList');
  friendList.addEventListener('click', (event) => {
    const item = closest(event, '.chat-item');
    if (item === null) return;
    const key = item.dataset.chat ?? '';
    if (key === 'group') void openMessagePage('group');
    else if (isAgent(key)) void openMessagePage(key);
  });
  friendList.addEventListener('dblclick', (event) => {
    const item = closest(event, '.chat-item');
    if (item === null) return;
    const key = item.dataset.chat ?? '';
    if (key === '' || key === 'group') return;
    if (key === 'datalens') {
      toast('datalens 未接入：没有可切换的会话窗口');
      return;
    }
    void apiFocus(key).then((res) => {
      if (res.ok && res.data?.ok === true) {
        toast(`已切到 ${key}${res.data.title ? ` · ${res.data.title}` : ''}`);
      } else {
        toast(res.status === 404 ? `${key} 未打开：${res.error ?? '未找到窗口'}` : res.error ?? '切换失败');
      }
    });
  });

  // 输入区
  const input = byId<HTMLTextAreaElement>('composerInput');
  input.addEventListener('input', () => {
    autoGrow(input);
    updateSendState();
  });
  input.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
      event.preventDefault();
      void sendMessage();
    }
  });
  byId<HTMLElement>('sendBtn').addEventListener('click', () => { void sendMessage(); });

  // 模型选择：ZCode 风格弹层（左侧提供商，右侧模型与搜索）
  const modelBtn = byId<HTMLButtonElement>('harnessModelBtn');
  const providerList = byId<HTMLElement>('harnessProviderList');
  const modelList = byId<HTMLElement>('harnessModelList');
  const modelSearch = byId<HTMLInputElement>('harnessModelSearch');
  modelBtn.addEventListener('click', () => { toggleHarnessModelMenu(); });
  providerList.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest<HTMLElement>('[data-mp-provider]') : null;
    if (target === null) return;
    const id = target.dataset.mpProvider ?? '';
    if (id === '') return;
    state.harnessModelFocus = id;
    state.harnessModelQuery = '';
    modelSearch.value = '';
    renderHarnessModelMenu();
    modelSearch.focus({ preventScroll: true });
  });
  modelList.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest<HTMLButtonElement>('[data-mp-model]') : null;
    if (target === null || target.disabled) return;
    const provider = target.dataset.mpProvider ?? '';
    const model = target.dataset.mpModel ?? '';
    void changeHarnessModel(provider, model);
  });
  modelSearch.addEventListener('input', () => {
    state.harnessModelQuery = modelSearch.value;
    renderHarnessModelMenu();
  });
  modelSearch.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && !event.isComposing) {
      const first = modelList.querySelector<HTMLButtonElement>('.mp-model:not(:disabled)');
      if (first !== null) {
        event.preventDefault();
        first.click();
      }
    } else if (event.key === 'Escape') {
      event.preventDefault();
      closeHarnessModelMenu();
      modelBtn.focus();
    }
  });

  // 上下文/余额：ZCode 风格圆环，悬停展开，点击固定
  const contextWrap = byId<HTMLElement>('harnessContextWrap');
  contextWrap.addEventListener('mouseenter', () => { openHarnessContext(); });
  contextWrap.addEventListener('mouseleave', () => { scheduleHarnessContextClose(); });
  byId<HTMLButtonElement>('harnessContextBtn').addEventListener('click', () => { toggleHarnessContextPinned(); });
  byId<HTMLButtonElement>('harnessBalance').addEventListener('click', (event) => {
    event.stopPropagation();
    const panel = qs<HTMLElement>('#harnessContextPanel');
    if (panel === null) return;
    if (panel.hidden) openHarnessContext(true);
    else closeHarnessContext();
  });
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    if (state.harnessModelMenuOpen && target.closest('#harnessModelPicker') === null) closeHarnessModelMenu();
    if (state.harnessWorkspaceMenuOpen && target.closest('#harnessWorkspaceWrap') === null) closeHarnessWorkspaceMenu();
    if (state.harnessContextPinned && target.closest('#harnessContextWrap') === null) closeHarnessContext();
  });
  byId<HTMLElement>('harnessApproval').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest('[data-approval-decision]') : null;
    if (target === null) return;
    const decision = target.getAttribute('data-approval-decision');
    if (decision === 'allowed-once' || decision === 'always' || decision === 'rejected') void submitHarnessApproval(decision);
  });
  byId<HTMLElement>('harnessStatus').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest('[data-cancel-run]') : null;
    if (target !== null) void cancelHarnessRun();
  });
  byId<HTMLElement>('targetChip').addEventListener('click', () => {
    if (state.chatTarget === 'harness') {
      toast('当前为本软件 Harness 页面，消息由内置 agent 执行');
      return;
    }
    const index = AGENTS.indexOf(state.target);
    state.target = AGENTS[(index + 1) % AGENTS.length] ?? 'workbuddy';
    updateTargetChip();
    toast(`发送对象切换为 @${state.target}`);
  });
  byId<HTMLElement>('routeBtn').addEventListener('click', () => { void showComposerRoute(); });

  // 空态返回群聊 / 消息复制（ZCode 风格悬停操作行）
  byId<HTMLElement>('stream').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    if (target.closest('[data-action="back-group"]') !== null) {
      void openMessagePage('group');
      return;
    }
    const copyBtn = target.closest<HTMLElement>('[data-copy-text]');
    if (copyBtn !== null) {
      const text = copyBtn.dataset.copyText ?? '';
      if (text === '') return;
      void copyText(text).then((copied) => {
        toast(copied ? `已复制 ${text.length} 字` : '剪贴板不可用');
      });
    }
  });

  // 消息定位轨
  byId<HTMLElement>('minimap').addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const dot = target.closest<HTMLElement>('.mm-dot');
    if (dot === null) return;
    const jump = dot.dataset.jump ?? '';
    const element = document.getElementById(jump);
    if (element !== null) element.scrollIntoView({ block: 'center', behavior: 'smooth' });
    qsa<HTMLElement>('.mm-dot', byId<HTMLElement>('minimap')).forEach((item) => item.classList.toggle('on', item === dot));
  });
  byId<HTMLElement>('stream').addEventListener('scroll', highlightMinimap);
  // 结论前过程块默认展开；记录用户手动折叠状态，流式重渲染时不丢失。
  byId<HTMLElement>('stream').addEventListener('toggle', (event) => {
    const details = event.target instanceof HTMLDetailsElement ? event.target : null;
    if (details === null || !details.classList.contains('process-block')) return;
    const key = details.dataset.processKey ?? '';
    if (key !== '') state.collapsedProcess[key] = !details.open;
  }, true);

  // 外部工作区页面
  const extList = byId<HTMLElement>('extWorkspaceList');
  extList.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const groupButton = target.closest<HTMLElement>('[data-ext-group]');
    if (groupButton !== null) {
      const key = groupButton.dataset.extGroup ?? '';
      if (key) {
        state.extCollapsed[key] = !state.extCollapsed[key];
        renderWorkspacesPage();
      }
      return;
    }
    const switchButton = target.closest<HTMLElement>('[data-ws-set]');
    if (switchButton !== null) {
      const path = switchButton.dataset.wsSet ?? '';
      if (path) void switchWorkspace(path);
      return;
    }
    const removeButton = target.closest<HTMLElement>('[data-ws-remove]');
    if (removeButton !== null) {
      const path = removeButton.dataset.wsRemove ?? '';
      if (path) void removeWorkspace(path);
      return;
    }
    const adoptButton = target.closest<HTMLElement>('[data-ws-adopt]');
    if (adoptButton !== null) {
      const path = adoptButton.dataset.wsAdopt ?? '';
      if (path) void adoptWorkspace(path);
    }
  });
  byId<HTMLElement>('wsAddBtn').addEventListener('click', () => { void addWorkspaceFromInput(); });
  byId<HTMLInputElement>('wsPathInput').addEventListener('keydown', (event) => {
    if (event.key === 'Enter') void addWorkspaceFromInput();
  });

  // 路由推荐
  byId<HTMLElement>('routeRun').addEventListener('click', () => { void runRouteQuery(); });

  // 设置弹窗：右上角关闭、遮罩点击关闭、左侧模块切换
  byId<HTMLElement>('settingsClose').addEventListener('click', closeSettingsModal);
  byId<HTMLElement>('settingsModal').addEventListener('click', (event) => {
    if (event.target === event.currentTarget) closeSettingsModal();
  });
  byId<HTMLElement>('settingsNavList').addEventListener('click', (event) => {
    const target = closest(event, '[data-settings-section]');
    if (target !== null) selectSettingsModalSection(target.dataset.settingsSection ?? '');
  });

  // 全局快捷键
  document.addEventListener('keydown', (event) => {
    const mod = event.ctrlKey || event.metaKey;
    if (mod && !event.shiftKey && (event.key === 'b' || event.key === 'B')) {
      event.preventDefault();
      setCollapsed(!state.collapsed);
      return;
    }
    if (mod && event.key === ',') {
      event.preventDefault();
      switchModule('settings');
      return;
    }
    if (mod && (event.key === 's' || event.key === 'S')) {
      if (filePane.isOpen()) {
        event.preventDefault();
        void filePane.save();
      }
      return;
    }
    if (mod && (event.key === 'e' || event.key === 'E')) {
      if (filePane.isOpen() && filePane.toggleMode()) event.preventDefault();
      return;
    }
    if (event.key === 'Escape') {
      const settingsModal = qs<HTMLElement>('#settingsModal');
      if (settingsModal !== null && !settingsModal.hidden) {
        closeSettingsModal();
        return;
      }
      closeWsMenu();
      if (state.harnessModelMenuOpen) closeHarnessModelMenu();
      if (state.harnessWorkspaceMenuOpen) closeHarnessWorkspaceMenu();
      if (state.harnessContextPinned) closeHarnessContext();
    }
  });

  window.addEventListener('beforeunload', (event) => {
    if (!filePane.hasDirty()) return;
    event.preventDefault();
    event.returnValue = '';
  });
}

// ============================================================================
// 初始化
// ============================================================================

function initIcons(): void {
  byId<HTMLElement>('collapseBtn').innerHTML = icon('panel-left', 18);
  byId<HTMLElement>('expandBtn').innerHTML = icon('panel-left', 18);
  byId<HTMLElement>('winMinBtn').innerHTML = icon('minus', 16);
  byId<HTMLElement>('winMaxBtn').innerHTML = `<span class="wc-max">${icon('win-maximize', 16)}</span><span class="wc-restore">${icon('win-restore', 16)}</span>`;
  byId<HTMLElement>('winCloseBtn').innerHTML = icon('x', 16);
  byId<HTMLElement>('wsChev').innerHTML = icon('chevron-down', 15);
  byId<HTMLElement>('harnessModelChev').innerHTML = icon('chevron-down', 14);
  byId<HTMLElement>('sendBtn').innerHTML = icon('arrow-up', 18);
  byId<HTMLElement>('routeBtn').innerHTML = `${icon('route', 14)}<span>推荐</span>`;
  byId<HTMLElement>('wbSaveBtn').innerHTML = `${icon('save', 14)}<span>保存</span>`;
  byId<HTMLElement>('filePaneClose').innerHTML = icon('x', 16);
  byId<HTMLElement>('settingsClose').innerHTML = icon('x', 17);
  byId<HTMLElement>('harnessNewBtn').innerHTML = icon('plus', 14);
  byId<HTMLElement>('harnessWorkspaceIco').innerHTML = icon('folder', 14);
  byId<HTMLElement>('harnessWorkspaceChev').innerHTML = icon('chevron-down', 14);
  byId<HTMLElement>('harnessWorkspaceManage').innerHTML = `${icon('folder', 14)}<span>选择文件夹…</span>`;
  byId<HTMLElement>('settingsNav').innerHTML = `${icon('settings', 18)}<span class="nav-label">设置</span>`;
  byId<HTMLElement>('treeToggle').innerHTML = `<span class="acc-chev">${icon('chevron-right', 14)}</span>${icon('folder', 16)}<span class="acc-label">文件树</span><span class="acc-meta" id="treeMeta"></span>`;
  byId<HTMLElement>('msgToggle').innerHTML = `<span class="acc-chev">${icon('chevron-right', 14)}</span>${icon('message', 16)}<span class="acc-label">消息传递</span><span class="acc-meta" id="msgMeta"></span>`;
}

async function init(): Promise<void> {
  captureToken();
  void initWindowChrome();
  renderModuleNav();
  initIcons();
  state.seen = readSeen();
  state.modelUsage = readModelUsage();
  initFriendsState();

  fileTree = createFileTree(byId<HTMLElement>('fileTreeBody'), {
    onOpenFile: (path) => { void filePane.openFile(path); },
    onError: (message) => toast(message),
  });
  filePane = createFilePane({
    getWorkspace: () => currentTreeWorkspace(),
    getWorkspaceAlias: () => currentTreeAlias(),
    onActiveFileChange: (path) => fileTree.setActiveFile(path),
  });

  renderSettingsPage(byId<HTMLElement>('settingsList'));
  bindSettingsPage(byId<HTMLElement>('settingsList'), (key, value) => {
    if (key === 'sidebarOpen') setCollapsed(value !== true);
  });
  enhanceSelects(byId<HTMLElement>('settingsList'));
  renderSettingsModalNav();
  selectSettingsModalSection('provider');
  applySettings();
  if (getSetting('sidebarOpen') === false) setCollapsed(true);

  providerSettings = new ProviderSettings(byId<HTMLElement>('providerSettings'), {
    toast,
    onChange: (catalog) => { applyHarnessCatalog(catalog); },
    onAccount: (providerId, account) => {
      if (providerId === chromeProviderId()) {
        state.harnessAccount = account;
        state.harnessAccountLoading = false;
        renderHarnessChrome();
      }
    },
  });
  await providerSettings.refresh();

  wireEvents();
  updateTargetChip();
  updateComposerPlaceholder();
  applyAccordions();

  await loadInitialWorkspaces();
  await Promise.all([loadHarnessSessions(false), loadExternalData(), refreshOverview()]);
  renderHarnessSidebar();
  renderFriends();
  renderThread();
  renderWorkspacesPage();
  renderRouteResult();
  renderRouteBacktest();

  const startModule = String(getSetting('startModule') ?? 'harness');
  if (startModule === 'route' || startModule === 'workspaces') {
    state.module = startModule;
    state.chatTarget = 'harness';
    syncView();
    await syncTreeWorkspace();
    if (startModule === 'route') void loadRoutePage();
    else renderWorkspacesPage();
  } else {
    state.module = 'harness';
    state.chatTarget = 'harness';
    state.harnessDraft = false;
    syncView();
    await syncTreeWorkspace();
    renderHarnessDraft();
    if (state.harnessSession === '') await enterHarnessDraft();
    else await loadHarnessMessages(state.harnessSession);
  }
  window.setInterval(() => { void pollTick(); }, 3000);
}

void init();
