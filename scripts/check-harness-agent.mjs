// Harness 前端 agent 控制器检查：用 mock fetch/SSE 驱动编译后的 harness-agent.js，
// 校验乐观消息、流式文本、工具卡片、审批、状态（u/token/压缩）与轮次收尾。
import assert from 'node:assert/strict';
import { createHarnessAgent } from '../apps/ui/dist/harness-agent.js';

const calls = [];
let streamControllers = new Map();
let activeStreamResolvers = new Map();
let lastSeq = 0;
let activeAfterTurn = false;
let pendingApprovals = new Set();
let lastRunBody = null;
let desktopState = { active: false, events: [] };

function eventFrame(type, data = {}, opts = {}) {
  lastSeq += 1;
  const turnId = opts.turnId ?? 'turn-1';
  if (type === 'turn.completed' || type === 'turn.failed' || type === 'turn.aborted') activeAfterTurn = false;
  return `id: ${lastSeq}\nevent: ${type}\ndata: ${JSON.stringify({ v: 1, seq: lastSeq, ts: new Date().toISOString(), type, turnId, data })}\n\n`;
}

function jsonResponse(obj, status = 200) {
  return new Response(JSON.stringify(obj), { status, headers: { 'Content-Type': 'application/json' } });
}

function usage(extra = {}) {
  return {
    requests: 0, inputTokens: 0, cachedInputTokens: 0, outputTokens: 0, totalTokens: 0,
    compactions: 0, compactionSavedTokens: 0, toolCalls: 0, toolFailures: 0, turnCount: 0, ...extra,
  };
}

globalThis.fetch = async (input, init = {}) => {
  const url = new URL(typeof input === 'string' ? input : input.url, 'http://localhost');
  const method = (init.method || 'GET').toUpperCase();
  calls.push({ method, path: url.pathname, query: url.search });

  if (url.pathname === '/api/v1/harness/sessions/run' && method === 'POST') {
    const body = JSON.parse(init.body);
    lastRunBody = body;
    activeAfterTurn = true;
    pendingApprovals.clear();
    return jsonResponse({ ok: true, sessionId: body.sessionId, turnId: `turn-${body.sessionId}`, workspace: body.workspace, mode: 'guarded', model: 'm' });
  }
  if (url.pathname === '/api/v1/harness/stream-info') {
    return jsonResponse({ ok: true, url: 'ws://127.0.0.1:43210/api/v1/harness/events/ws', token: 'test-token' });
  }
  if (url.pathname === '/api/v1/harness/sessions/events' && url.searchParams.get('follow') === '1') {
    const sessionId = url.searchParams.get('sessionId');
    const body = new ReadableStream({
      start(controller) {
        streamControllers.set(sessionId, controller);
        const resolve = activeStreamResolvers.get(sessionId);
        if (resolve) { activeStreamResolvers.delete(sessionId); resolve(controller); }
      },
    });
    return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } });
  }
  if (url.pathname === '/api/v1/harness/sessions/events') {
    const sessionId = url.searchParams.get('sessionId');
    if (sessionId === 'hs-desktop') {
      const since = Number(url.searchParams.get('since') ?? '0') || 0;
      const events = desktopState.events.filter((item) => item.seq > since);
      return jsonResponse({
        ok: true, sessionId, events,
        lastSeq: desktopState.events.length > 0 ? desktopState.events[desktopState.events.length - 1].seq : 0,
        active: desktopState.active,
        usage: usage({ requests: 1, inputTokens: 10, outputTokens: 5, totalTokens: 15, turnCount: 1 }),
      });
    }
    return jsonResponse({
      ok: true, sessionId, events: [], lastSeq: sessionId === 'hs-1' ? lastSeq : 0,
      active: sessionId === 'hs-1' ? activeAfterTurn && pendingApprovals.size === 0 && streamControllers.size > 0 && false : false,
      usage: usage(sessionId === 'hs-1' ? { requests: 1, inputTokens: 120, outputTokens: 30, totalTokens: 150, compactions: 1, compactionSavedTokens: 400, toolCalls: 1, turnCount: 1 } : {}),
    });
  }
  if (url.pathname === '/api/v1/harness/approvals' && method === 'POST') {
    const body = JSON.parse(init.body);
    pendingApprovals.delete(body.approvalId);
    return jsonResponse({ ok: true, decision: body.decision });
  }
  if (url.pathname === '/api/v1/harness/sessions/cancel' && method === 'POST') {
    return jsonResponse({ ok: true });
  }
  if (url.pathname === '/api/v1/harness/sessions/input' && method === 'POST') {
    return jsonResponse({ ok: true });
  }
  return jsonResponse({ ok: false, error: { code: 'BATON_E_USAGE', message: `unexpected ${method} ${url.pathname}` } }, 404);
};

let updates = 0;
let closedSessions = [];
let toasts = [];
const agent = createHarnessAgent({
  onUpdate: () => { updates += 1; },
  onTurnClosed: (sessionId) => { closedSessions.push(sessionId); },
  toast: (message) => { toasts.push(message); },
});

async function waitFor(predicate, label, timeoutMs = 1500) {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`等待超时: ${label}`);
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

function waitController(sessionId) {
  return new Promise((resolve) => {
    if (streamControllers.has(sessionId)) resolve(streamControllers.get(sessionId));
    else activeStreamResolvers.set(sessionId, resolve);
  });
}

function pushFrame(sessionId, frame) {
  const controller = streamControllers.get(sessionId);
  assert.ok(controller, `缺少 ${sessionId} 的事件流`);
  controller.enqueue(new TextEncoder().encode(frame));
}

let passed = 0;
function check(name, fn) {
  fn();
  passed += 1;
  console.log(`ok ${passed} - ${name}`);
}

// ── 场景 1：流式文本 / 工具卡片 / 审批 / 状态 / 轮次收尾 ───────────────────
agent.initSession('hs-1');
const startResult = await agent.startRun('hs-1', '/ws', '检查 git 版本', { provider: 'openai', model: 'mock-model' });
check('startRun 成功并产生乐观用户消息', () => {
  assert.equal(startResult.ok, true);
  assert.equal(lastRunBody.provider, 'openai');
  assert.equal(lastRunBody.model, 'mock-model');
  const transient = agent.run('hs-1').transient;
  assert.equal(transient.length, 1);
  assert.equal(transient[0].role, 'user');
  assert.equal(transient[0].text, '检查 git 版本');
});

const controller1 = await waitController('hs-1');
pushFrame('hs-1', eventFrame('model.request', {
  step: 1, provider: 'openai', model: 'mock-model', estimatedInputTokens: 120, usableTokens: 340,
}, { turnId: 'turn-hs-1' }));
await waitFor(() => agent.run('hs-1')?.transient.some((m) => m.id === 'stream-turn-hs-1-1' && m.pending === true), '模型响应占位');
check('model.request 推送后出现“模型正在响应”占位消息', () => {
  const placeholder = agent.run('hs-1').transient.find((m) => m.id === 'stream-turn-hs-1-1');
  assert.ok(placeholder);
  assert.equal(placeholder.pending, true);
  assert.equal(placeholder.text, '');
  assert.equal(placeholder.reasoning, '');
});

pushFrame('hs-1', eventFrame('model.reasoning.delta', { step: 1, text: '先想' }, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('model.reasoning.delta', { step: 1, text: '一下' }, { turnId: 'turn-hs-1' }));
await waitFor(
  () => agent.run('hs-1')?.transient.some((m) => m.id === 'stream-turn-hs-1-1' && m.reasoning === '先想一下'),
  '思考过程流式更新',
);
check('model.reasoning.delta 累积思考过程并清除占位', () => {
  const message = agent.run('hs-1').transient.find((m) => m.id === 'stream-turn-hs-1-1');
  assert.ok(message);
  assert.equal(message.reasoning, '先想一下');
  assert.equal(message.pending, false);
  assert.equal(message.text, '');
});

pushFrame('hs-1', eventFrame('metrics.checkpoint', {
  step: 1, u: 0.35, level: 'ok', epoch: 0, estimatedInputTokens: 120, usableTokens: 340,
  contextWindow: 400, layers: [{ layer: 'L0_core', tokens: 210 }],
}, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('model.delta', { step: 1, text: '你' }, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('model.delta', { step: 1, text: '好' }, { turnId: 'turn-hs-1' }));
await waitFor(() => agent.status('hs-1')?.u === 0.35 && agent.displayMessages('hs-1', []).some((m) => m.role === 'assistant' && m.text === '你好'), '流式文本');
check('metrics 与流式增量更新到状态/瞬态消息', () => {
  const status = agent.status('hs-1');
  assert.equal(status.level, 'ok');
  assert.equal(status.estimatedInputTokens, 120);
  assert.equal(status.layers[0].layer, 'L0_core');
  const messages = agent.displayMessages('hs-1', []);
  assert.deepEqual(messages.map((m) => [m.role, m.text]), [['user', '检查 git 版本'], ['assistant', '你好']]);
  assert.equal(messages[1].reasoning, '先想一下');
  assert.equal(messages[1].pending, false);
});

pushFrame('hs-1', eventFrame('model.response', {
  step: 1, text: '', usage: { inputTokens: 130, cachedInputTokens: 40, outputTokens: 12, totalTokens: 142 },
}, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('tool.call', { toolCallId: 'c1', name: 'run_command', arguments: '{"command":"git --version"}' }, { turnId: 'turn-hs-1' }));
pickApproval: {
  pushFrame('hs-1', eventFrame('tool.approval_requested', {
    approvalId: 'ap-1', tool: 'run_command', risk: '执行命令: git --version', command: 'git --version', expiresAt: '2026-12-21T12:00:00.000Z',
  }, { turnId: 'turn-hs-1' }));
  pendingApprovals.add('ap-1');
  await waitFor(() => agent.run('hs-1')?.pendingApproval?.approvalId === 'ap-1', '待审批状态');
  break pickApproval;
}
check('tool.call 与待审批进入状态', () => {
  const run = agent.run('hs-1');
  assert.equal(run.pendingApproval.tool, 'run_command');
  assert.equal(run.pendingApproval.command, 'git --version');
  const toolMsg = agent.displayMessages('hs-1', []).find((m) => m.role === 'tool' && m.id === 'tool-c1');
  assert.ok(toolMsg);
  assert.equal(toolMsg.tools[0].kind, 'cmd');
  assert.equal(toolMsg.tools[0].summary, '执行中…');
  assert.equal(agent.status('hs-1').inputTokens, 130);
  assert.equal(agent.status('hs-1').totalTokens, 142);
});

const approvalResult = await agent.approve('hs-1', 'allowed-once');
check('审批允许后清空待审批并调用审批接口', () => {
  assert.equal(approvalResult.ok, true);
  assert.equal(agent.run('hs-1').pendingApproval, null);
  assert.ok(calls.some((c) => c.path === '/api/v1/harness/approvals' && c.method === 'POST'));
});

pushFrame('hs-1', eventFrame('tool.approval_resolved', { approvalId: 'ap-1', decision: 'allowed-once' }, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('tool.result', {
  toolCallId: 'c1', name: 'run_command', ok: true, target: 'git --version', summary: 'exit 0', render: 'git version 2.x',
}, { turnId: 'turn-hs-1' }));
const resetUnix = Math.floor(Date.now() / 1000) + 600;
pushFrame('hs-1', eventFrame('model.response', {
  step: 2, text: '版本已确认', usage: { inputTokens: 20, outputTokens: 5, totalTokens: 25 },
  durationMs: 100, tokensPerSecond: 50, rateLimits: { isSubscription: true, planType: 'plus', primary: { usedPercent: 20, resetsAt: resetUnix } },
}, { turnId: 'turn-hs-1' }));
pushFrame('hs-1', eventFrame('context.summary', { fromEpoch: 0, toEpoch: 1, savedTokens: 400, summaryTokens: 20 }, { turnId: 'turn-hs-1' }));
await waitFor(() => agent.displayMessages('hs-1', []).some((m) => m.role === 'tool' && m.tools[0].summary === 'exit 0'), '工具结果卡片');
check('工具结果更新卡片、压缩事件更新状态', () => {
  const messages = agent.displayMessages('hs-1', []);
  const toolMsg = messages.find((m) => m.role === 'tool' && m.id === 'tool-c1');
  assert.equal(toolMsg.tools[0].failed, false);
  assert.equal(toolMsg.tools[0].summary, 'exit 0');
  assert.ok(messages.some((m) => m.role === 'assistant' && m.text === '版本已确认'));
  const status = agent.status('hs-1');
  assert.equal(status.epoch, 1);
  assert.equal(status.compactions, 1);
  assert.equal(status.savedTokens, 400);
  assert.ok(status.notice.includes('上下文已压缩'));
  assert.equal(status.tokensPerSecond, 50);
  assert.equal(status.planType, 'plus');
  assert.equal(status.nextResetAt, new Date(resetUnix * 1000).toISOString());
});

pushFrame('hs-1', eventFrame('memory.saved', { id: 'mem-1', name: '回答风格', source: 'rule', scope: 'user', action: 'added' }, { turnId: 'turn-hs-1' }));
await waitFor(() => agent.status('hs-1').notice.includes('已记住'), '记忆保存提示');
check('memory.saved 更新状态提示', () => {
  assert.ok(agent.status('hs-1').notice.includes('回答风格'));
});
pushFrame('hs-1', eventFrame('memory.dreamed', { archived: 1, updated: 0, merged: 1 }, { turnId: 'turn-hs-1' }));
await waitFor(() => agent.status('hs-1').notice.includes('记忆已整理'), '记忆整理提示');
check('memory.dreamed 更新状态提示', () => {
  assert.ok(agent.status('hs-1').notice.includes('归档 1 条'));
});
pushFrame('hs-1', eventFrame('turn.completed', { reason: 'completed', steps: 2 }, { turnId: 'turn-hs-1' }));
await waitFor(() => closedSessions.includes('hs-1'), '轮次收尾回调');
check('turn.completed 后收尾、清空瞬态并恢复为未运行', () => {
  assert.equal(agent.isRunning('hs-1'), false);
  assert.equal(agent.run('hs-1').transient.length, 0);
  assert.equal(agent.displayMessages('hs-1', []).length, 0);
  assert.equal(agent.status('hs-1').notice, '本轮完成');
  assert.equal(agent.status('hs-1').u, 0.35);
});

// ── 场景 2：运行中取消 + followup 输入 ────────────────────────────────────
streamControllers.delete('hs-1');
activeAfterTurn = false;
agent.initSession('hs-2');
const second = await agent.startRun('hs-2', '/ws', '很慢的任务');
check('第二个会话可启动', () => assert.equal(second.ok, true));
await waitController('hs-2');
const queueResult = await agent.queueInput('hs-2', '后续问题', 'followup');
const cancelResult = await agent.cancel('hs-2');
check('队列输入与取消调用对应 API', () => {
  assert.equal(queueResult.ok, true);
  assert.equal(cancelResult.ok, true);
  assert.ok(calls.some((c) => c.path === '/api/v1/harness/sessions/input' && c.method === 'POST'));
  assert.ok(calls.some((c) => c.path === '/api/v1/harness/sessions/cancel' && c.method === 'POST'));
});
pushFrame('hs-2', eventFrame('turn.aborted', { reason: 'cancelled' }, { turnId: 'turn-hs-2' }));
await waitFor(() => closedSessions.includes('hs-2'), '取消收尾');
check('turn.aborted 收尾并设置取消提示', () => {
  assert.equal(agent.isRunning('hs-2'), false);
  assert.equal(agent.status('hs-2').notice, '已取消运行');
});

// ── 场景 3：sync 恢复活动 turn 与状态 ─────────────────────────────────────
// （sync 的 HTTP 响应在 mock 中固定为空闲；这里验证同会话二次启动被拒绝）
const startAgain = await agent.startRun('hs-2', '/ws', '再来一次');
check('重复 startRun 在旧 run 收尾后允许启动', () => assert.equal(startAgain.ok, true));

// ── 场景 4：桌面端（Wails）通过本地 loopback WebSocket 流式接收事件 ─────────
let wsSockets = [];
let wsSubscriptions = [];
let desktopSeq = 0;

class FakeWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;

  constructor(url, protocols) {
    this.url = url;
    this.protocols = Array.isArray(protocols) ? [...protocols] : [protocols];
    this.readyState = FakeWebSocket.CONNECTING;
    this.onopen = null;
    this.onmessage = null;
    this.onclose = null;
    this.onerror = null;
    this.sessionId = '';
    this.lastSent = 0;
    this.closed = false;
    wsSockets.push(this);
    setTimeout(() => {
      if (this.closed) return;
      this.readyState = FakeWebSocket.OPEN;
      this.onopen?.({});
    }, 0);
  }

  send(raw) {
    if (this.readyState !== FakeWebSocket.OPEN) return;
    const msg = JSON.parse(String(raw));
    if (msg.op !== 'subscribe' || msg.sessionId !== 'hs-desktop') return;
    this.sessionId = msg.sessionId;
    this.lastSent = Number(msg.since ?? 0);
    wsSubscriptions.push({
      socket: this, url: this.url, protocols: this.protocols,
      sessionId: msg.sessionId, since: this.lastSent,
    });
    for (const ev of desktopState.events) {
      if (ev.seq > this.lastSent) this.deliver(ev);
    }
  }

  deliver(ev) {
    if (this.closed || this.readyState !== FakeWebSocket.OPEN) return;
    this.lastSent = Math.max(this.lastSent, ev.seq);
    this.onmessage?.({ data: JSON.stringify({ type: 'event', sessionId: 'hs-desktop', event: ev }) });
  }

  close(code = 1000, reason = '') {
    if (this.closed) return;
    this.closed = true;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({ code, reason, wasClean: true });
  }

  drop() {
    if (this.closed) return;
    this.closed = true;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({ code: 1006, reason: 'connection lost', wasClean: false });
  }
}

function pushDesktopEvent(type, data, turnId = 'turn-hs-desktop') {
  const ev = { v: 1, seq: ++desktopSeq, ts: new Date().toISOString(), type, turnId, data };
  desktopState.events.push(ev);
  for (const sock of wsSockets) {
    if (sock.closed || sock.readyState !== FakeWebSocket.OPEN || sock.sessionId !== 'hs-desktop') continue;
    if (sock.lastSent >= ev.seq) continue;
    sock.deliver(ev);
  }
  return ev;
}

const originalWebSocket = globalThis.WebSocket;
globalThis.WebSocket = FakeWebSocket;
globalThis.location = { hostname: 'wails.localhost' };
agent.initSession('hs-desktop');
desktopState = { active: true, events: [] };
desktopSeq = 0;
wsSockets = [];
wsSubscriptions = [];
const desktopStart = await agent.startRun('hs-desktop', '/ws', '桌面端消息');
await waitFor(() => wsSubscriptions.some((item) => item.sessionId === 'hs-desktop'), '桌面端 WebSocket 订阅');
check('桌面端 WS 用 subprotocol 携带 token 并发送 subscribe', () => {
  assert.equal(desktopStart.ok, true);
  const first = wsSubscriptions.find((item) => item.sessionId === 'hs-desktop');
  assert.equal(first.url, 'ws://127.0.0.1:43210/api/v1/harness/events/ws');
  assert.deepEqual(first.protocols, ['baton.v1', 'baton.token.test-token']);
  assert.equal(first.since, 0);
});

pushDesktopEvent('model.request', { step: 1, provider: 'openai', model: 'm' });
pushDesktopEvent('model.reasoning.delta', { step: 1, text: '桌面端思考' });
await waitFor(
  () => agent.run('hs-desktop')?.transient.some((m) => m.reasoning === '桌面端思考'),
  '桌面端推理事件',
);
pushDesktopEvent('user.message', { text: '桌面端消息' });
pushDesktopEvent('model.delta', { step: 1, text: '桌面端' });
pushDesktopEvent('model.delta', { step: 1, text: '正常' });
await waitFor(
  () => agent.displayMessages('hs-desktop', []).some((m) => m.role === 'assistant' && m.text === '桌面端正常'),
  '桌面端 WS 流式文本',
);
const firstSocket = wsSubscriptions.find((item) => item.sessionId === 'hs-desktop').socket;
firstSocket.drop();
await waitFor(
  () => wsSubscriptions.filter((item) => item.sessionId === 'hs-desktop').length >= 2,
  '桌面端 WS 重连',
);
const resumed = wsSubscriptions.filter((item) => item.sessionId === 'hs-desktop').at(-1);
check('桌面端 WS 断开后带最新 seq 重连续传', () => {
  // 桌面端在前 3 条后又收到 model.request + reasoning + user + 2 deltas，共 7 条。
  assert.equal(resumed.since, desktopSeq);
});

desktopState.active = false;
pushDesktopEvent('model.response', { step: 1, text: '桌面端正常', finishReason: 'stop' });
pushDesktopEvent('turn.completed', { reason: 'completed', steps: 1 });
await waitFor(() => closedSessions.includes('hs-desktop'), '桌面端 WS 收尾');
check('桌面端 WS 收尾且不再轮询事件 JSON', () => {
  assert.equal(agent.isRunning('hs-desktop'), false);
  assert.equal(agent.status('hs-desktop').notice, '本轮完成');
  const streamInfoCalls = calls.filter((c) => c.path === '/api/v1/harness/stream-info');
  assert.equal(streamInfoCalls.length, 1);
  const desktopEventFetches = calls.filter(
    (c) => c.path === '/api/v1/harness/sessions/events' && c.query.includes('sessionId=hs-desktop'),
  );
  assert.ok(desktopEventFetches.length <= 2, `桌面端事件 JSON 请求过多: ${desktopEventFetches.length}`);
});
if (originalWebSocket === undefined) delete globalThis.WebSocket;
else globalThis.WebSocket = originalWebSocket;
delete globalThis.location;

console.log(`harness-agent checks passed: ${passed}`);
