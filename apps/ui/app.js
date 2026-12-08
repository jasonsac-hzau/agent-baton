const KIND_LABEL = {
  mod: '修改', cmd: '命令', read: '读取', dec: '决策',
  ask: '提问', reply: '回复', fact: '事实',
};

const params = new URLSearchParams(location.search);
const urlToken = params.get('token');
if (urlToken) sessionStorage.setItem('baton-token', urlToken);

const state = {
  mode: 'turns',
  agent: 'workbuddy',
  workspaces: [],
  candidates: [],
  activeWs: '',
  turns: [],
  total: 0,
  selected: null,
  detailId: null,
  error: '',
  notice: '',
  dispatchResult: null,
  updatedAt: '',
  sending: false,
  timeline: { events: [], activity: [], conflicts: [] },
  skipped: [],
  tlSelected: null,
};

const el = {
  ws: document.getElementById('ws'),
  wsAdd: document.getElementById('wsAdd'),
  wsRow: document.getElementById('wsrow'),
  wsPath: document.getElementById('wsPath'),
  wsConfirm: document.getElementById('wsConfirm'),
  agent: document.getElementById('agent'),
  msg: document.getElementById('msg'),
  send: document.getElementById('send'),
  meta: document.getElementById('meta'),
  mode: document.getElementById('mode'),
  refresh: document.getElementById('refresh'),
  route: document.getElementById('route'),
  list: document.getElementById('list'),
  detail: document.getElementById('detail'),
};

function authToken() {
  return sessionStorage.getItem('baton-token') || '';
}

function esc(value) {
  return String(value).replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

function fmtTime(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '--:--';
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function wsQuery() {
  return state.activeWs ? `&workspace=${encodeURIComponent(state.activeWs)}` : '';
}

async function api(path, options = {}) {
  const res = await fetch(path, {
    ...options,
    headers: { Authorization: `Bearer ${authToken()}`, ...(options.headers || {}) },
  });
  const data = await res.json().catch(() => null);
  return { res, data };
}

async function loadWorkspaces() {
  try {
    const { res, data } = await api('/api/v1/workspaces');
    if (!res.ok || !data) return;
    state.workspaces = data.items || [];
    state.candidates = data.candidates || [];
    state.activeWs = data.active || state.activeWs;
    renderWsSelect();
  } catch {
    /* 工作区列表失败不阻断轮次视图 */
  }
}

function renderWsSelect() {
  const options = [];
  for (const item of state.workspaces) {
    const mark = item.path === state.activeWs ? '● ' : '';
    options.push(`<option value="${esc(item.path)}">${mark}${esc(item.alias)}</option>`);
  }
  for (const item of state.candidates.slice(0, 12)) {
    options.push(`<option value="${esc(item.path)}">（未纳管）${esc(item.alias)}</option>`);
  }
  if (options.length === 0) options.push('<option value="">无工作区</option>');
  el.ws.innerHTML = options.join('');
  el.ws.value = state.activeWs;
}

async function adoptWorkspace(path) {
  const { res, data } = await api('/api/v1/workspaces', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
  if (!res.ok) {
    state.error = data?.error?.message || `纳管失败（${res.status}）`;
    render();
    return;
  }
  state.activeWs = data.active || path;
  state.error = '';
  state.selected = null;
  state.detailId = null;
  await loadWorkspaces();
  await load();
  setNotice(`已切换到 ${path}`);
}

function badges(turn) {
  const parts = [];
  if (turn.fileCount > 0) parts.push(`${turn.fileCount} 文件`);
  if (turn.toolCalls > turn.fileCount) parts.push(`${turn.toolCalls} 操作`);
  if (turn.failures > 0) parts.push(`<span class="badge-fail">${turn.failures} 失败</span>`);
  return parts.join(' · ') || '仅对话';
}

function renderTurnsList() {
  if (state.turns.length === 0) {
    el.list.innerHTML = '<p class="empty" style="padding:14px">暂无轮次数据</p>';
    return;
  }
  el.list.innerHTML = state.turns
    .map((t) => `
      <div class="turn ${t.id === state.selected ? 'on' : ''}" data-id="${esc(t.id)}">
        <div class="turn-top">
          <span class="turn-time">${fmtTime(t.startedAt)}</span>
          <span class="turn-badges">${badges(t)}</span>
        </div>
        <p class="turn-input">${esc(t.userInput.summary || '（无文本）')}</p>
      </div>`)
    .join('');
}

function renderTimelineList() {
  const events = state.timeline.events;
  if (events.length === 0) {
    el.list.innerHTML = '<p class="empty" style="padding:14px">该工作区暂无活动</p>';
    return;
  }
  el.list.innerHTML = events
    .slice()
    .reverse()
    .map((e, index) => {
      const idx = events.length - 1 - index;
      const on = String(idx) === String(state.tlSelected) ? 'on' : '';
      return `
      <div class="tl ${on}" data-idx="${idx}">
        <div class="tl-top">
          <span class="tl-time">${fmtTime(e.ts)}</span>
          <span class="tl-agent a-${esc(e.agent)}">${esc(e.agent)}</span>
          <span class="tl-kind k-${esc(e.kind)}">${esc(KIND_LABEL[e.kind] || e.kind)}</span>
        </div>
        <div class="tl-body">
          <span class="tl-target">${esc(e.target || '')}</span>
          <span class="tl-sum">${esc(e.summary || '')}</span>
        </div>
      </div>`;
    })
    .join('');
}

function renderStep(step) {
  const label = KIND_LABEL[step.kind] || step.kind;
  const full = step.kind === 'reply' && step.content ? step.content : '';
  const body = full
    ? `<div class="bubble reply step-full">${esc(full)}</div>`
    : `<div class="step-target">${esc(step.target || '')}</div>
       <div class="step-summary">${esc(step.summary || '')}</div>`;
  return `
    <li class="step ${esc(step.kind)}">
      <span class="step-kind">${esc(label)}</span>
      <span class="step-body">${body}</span>
    </li>`;
}

function renderDispatchCard() {
  const d = state.dispatchResult;
  if (!d) return '';
  const cost = d.usage ? `${d.usage.input}/${d.usage.output} tok` : '';
  return `
    <div class="dispatch-card">
      <div class="head">
        <span>CLI 派发 · ${esc(d.sessionId)}</span>
        <span>${esc(cost)} · ${(d.durationMs / 1000).toFixed(1)}s</span>
      </div>
      <div class="body">${esc(d.reply || '（无回复）')}</div>
    </div>`;
}

function renderActivity() {
  const rows = state.timeline.activity
    .map((a) => `
      <div class="act">
        <span class="dot ${a.running ? 'on' : ''}"></span>
        <span class="act-name">${esc(a.agent)}</span>
        <span class="act-meta">${a.events} 条 · ${a.lastEventAt ? fmtTime(a.lastEventAt) : '无活动'}</span>
      </div>`)
    .join('');
  const conflicts = state.timeline.conflicts
    .map((c) => `
      <div class="conflict">
        <strong>并发修改</strong> ${esc(c.target)}
        <span>${fmtTime(c.firstAt)}–${fmtTime(c.lastAt)} · ${esc(c.agents.join(' / '))}</span>
      </div>`)
    .join('');
  const skipped = state.skipped
    .map((s) => `<div class="skip">${esc(s.agent)} 未接入：${esc(s.reason)}</div>`)
    .join('');
  return `<div class="activity">${rows}</div>${conflicts}${skipped}`;
}

function renderTimelineDetail() {
  const head = renderActivity();
  const e = state.timeline.events[Number(state.tlSelected)];
  if (!e) {
    el.detail.innerHTML = `${head}<p class="empty">选择左侧任一事件查看详情</p>`;
    return;
  }
  el.detail.innerHTML = `${head}
    <div class="block">
      <div class="block-label">${esc(e.agent)} · ${esc(KIND_LABEL[e.kind] || e.kind)} · ${fmtTime(e.ts)}</div>
      <div class="bubble user">${esc(e.target || '（无目标）')}</div>
      ${e.summary ? `<div class="bubble reply">${esc(e.summary)}</div>` : ''}
      ${e.content ? `<div class="bubble reply step-full">${esc(e.content)}</div>` : ''}
    </div>
    <div class="stats">
      <span>会话 ${esc((e.session || '').slice(0, 8))}</span>
      <span>序号 ${esc(e.seq)}</span>
    </div>`;
}

function renderDetail() {
  if (state.mode === 'timeline') {
    renderTimelineDetail();
    return;
  }
  const card = renderDispatchCard();
  const turn = state.turns.find((t) => t.id === state.selected);
  if (!turn) {
    el.detail.innerHTML = `${card}<p class="empty">选择左侧任一轮查看详情</p>`;
    return;
  }
  const steps = turn.steps.map(renderStep).join('');
  el.detail.innerHTML = `${card}
    <div class="block">
      <div class="block-label">用户输入 · ${fmtTime(turn.startedAt)}</div>
      <div class="bubble user">${esc(turn.userInput.summary || '（无文本）')}</div>
    </div>
    <div class="block">
      <div class="block-label">过程 · ${turn.steps.length} 步</div>
      ${steps ? `<ul class="steps">${steps}</ul>` : '<p class="empty">这一轮没有记录到过程</p>'}
    </div>
    <div class="stats">
      <span>文件 ${turn.fileCount}</span>
      <span>操作 ${turn.toolCalls}</span>
      <span>失败 ${turn.failures}</span>
      <span>会话 ${esc(turn.sessionId.slice(0, 8))}</span>
    </div>`;
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    try {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(ta);
      return ok;
    } catch {
      return false;
    }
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

function render() {
  const base = state.mode === 'timeline'
    ? `${state.timeline.events.length} 事件 · ${state.timeline.conflicts.length} 冲突`
    : `${state.total} 轮`;
  el.meta.textContent = state.error
    ? '出错了'
    : state.notice
      ? state.notice
      : `${base} · 更新于 ${fmtTime(state.updatedAt || new Date().toISOString())}`;
  el.meta.classList.toggle('notice', state.notice.length > 0 && state.error.length === 0);
  if (state.error) {
    el.detail.innerHTML = `<div class="error">${esc(state.error)}</div>`;
    el.list.innerHTML = '';
    return;
  }
  if (state.mode === 'timeline') renderTimelineList();
  else renderTurnsList();
  renderDetail();
}

async function loadTimeline() {
  const { res, data } = await api(`/api/v1/timeline?limit=200${wsQuery()}`);
  if (res.status === 401) {
    state.error = 'token 失效，请用控制台打印的完整地址重新打开';
    render();
    return;
  }
  if (!res.ok) {
    state.error = data?.error?.message || `请求失败（${res.status}）`;
    render();
    return;
  }
  state.error = '';
  state.timeline = data.timeline || { events: [], activity: [], conflicts: [] };
  state.skipped = data.skipped || [];
  state.updatedAt = new Date().toISOString();
  render();
}

async function load() {
  if (state.mode === 'timeline') {
    try {
      await loadTimeline();
    } catch (err) {
      state.error = `连接失败：${err instanceof Error ? err.message : '未知错误'}`;
      render();
    }
    return;
  }

  try {
    const detail = state.detailId ? `&detail=${encodeURIComponent(state.detailId)}` : '';
    const { res, data } = await api(
      `/api/v1/turns?agent=${state.agent}&limit=30${detail}${wsQuery()}`,
    );
    if (res.status === 401) {
      state.error = 'token 失效，请用控制台打印的完整地址重新打开';
      render();
      return;
    }
    if (!res.ok) {
      state.error = data?.error?.message || `请求失败（${res.status}）`;
      render();
      return;
    }
    state.error = '';
    state.turns = data.turns || [];
    state.total = data.total || 0;
    state.updatedAt = data.updatedAt || '';
    if (state.selected === null && state.turns.length > 0) {
      state.selected = state.turns[state.turns.length - 1].id;
      state.detailId = state.selected;
      void load();
      return;
    }
    render();
  } catch (err) {
    state.error = `连接失败：${err instanceof Error ? err.message : '未知错误'}`;
    render();
  }
}

el.list.addEventListener('click', (event) => {
  if (state.mode === 'timeline') {
    const node = event.target.closest('.tl');
    if (!node) return;
    state.tlSelected = node.dataset.idx;
    render();
    return;
  }
  const node = event.target.closest('.turn');
  if (!node) return;
  state.selected = node.dataset.id;
  state.detailId = state.selected;
  renderTurnsList();
  renderDetail();
  void load();
});

async function dispatchTask(text) {
  const { res, data } = await api('/api/v1/dispatch', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text }),
  });
  if (!res.ok) {
    const e = data?.error;
    state.error = e ? `${e.message || '派发失败'}${e.code ? `（${e.code}）` : ''}` : `派发失败（${res.status}）`;
    render();
    return;
  }
  state.error = '';
  state.dispatchResult = {
    reply: data.reply || '',
    sessionId: data.sessionId || '',
    usage: data.usage || null,
    durationMs: Number(data.durationMs) || 0,
  };
  el.msg.value = '';
  el.msg.style.height = 'auto';
  render();
  setNotice(`已派发 · 回复 ${state.dispatchResult.reply.length} 字`);
}

async function sendMessage() {
  const text = el.msg.value.trim();
  if (text.length === 0 || state.sending) return;
  state.sending = true;
  el.send.disabled = true;
  el.send.textContent = '发送中';
  try {
    const { res, data } = await api('/api/v1/send', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ agent: state.agent, text, submit: true }),
    });
    if (!res.ok) {
      const e = data?.error;
      state.error = e
        ? `${e.message || '发送失败'}${e.code ? `（${e.code}）` : ''}`
        : `发送失败（${res.status}）`;
      render();
      return;
    }
    state.error = '';
    el.msg.value = '';
    el.msg.style.height = 'auto';
    if (data.mode === 'clipboard') {
      const copied = await copyText(text);
      setNotice(
        copied
          ? '已复制到剪贴板 · 切到 WorkBuddy 按 Ctrl+V 发送'
          : '该目标不支持程序写入，请手动复制后粘贴',
      );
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

el.send.addEventListener('click', () => { void sendMessage(); });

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

async function showRoute() {
  const task = el.msg.value.trim();
  const { res, data } = await api(`/api/v1/route?task=${encodeURIComponent(task)}${wsQuery()}`);
  if (!res.ok) {
    state.error = data?.error?.message || `推荐失败（${res.status}）`;
    render();
    return;
  }
  const lines = [];
  lines.push(data.recommendation ? `推荐：${data.recommendation}` : '数据不足，暂无推荐');
  for (const s of data.scores || []) {
    lines.push(`${s.agent} — ${s.score} 分`);
    for (const reason of s.reasons || []) lines.push(`  · ${reason}`);
  }
  for (const skip of data.skipped || []) lines.push(`跳过 ${skip.agent}：${skip.reason}`);
  lines.push('', data.note || '');
  state.dispatchResult = {
    reply: lines.join('\n'),
    sessionId: task.length > 0 ? `task=${task.slice(0, 20)}` : '未指定任务描述',
    usage: null,
    durationMs: 0,
  };
  state.error = '';
  render();
  setNotice('已生成推荐');
}

el.route.addEventListener('click', () => { void showRoute(); });
el.refresh.addEventListener('click', () => { void loadWorkspaces().then(() => load()); });

el.mode.addEventListener('click', () => {
  state.mode = state.mode === 'turns' ? 'timeline' : 'turns';
  el.mode.textContent = state.mode === 'turns' ? '汇总' : '单工具';
  el.agent.disabled = state.mode === 'timeline';
  state.tlSelected = null;
  void load();
});

el.agent.addEventListener('change', () => {
  state.agent = el.agent.value;
  state.selected = null;
  void load();
});

el.ws.addEventListener('change', async () => {
  const path = el.ws.value;
  if (path.length === 0) return;
  const registered = state.workspaces.some((item) => item.path === path);
  if (!registered) {
    await adoptWorkspace(path);
    return;
  }
  const { res, data } = await api('/api/v1/workspaces/active', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  });
  if (!res.ok) {
    state.error = data?.error?.message || `切换失败（${res.status}）`;
    render();
    return;
  }
  state.activeWs = path;
  state.selected = null;
  state.detailId = null;
  state.tlSelected = null;
  state.error = '';
  await load();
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

void loadWorkspaces().then(() => load());
setInterval(() => {
  if (document.visibilityState === 'visible') void load();
}, 3000);
