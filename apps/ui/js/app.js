import { captureToken, getJson, postJson } from './api.js';
import { escapeHtml as esc, renderContacts } from './contacts.js';
import { renderStream } from './messages.js';
import { highlightDot, renderMinimap } from './minimap.js';

captureToken();

const AGENTS = ['workbuddy', 'dsh', 'datalens'];
const SEEN_KEY = 'baton:seen:v1';

const state = {
  workspace: '',
  workspaces: [],
  candidates: [],
  view: 'group',
  messages: [],
  allMessages: [],
  activity: [],
  conflicts: [],
  skipped: [],
  system: [],
  error: '',
  notice: '',
  updatedAt: '',
  sending: false,
  sig: '',
  seen: readSeen(),
  cursors: {},
};

const el = {
  ws: document.getElementById('ws'),
  wsAdd: document.getElementById('wsAdd'),
  wsRow: document.getElementById('wsrow'),
  wsPath: document.getElementById('wsPath'),
  wsConfirm: document.getElementById('wsConfirm'),
  meta: document.getElementById('meta'),
  refresh: document.getElementById('refresh'),
  contacts: document.getElementById('contacts'),
  chatHead: document.getElementById('chatHead'),
  stream: document.getElementById('stream'),
  minimap: document.getElementById('minimap'),
  routeBtn: document.getElementById('routeBtn'),
  msg: document.getElementById('msg'),
  send: document.getElementById('send'),
};

function readSeen() {
  try {
    return JSON.parse(localStorage.getItem(SEEN_KEY) || '{}');
  } catch {
    return {};
  }
}

function seenKey(agent) {
  return `${state.workspace}|${agent}`;
}

function markSeen(agents) {
  const last = state.messages[state.messages.length - 1];
  const ts = last ? last.ts : new Date().toISOString();
  for (const agent of agents) state.seen[seenKey(agent)] = ts;
  try {
    localStorage.setItem(SEEN_KEY, JSON.stringify(state.seen));
  } catch {
    /* 隐私模式下写不进去，未读退化为不显示 */
  }
}

function fmtTime(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function previewOf(messages, agent) {
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    const message = messages[i];
    if (message.agent !== agent) continue;
    if (message.role === 'tool') return `${message.tools.length} 次工具调用`;
    return message.text.replace(/\s+/gu, ' ').slice(0, 36);
  }
  return '暂无消息';
}

function unreadOf(messages, agent) {
  const since = state.seen[seenKey(agent)];
  if (!since) return 0;
  let count = 0;
  for (const message of messages) {
    if (message.agent !== agent) continue;
    if (message.role === 'user') continue;
    if (message.ts > since) count += 1;
  }
  return count;
}

function lastTimeOf(messages, agent) {
  for (let i = messages.length - 1; i >= 0; i -= 1) {
    if (messages[i].agent === agent) return fmtTime(messages[i].ts);
  }
  return '';
}

function runningOf(agent) {
  return state.activity.some((item) => item.agent === agent && item.running);
}

function renderContactsPane() {
  const items = [
    {
      key: 'group',
      kind: 'group',
      title: '群聊',
      subtitle: state.messages.length > 0
        ? `${state.messages.length} 条 · ${state.conflicts.length} 处并发`
        : '三个工具合并视图',
      time: state.messages.length > 0 ? fmtTime(state.messages[state.messages.length - 1].ts) : '',
      unread: AGENTS.reduce((sum, agent) => sum + unreadOf(state.allMessages, agent), 0),
      running: AGENTS.some((agent) => runningOf(agent)),
      active: state.view === 'group',
    },
  ];

  for (const agent of AGENTS) {
    const skipped = state.skipped.find((item) => item.agent === agent);
    items.push({
      key: agent,
      kind: 'agent',
      title: agent,
      subtitle: skipped ? `未接入：${skipped.reason}` : previewOf(state.allMessages, agent),
      time: lastTimeOf(state.allMessages, agent),
      unread: state.view === agent ? 0 : unreadOf(state.allMessages, agent),
      running: runningOf(agent),
      active: state.view === agent,
    });
  }

  renderContacts(el.contacts, items);
}

function renderHead() {
  if (state.view === 'group') {
    const active = state.activity.filter((item) => item.events > 0).length;
    const total = AGENTS.length;
    el.chatHead.innerHTML = `<span class="title">群聊</span>
      <span class="sub">${total} 个工具 · ${active} 个有活动</span>
      ${state.conflicts.length > 0 ? `<span class="warn">${state.conflicts.length} 处并发修改</span>` : ''}`;
    return;
  }
  const skipped = state.skipped.find((item) => item.agent === state.view);
  el.chatHead.innerHTML = `<span class="title">${esc(state.view)}</span>
    <span class="sub">${skipped ? esc(`未接入：${skipped.reason}`) : `${state.messages.length} 条消息`}</span>`;
}

/** 签名用于跳过无变化的重绘：避免每 3 秒重建 DOM，也避免打断阅读位置 */
function signature() {
  const last = state.messages[state.messages.length - 1];
  const flags = state.activity.map((item) => (item.running ? '1' : '0')).join('');
  return [state.view, state.messages.length, last ? last.ts : '', state.conflicts.length, flags, state.system.length].join('|');
}

function render(force = false) {
  const sig = signature();
  if (!force && sig === state.sig) {
    el.meta.textContent = state.notice || el.meta.textContent;
    return;
  }
  state.sig = sig;
  el.meta.textContent = state.error
    ? '出错了'
    : state.notice
      ? state.notice
      : `${state.messages.length} 条 · 更新于 ${fmtTime(state.updatedAt || new Date().toISOString())}`;
  el.meta.classList.toggle('notice', state.notice.length > 0 && state.error.length === 0);

  if (state.error) {
    el.stream.innerHTML = `<div class="error">${esc(state.error)}</div>`;
    el.contacts.innerHTML = '';
    el.minimap.innerHTML = '';
    state.sig = '';
    return;
  }

  renderContactsPane();
  renderHead();
  renderStream(el.stream, state);
  renderMinimap(el.minimap, state.messages);
}

async function loadWorkspaces() {
  const { res, data } = await getJson('/api/v1/workspaces');
  if (!res.ok || !data) return;
  state.workspaces = data.items || [];
  state.candidates = data.candidates || [];
  state.workspace = data.active || state.workspace;
  renderWsSelect();
}

function renderWsSelect() {
  const options = [];
  for (const item of state.workspaces) {
    options.push(`<option value="${esc(item.path)}">${item.path === state.workspace ? '● ' : ''}${esc(item.alias)}</option>`);
  }
  for (const item of state.candidates) {
    options.push(`<option value="${esc(item.path)}">（未纳管）${esc(item.alias)}</option>`);
  }
  if (options.length === 0) options.push('<option value="">无工作区</option>');
  el.ws.innerHTML = options.join('');
  el.ws.value = state.workspace;
}

function wsQuery() {
  return state.workspace ? `&workspace=${encodeURIComponent(state.workspace)}` : '';
}

/** 按 id 去重合并：增量轮询只回新消息，不能覆盖已有历史 */
function mergeMessages(old, incoming) {
  if (incoming.length === 0) return old;
  const map = new Map(old.map((message) => [message.id, message]));
  for (const message of incoming) map.set(message.id, message);
  const merged = [...map.values()].sort((a, b) =>
    a.ts === b.ts ? a.id.localeCompare(b.id) : a.ts.localeCompare(b.ts),
  );
  return merged.length > 400 ? merged.slice(merged.length - 400) : merged;
}

/** 带游标的请求：有 cursor 就只要新消息，返回 mode=incremental */
async function fetchMessages(agent, limit) {
  const cursor = state.cursors[agent] || '';
  const since = cursor.length > 0 ? `&since=${encodeURIComponent(cursor)}` : '';
  const { res, data, raw } = await getJson(
    `/api/v1/messages?agent=${agent}&limit=${limit}${wsQuery()}${since}`,
  );
  if (res.status === 401) return { status: 401, error: 'token 失效，请用控制台打印的完整地址重新打开' };
  if (!res.ok) return { status: res.status, error: data?.error?.message || `请求失败（${res.status}）` };
  if (data === null) {
    return {
      status: res.status,
      error: `本地服务返回了非 JSON 响应（HTTP ${res.status}，${raw.length} 字节），页面可能没连到 sidecar。请从托盘「退出 Baton」后重新启动壳。`,
    };
  }
  if (typeof data.cursor === 'string' && data.cursor.length > 0) state.cursors[agent] = data.cursor;
  return { status: res.status, data };
}

function resetThread() {
  state.cursors = {};
  state.messages = [];
  state.allMessages = [];
  state.system = [];
  state.sig = '';
}

async function load() {
  try {
    const all = await fetchMessages('all', 120);
    if (all.error) {
      state.error = all.error;
      render();
      return;
    }

    state.allMessages = mergeMessages(state.allMessages, all.data.messages || []);
    state.activity = all.data.activity || [];
    state.conflicts = all.data.conflicts || [];
    state.skipped = all.data.skipped || [];

    if (state.view === 'group') {
      state.messages = state.allMessages;
      state.error = '';
      state.updatedAt = new Date().toISOString();
      render();
      if (document.visibilityState === 'visible') markSeen(AGENTS);
      return;
    }

    const single = await fetchMessages(state.view, 120);
    if (single.error) {
      state.error = single.error;
      render();
      return;
    }
    state.messages = mergeMessages(state.messages, single.data.messages || []);
    state.error = '';
    state.updatedAt = new Date().toISOString();
    render();
    if (document.visibilityState === 'visible') markSeen([state.view]);
  } catch (err) {
    state.error = `连接失败：${err instanceof Error ? err.message : '未知错误'}`;
    render();
  }
}

function setNotice(text, ms = 6000) {
  state.notice = text;
  render();
  if (ms > 0) {
    setTimeout(() => {
      if (state.notice === text) {
        state.notice = '';
        render();
      }
    }, ms);
  }
}

async function adoptWorkspace(path) {
  const { res, data } = await postJson('/api/v1/workspaces', { path });
  if (!res.ok) {
    state.error = data?.error?.message || `纳管失败（${res.status}）`;
    render();
    return;
  }
  state.workspace = data.active || path;
  resetThread();
  state.error = '';
  state.system = [];
  await loadWorkspaces();
  await load();
  setNotice(`已切换到 ${path}`);
}

async function switchWorkspace(path) {
  const registered = state.workspaces.some((item) => item.path === path);
  if (!registered) {
    await adoptWorkspace(path);
    return;
  }
  const { res, data } = await postJson('/api/v1/workspaces/active', { path });
  if (!res.ok) {
    state.error = data?.error?.message || `切换失败（${res.status}）`;
    render();
    return;
  }
  state.workspace = path;
  state.view = 'group';
  state.sig = '';
  state.system = [];
  state.error = '';
  await load();
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const area = document.createElement('textarea');
    area.value = text;
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(area);
    return ok;
  }
}

/** @某工具 前缀决定投递目标；群聊默认给 WorkBuddy（唯一支持粘贴的桌面端） */
function resolveTarget(text) {
  const hit = /^@(\w+)\s+/u.exec(text);
  if (hit === null) {
    return { agent: state.view === 'group' ? 'workbuddy' : state.view, text };
  }
  const agent = hit[1];
  if (!AGENTS.includes(agent)) return null;
  return { agent, text: text.slice(hit[0].length) };
}

async function sendMessage() {
  const raw = el.msg.value.trim();
  if (raw.length === 0 || state.sending) return;
  const target = resolveTarget(raw);
  if (target === null) {
    state.error = '只能 @workbuddy / @dsh / @datalens';
    render();
    return;
  }

  state.sending = true;
  el.send.disabled = true;
  el.send.textContent = '发送中';
  try {
    const { res, data } = await postJson('/api/v1/send', {
      agent: target.agent,
      text: target.text,
      submit: true,
    });
    if (!res.ok) {
      const error = data?.error;
      state.error = error ? `${error.message}（${error.code}）` : `发送失败（${res.status}）`;
      render();
      return;
    }
    state.error = '';
    el.msg.value = '';
    el.msg.style.height = 'auto';
    if (data.mode === 'clipboard') {
      const copied = await copyText(target.text);
      const why = data.degradedReason ? `（${String(data.degradedReason).slice(0, 40)}）` : '';
      setNotice(copied ? `已复制 · 切到 ${target.agent} 按 Ctrl+V${why}` : '请手动复制后粘贴');
    } else if (data.mode === 'acp' || data.mode === 'web') {
      // ACP 与 dsh Web 都是投递到目标工具自己的会话，不回流到本消息流
      const label = data.mode === 'web' ? 'dsh 会话（与桌面端同一份）' : `${target.agent} 的 ACP 会话`;
      setNotice(`已投递到 ${label} · ${String(data.sessionId ?? '').slice(0, 8)}`);
    }
    void load();
  } catch (err) {
    state.error = `发送失败：${err instanceof Error ? err.message : '未知错误'}`;
    render();
  } finally {
    state.sending = false;
    el.send.disabled = false;
    el.send.textContent = '发送';
  }
}

async function showRoute() {
  const task = el.msg.value.trim();
  const { res, data } = await getJson(
    `/api/v1/route?task=${encodeURIComponent(task)}${wsQuery()}`,
  );
  if (!res.ok) {
    state.error = data?.error?.message || `推荐失败（${res.status}）`;
    render();
    return;
  }

  const lines = [];
  lines.push(data.recommendation ? `推荐 ${data.recommendation}` : '数据不足，暂无推荐');
  for (const score of data.scores || []) {
    lines.push(`${score.agent} ${score.score} 分`);
  }
  for (const skip of data.skipped || []) lines.push(`${skip.agent} 跳过：${skip.reason}`);

  state.system.push({ ts: new Date().toISOString(), text: lines.join('\n') });
  state.error = '';
  render();
  setNotice('已按当前输入给出推荐');
}

/** 双击好友：把该智能体的桌面窗口切到前台 */
async function focusAgent(agent) {
  setNotice(`正在切换到 ${agent} 的窗口…`, 2000);
  const { res, data } = await postJson('/api/v1/focus', { agent });
  if (res.ok && data?.ok === true) {
    setNotice(`已切到 ${agent}${data.title ? ` · ${data.title}` : ''}`);
    return;
  }
  const message = data?.error?.message ?? `切换失败（${res.status}）`;
  setNotice(res.status === 404 ? `${agent} 未打开：${message}` : message);
}

el.contacts.addEventListener('click', (event) => {
  const node = event.target.closest('.contact');
  if (!node) return;
  const key = node.dataset.key;
  if (key === state.view) return;
  state.view = key;
  resetThread();
  markSeen(key === 'group' ? AGENTS : [key]);
  void load();
});

// 双击切到该智能体的桌面窗口。双击前会先触发两次 click——
// 第一次切视图，第二次因 key === state.view 提前返回，所以只会切一次，无需额外防抖。
el.contacts.addEventListener('dblclick', (event) => {
  const node = event.target.closest('.contact');
  if (!node) return;
  const key = node.dataset.key;
  if (key === 'group') return;
  void focusAgent(key);
});

el.minimap.addEventListener('click', (event) => {
  const item = event.target.closest('.mm-item');
  if (item) {
    const target = document.getElementById(item.dataset.jump);
    if (target) target.scrollIntoView({ block: 'center', behavior: 'smooth' });
    highlightDot(el.minimap, item.dataset.jump);
    return;
  }

  const dot = event.target.closest('.dot');
  if (!dot) return;
  const target = document.getElementById(dot.dataset.jump);
  if (target) target.scrollIntoView({ block: 'center', behavior: 'smooth' });
  highlightDot(el.minimap, dot.dataset.jump);
});

el.stream.addEventListener('scroll', () => {
  const rows = el.stream.querySelectorAll('.row');
  let current = null;
  for (const row of rows) {
    const rect = row.getBoundingClientRect();
    if (rect.top >= 0 && rect.top < 160) {
      current = row.id;
      break;
    }
  }
  if (current !== null) highlightDot(el.minimap, current);
});

el.send.addEventListener('click', () => { void sendMessage(); });
el.routeBtn.addEventListener('click', () => { void showRoute(); });

el.msg.addEventListener('input', () => {
  el.msg.style.height = 'auto';
  el.msg.style.height = `${Math.min(el.msg.scrollHeight, 120)}px`;
});

el.msg.addEventListener('keydown', (event) => {
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault();
    void sendMessage();
  }
});

el.ws.addEventListener('change', () => {
  const path = el.ws.value;
  if (path.length === 0) return;
  void switchWorkspace(path);
});

el.wsAdd.addEventListener('click', () => {
  el.wsRow.hidden = !el.wsRow.hidden;
  if (!el.wsRow.hidden) el.wsPath.focus();
});

el.wsConfirm.addEventListener('click', () => {
  const path = el.wsPath.value.trim();
  if (path.length === 0) return;
  el.wsPath.value = '';
  el.wsRow.hidden = true;
  void adoptWorkspace(path);
});

el.wsPath.addEventListener('keydown', (event) => {
  if (event.key === 'Enter') el.wsConfirm.click();
  if (event.key === 'Escape') el.wsRow.hidden = true;
});

el.refresh.addEventListener('click', () => {
  void loadWorkspaces().then(() => load());
});

void loadWorkspaces().then(() => load());
setInterval(() => {
  if (document.visibilityState === 'visible') void load();
}, 3000);

// 工作台在会话初始化之后异步加载：它读 #ws 的工作区值，早加载会拿到空
void import('./workbench.js');
