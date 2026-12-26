/**
 * 本软件 Harness 的 agent 运行控制器：SSE 事件流、流式文本、工具卡片、审批、取消、
 * 上下文状态（u / token / 压缩）。不直接操作 DOM，由 app.ts 通过 getter 渲染。
 */

import {
  apiHarnessApproval, apiHarnessCancel, apiHarnessEvents, apiHarnessInput,
  apiHarnessRun, streamHarnessEvents, isDesktop,
} from './api.js';
import { streamHarnessEventsWS } from './harness-ws.js';
import type { HarnessEvent, HarnessLayerTokens, HarnessUsage, Message, MessageTool } from './types.js';

export interface HarnessPendingApproval {
  approvalId: string;
  tool: string;
  risk: string;
  command?: string;
  expiresAt?: string;
  submitting?: boolean;
}

export interface HarnessStatus {
  u: number;
  level: string;
  epoch: number;
  estimatedInputTokens: number;
  usableTokens: number;
  contextWindow: number;
  layers: HarnessLayerTokens[];
  inputTokens: number;
  outputTokens: number;
  cachedInputTokens: number;
  totalTokens: number;
  compactions: number;
  savedTokens: number;
  tokensPerSecond: number;
  durationMs: number;
  planType: string;
  nextResetAt: string;
  notice: string;
  error: string;
}

export interface HarnessRun {
  sessionId: string;
  turnId: string;
  startSeq: number;
  running: boolean;
  abort: AbortController | null;
  transient: Message[];
  pendingApproval: HarnessPendingApproval | null;
  finalizing: boolean;
}

export interface HarnessAgentOptions {
  /** 每次状态或流式内容变化时回调（可能很频繁，调用方应自行节流渲染）。 */
  onUpdate: (sessionId: string) => void;
  /** 一轮（或 followup 子轮）结束、服务端空闲时回调；调用方刷新会话列表与消息投影。 */
  onTurnClosed: (sessionId: string) => void;
  toast: (message: string) => void;
}

function emptyStatus(): HarnessStatus {
  return {
    u: 0, level: 'ok', epoch: 0, estimatedInputTokens: 0, usableTokens: 0, contextWindow: 0, layers: [],
    inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, totalTokens: 0, compactions: 0, savedTokens: 0,
    tokensPerSecond: 0, durationMs: 0, planType: '', nextResetAt: '',
    notice: '', error: '',
  };
}

export function formatTokens(value: number): string {
  const n = Number.isFinite(value) ? value : 0;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}m`;
  if (n >= 10_000) return `${Math.round(n / 1000)}k`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(Math.round(n));
}

function toolKindFor(name: string): string {
  if (name === 'run_command') return 'cmd';
  if (['read_file', 'list_files', 'search_files', 'search_content'].includes(name)) return 'read';
  if (['edit_file', 'apply_patch', 'write_file'].includes(name)) return 'mod';
  return name;
}

function toolEntryFromResult(ev: HarnessEvent): MessageTool {
  const data = ev.data ?? {};
  const name = String(data.name ?? 'tool');
  const ok = data.ok !== false;
  const target = String(data.target || data.summary || name).slice(0, 80);
  let summary = String(data.summary || '').slice(0, 80);
  if (summary === '') summary = ok ? '完成' : String(data.error || '失败').slice(0, 80);
  return { kind: toolKindFor(name), target, summary, failed: !ok };
}

function applyUsage(status: HarnessStatus, usage: HarnessUsage): void {
  status.inputTokens = usage.inputTokens ?? 0;
  status.outputTokens = usage.outputTokens ?? 0;
  status.cachedInputTokens = usage.cachedInputTokens ?? 0;
  status.totalTokens = usage.totalTokens ?? 0;
  status.compactions = usage.compactions ?? 0;
  status.savedTokens = usage.compactionSavedTokens ?? 0;
}

function applyEventToStatus(status: HarnessStatus, ev: HarnessEvent, live: boolean): void {
  const data = ev.data ?? {};
  switch (ev.type) {
    case 'turn.started':
      if (live) {
        status.error = '';
        status.notice = '';
      }
      break;
    case 'metrics.checkpoint':
      status.u = Number(data.u ?? 0);
      status.level = String(data.level ?? 'ok');
      status.epoch = Number(data.epoch ?? status.epoch ?? 0);
      status.estimatedInputTokens = Number(data.estimatedInputTokens ?? 0);
      status.usableTokens = Number(data.usableTokens ?? 0);
      status.contextWindow = Number(data.contextWindow ?? 0);
      if (Array.isArray(data.layers)) {
        status.layers = data.layers
          .filter((item: any) => item && typeof item.layer === 'string')
          .map((item: any) => ({ layer: String(item.layer), tokens: Number(item.tokens ?? 0) }));
      }
      status.error = '';
      break;
    case 'model.response': {
      if (typeof data.tokensPerSecond === 'number') status.tokensPerSecond = data.tokensPerSecond;
      if (typeof data.durationMs === 'number') status.durationMs = data.durationMs;
      if (live && data.usage && typeof data.usage === 'object') {
        const usage = data.usage as Record<string, any>;
        status.inputTokens += Number(usage.inputTokens ?? 0);
        status.outputTokens += Number(usage.outputTokens ?? 0);
        status.cachedInputTokens += Number(usage.cachedInputTokens ?? 0);
        status.totalTokens += Number(usage.totalTokens ?? 0);
        if (!status.totalTokens) status.totalTokens = status.inputTokens + status.outputTokens;
      }
      if (data.rateLimits && typeof data.rateLimits === 'object') {
        const rl = data.rateLimits as Record<string, any>;
        if (rl.isSubscription || rl.planType) {
          if (rl.planType) status.planType = String(rl.planType);
          const resets: number[] = [];
          for (const key of ['primary', 'secondary']) {
            const win = rl[key];
            if (win && typeof win.resetsAt === 'number' && win.resetsAt > 0) resets.push(win.resetsAt);
          }
          if (resets.length > 0) {
            const at = Math.min(...resets) * 1000;
            if (at > Date.now() - 60000) status.nextResetAt = new Date(at).toISOString();
          }
        }
      }
      break;
    }
    case 'context.summary': {
      const toEpoch = Number(data.toEpoch ?? 0);
      const saved = Number(data.savedTokens ?? 0);
      if (toEpoch > 0) status.epoch = toEpoch;
      status.notice = `上下文已压缩（epoch ${toEpoch || status.epoch}），节省 ${formatTokens(saved)} tokens`;
      if (live) {
        status.compactions += 1;
        status.savedTokens += saved;
      }
      break;
    }
    case 'context.reset': {
      const toEpoch = Number(data.toEpoch ?? 0);
      if (toEpoch > 0) status.epoch = toEpoch;
      status.notice = data.reason === 'overflow_fresh_window'
        ? `上下文溢出：已重置为新窗口（epoch ${toEpoch || status.epoch}）`
        : `上下文已恢复（epoch ${toEpoch || status.epoch}）`;
      break;
    }
    case 'context.trim': {
      const toEpoch = Number(data.toEpoch ?? 0);
      if (toEpoch > 0) status.epoch = toEpoch;
      status.notice = '上下文溢出：已丢弃最旧消息以适配窗口';
      break;
    }
    case 'turn.completed':
      status.notice = data.reason === 'awaiting_user' ? 'Harness 正在等待你的回答' : '本轮完成';
      status.error = '';
      break;
    case 'turn.aborted':
      status.notice = '已取消运行';
      break;
    case 'turn.failed':
      status.error = String(data.error || data.reason || '运行失败');
      if (typeof data.resetAt === 'string' && data.resetAt !== '') status.nextResetAt = data.resetAt;
      break;
    case 'tool.approval_requested':
      status.notice = `等待审批：${String(data.tool ?? '')}`;
      break;
    case 'tool.approval_resolved':
      if (status.notice.startsWith('等待审批')) status.notice = '';
      break;
    case 'memory.saved':
      status.notice = `已记住：${String(data.name || data.id || '')}`;
      break;
    case 'memory.dreamed':
      status.notice = `记忆已整理：归档 ${Number(data.archived ?? 0)} 条，更新 ${Number(data.updated ?? 0)} 条`;
      break;
    default:
      break;
  }
}

export class HarnessAgent {
  private opts: HarnessAgentOptions;
  private since: Record<string, number> = {};
  private statuses: Record<string, HarnessStatus> = {};
  private runs: Record<string, HarnessRun> = {};
  private clock = Date.now();

  constructor(opts: HarnessAgentOptions) {
    this.opts = opts;
  }

  private nextTS(): string {
    this.clock = Math.max(Date.now(), this.clock + 1);
    return new Date(this.clock).toISOString();
  }

  private statusFor(sessionId: string): HarnessStatus {
    if (this.statuses[sessionId] === undefined) this.statuses[sessionId] = emptyStatus();
    return this.statuses[sessionId];
  }

  status(sessionId: string): HarnessStatus | undefined {
    return this.statuses[sessionId];
  }

  run(sessionId: string): HarnessRun | undefined {
    return this.runs[sessionId];
  }

  isRunning(sessionId: string): boolean {
    return Boolean(this.runs[sessionId]?.running);
  }

  sinceOf(sessionId: string): number {
    return this.since[sessionId] ?? 0;
  }

  /** 新建会话时初始化空状态与游标。 */
  initSession(sessionId: string): void {
    if (this.since[sessionId] === undefined) this.since[sessionId] = 0;
    if (this.statuses[sessionId] === undefined) this.statuses[sessionId] = emptyStatus();
  }

  /** 展开展示消息：服务端投影 + 当前运行中的瞬态消息（流式文本/工具卡片/乐观用户消息）。 */
  displayMessages(sessionId: string, base: Message[]): Message[] {
    const run = this.runs[sessionId];
    if (run !== undefined && run.transient.length > 0) return base.concat(run.transient);
    return base;
  }

  /** 与服务端同步：读取事件（since=0）恢复游标、用量、状态、待审批；若仍有活动 turn 则重连事件流。 */
  async sync(sessionId: string): Promise<void> {
    let res;
    try {
      res = await apiHarnessEvents(sessionId, 0);
    } catch {
      return;
    }
    if (!res.ok || res.data === undefined) return;
    const data = res.data;
    this.since[sessionId] = Math.max(this.since[sessionId] ?? 0, data.lastSeq);
    const status = emptyStatus();
    applyUsage(status, data.usage);
    let pending: HarnessPendingApproval | null = null;
    for (const ev of data.events) {
      applyEventToStatus(status, ev, false);
      const payload = ev.data ?? {};
      if (ev.type === 'tool.approval_requested') {
        pending = {
          approvalId: String(payload.approvalId ?? ''),
          tool: String(payload.tool ?? ''),
          risk: String(payload.risk ?? ''),
          command: typeof payload.command === 'string' && payload.command !== '' ? payload.command : undefined,
          expiresAt: typeof payload.expiresAt === 'string' && payload.expiresAt !== '' ? payload.expiresAt : undefined,
          submitting: false,
        };
      } else if (ev.type === 'tool.approval_resolved' && pending !== null && pending.approvalId === String(payload.approvalId ?? '')) {
        pending = null;
      }
    }
    // 若没有活动 turn，历史结束 notice 保留（本轮完成等）；若有活动 turn，清掉旧 notice/error。
    if (data.active) {
      status.notice = pending !== null ? `等待审批：${pending.tool}` : '';
      status.error = '';
    }
    this.statuses[sessionId] = status;
    const existing = this.runs[sessionId];
    if (data.active && data.activeTurnId) {
      if (existing === undefined || !existing.running) {
        this.runs[sessionId] = {
          sessionId, turnId: data.activeTurnId, startSeq: this.since[sessionId] ?? 0,
          running: true, abort: null, transient: [], pendingApproval: pending, finalizing: false,
        };
        this.startStream(sessionId);
      } else {
        if (existing.turnId === '') existing.turnId = data.activeTurnId;
        if (existing.pendingApproval === null && pending !== null) existing.pendingApproval = pending;
        if (existing.abort === null) this.startStream(sessionId);
      }
    } else if (existing !== undefined && existing.running) {
      existing.running = false;
      existing.finalizing = false;
      if (existing.abort !== null) {
        existing.abort.abort();
        existing.abort = null;
      }
      existing.transient = [];
      existing.pendingApproval = null;
    }
    this.opts.onUpdate(sessionId);
  }

  /** 放弃某会话的前端运行状态（如会话被删除）。 */
  forget(sessionId: string): void {
    const run = this.runs[sessionId];
    if (run?.abort) run.abort.abort();
    delete this.runs[sessionId];
    delete this.statuses[sessionId];
    delete this.since[sessionId];
  }

  /** 启动一轮真实运行；provider/model 为可选的本次模型选择。返回失败时调用方负责提示。 */
  async startRun(
    sessionId: string, workspace: string, text: string,
    selection?: { provider?: string; model?: string },
  ): Promise<{ ok: boolean; error?: string }> {
    const existing = this.runs[sessionId];
    if (existing !== undefined && existing.running) {
      return { ok: false, error: '该会话已有 turn 正在运行' };
    }
    if (this.since[sessionId] === undefined || this.statuses[sessionId] === undefined) {
      await this.sync(sessionId);
    }
    const startSeq = this.since[sessionId] ?? 0;
    const status = this.statusFor(sessionId);
    status.error = '';
    status.notice = '';
    const optimistic: Message = {
      id: `local-u-${Date.now()}`, role: 'user', agent: 'user', ts: this.nextTS(), text, tools: [],
    };
    const run: HarnessRun = {
      sessionId, turnId: '', startSeq, running: true, abort: null,
      transient: [optimistic], pendingApproval: null, finalizing: false,
    };
    this.runs[sessionId] = run;
    this.opts.onUpdate(sessionId);

    let res;
    try {
      res = await apiHarnessRun({
        sessionId, workspace, text,
        provider: selection?.provider || undefined,
        model: selection?.model || undefined,
      });
    } catch (err) {
      res = { ok: false, status: 0, error: err instanceof Error ? err.message : String(err) } as any;
    }
    if (!res.ok || res.data === undefined) {
      run.running = false;
      delete this.runs[sessionId];
      status.error = res.error ?? '启动运行失败';
      this.opts.onUpdate(sessionId);
      return { ok: false, error: status.error };
    }
    run.turnId = res.data.turnId;
    this.startStream(sessionId);
    return { ok: true };
  }

  /** 运行中追加输入（默认 followup：当前轮结束后开启下一轮）。 */
  async queueInput(sessionId: string, text: string, kind = 'followup'): Promise<{ ok: boolean; error?: string }> {
    const res = await apiHarnessInput(sessionId, text, kind);
    if (!res.ok) return { ok: false, error: res.error ?? '加入队列失败' };
    return { ok: true };
  }

  async cancel(sessionId: string): Promise<{ ok: boolean; error?: string }> {
    const run = this.runs[sessionId];
    if (run === undefined || !run.running || run.turnId === '') return { ok: false, error: '当前没有正在运行的 turn' };
    const res = await apiHarnessCancel(sessionId, run.turnId);
    if (!res.ok) return { ok: false, error: res.error ?? '取消失败' };
    return { ok: true };
  }

  async approve(sessionId: string, decision: 'allowed-once' | 'rejected' | 'always'): Promise<{ ok: boolean; error?: string }> {
    const run = this.runs[sessionId];
    const pending = run?.pendingApproval;
    if (run === undefined || pending === undefined || pending === null) return { ok: false, error: '没有待处理的审批' };
    if (pending.submitting) return { ok: false, error: '正在提交审批' };
    pending.submitting = true;
    this.opts.onUpdate(sessionId);
    const res = await apiHarnessApproval(sessionId, pending.approvalId, decision);
    if (!res.ok) {
      pending.submitting = false;
      if (res.status === 409) run.pendingApproval = null;
      this.opts.onUpdate(sessionId);
      return { ok: false, error: res.error ?? '提交审批失败' };
    }
    run.pendingApproval = null;
    this.opts.onUpdate(sessionId);
    return { ok: true };
  }

  private handleEvent(sessionId: string, ev: HarnessEvent): void {
    const status = this.statusFor(sessionId);
    applyEventToStatus(status, ev, true);
    const run = this.runs[sessionId];
    if (run !== undefined && run.running) {
      if (ev.seq <= run.startSeq) {
        this.opts.onUpdate(sessionId);
        return;
      }
      if (ev.type === 'turn.started' && ev.turnId) run.turnId = ev.turnId;
      const data = ev.data ?? {};
      const stepMessage = (step: number): Message => {
        const id = `stream-${run.turnId}-${step}`;
        let message = run.transient.find((item) => item.id === id);
        if (message === undefined) {
          message = { id, role: 'assistant', agent: 'harness', ts: this.nextTS(), text: '', reasoning: '', tools: [] };
          run.transient.push(message);
        }
        return message;
      };
      switch (ev.type) {
        case 'model.request': {
          // 首 token 前：先放出占位消息，由渲染层显示「模型正在响应…」。
          const message = stepMessage(Number(data.step ?? 0));
          if (message.text === '' && (message.reasoning ?? '') === '') message.pending = true;
          break;
        }
        case 'model.reasoning.delta': {
          const delta = String(data.text ?? '');
          if (delta !== '') {
            const message = stepMessage(Number(data.step ?? 0));
            message.reasoning = `${message.reasoning ?? ''}${delta}`;
            message.pending = false;
          }
          break;
        }
        case 'model.delta': {
          const delta = String(data.text ?? '');
          if (delta !== '') {
            const message = stepMessage(Number(data.step ?? 0));
            message.text += delta;
            message.pending = false;
          }
          break;
        }
        case 'model.response': {
          const step = Number(data.step ?? 0);
          const text = String(data.text ?? '');
          const reasoning = String(data.reasoning ?? '');
          const intermediate = Array.isArray(data.toolCalls) && data.toolCalls.length > 0;
          const id = `stream-${run.turnId}-${step}`;
          let existing = run.transient.find((item) => item.id === id);
          if (text !== '' || reasoning !== '') {
            if (existing === undefined) {
              existing = { id, role: 'assistant', agent: 'harness', ts: this.nextTS(), text: '', reasoning: '', tools: [] };
              run.transient.push(existing);
            }
            if (text !== '') existing.text = text;
            if (reasoning !== '') existing.reasoning = reasoning;
            existing.pending = false;
            existing.intermediate = intermediate;
          } else if (existing !== undefined) {
            if (existing.text === '' && (existing.reasoning ?? '') === '') {
              run.transient = run.transient.filter((item) => item.id !== id);
            } else {
              existing.pending = false;
              existing.intermediate = intermediate;
            }
          }
          break;
        }
        case 'tool.call': {
          const callId = String(data.toolCallId ?? '');
          const name = String(data.name ?? 'tool');
          let target = name;
          try {
            const args = JSON.parse(String(data.arguments ?? '{}')) as Record<string, any>;
            const candidate = args.path ?? args.command ?? args.query ?? args.name ?? args.question ?? '';
            if (typeof candidate === 'string' && candidate.trim() !== '') target = candidate.trim().slice(0, 80);
          } catch {
            /* 参数解析失败时用工具名 */
          }
          if (!run.transient.some((item) => item.id === `tool-${callId}`)) {
            run.transient.push({
              id: `tool-${callId}`, role: 'tool', agent: 'harness', ts: this.nextTS(), text: '',
              tools: [{ kind: toolKindFor(name), target, summary: '执行中…', failed: false }],
            });
          }
          break;
        }
        case 'tool.result': {
          const callId = String(data.toolCallId ?? '');
          const entry = toolEntryFromResult(ev);
          const id = `tool-${callId}`;
          const existing = run.transient.find((item) => item.id === id);
          if (existing !== undefined) existing.tools = [entry];
          else run.transient.push({ id, role: 'tool', agent: 'harness', ts: this.nextTS(), text: '', tools: [entry] });
          break;
        }
        case 'tool.approval_requested': {
          run.pendingApproval = {
            approvalId: String(data.approvalId ?? ''),
            tool: String(data.tool ?? ''),
            risk: String(data.risk ?? ''),
            command: typeof data.command === 'string' && data.command !== '' ? data.command : undefined,
            expiresAt: typeof data.expiresAt === 'string' && data.expiresAt !== '' ? data.expiresAt : undefined,
            submitting: false,
          };
          break;
        }
        case 'tool.approval_resolved': {
          if (run.pendingApproval !== null && run.pendingApproval.approvalId === String(data.approvalId ?? '')) {
            run.pendingApproval = null;
          }
          break;
        }
        case 'turn.completed':
        case 'turn.failed':
        case 'turn.aborted':
          void this.finalizeTurn(sessionId, ev);
          break;
        default:
          break;
      }
    }
    this.opts.onUpdate(sessionId);
  }

  private async finalizeTurn(sessionId: string, ev: HarnessEvent): Promise<void> {
    const run = this.runs[sessionId];
    if (run === undefined || !run.running || run.finalizing) return;
    run.finalizing = true;
    const data = ev.data ?? {};
    if (ev.type === 'turn.failed') {
      this.opts.toast(`Harness 运行失败：${String(data.error || data.reason || '未知错误')}`);
    } else if (ev.type === 'turn.aborted') {
      this.opts.toast('已取消运行');
    }
    // 检查是否还有 followup 队列（服务端可能已开启下一轮）。
    let stillActive = false;
    try {
      const check = await apiHarnessEvents(sessionId, this.since[sessionId] ?? 0);
      if (check.ok && check.data !== undefined) {
        this.since[sessionId] = Math.max(this.since[sessionId] ?? 0, check.data.lastSeq);
        applyUsage(this.statusFor(sessionId), check.data.usage);
        stillActive = Boolean(check.data.active && check.data.activeTurnId);
        if (stillActive && check.data.activeTurnId) run.turnId = check.data.activeTurnId;
      }
    } catch {
      stillActive = false;
    }
    if (stillActive) {
      run.finalizing = false;
      run.transient = [];
      run.pendingApproval = null;
      this.opts.onUpdate(sessionId);
      this.opts.onTurnClosed(sessionId);
      return;
    }
    run.running = false;
    run.finalizing = false;
    run.transient = [];
    run.pendingApproval = null;
    if (run.abort !== null) {
      run.abort.abort();
      run.abort = null;
    }
    this.opts.onUpdate(sessionId);
    this.opts.onTurnClosed(sessionId);
  }

  private startStream(sessionId: string): void {
    const run = this.runs[sessionId];
    if (run === undefined || !run.running || run.abort !== null) return;
    const controller = new AbortController();
    run.abort = controller;
    const signal = controller.signal;
    const desktop = isDesktop();

    const closeRun = (): void => {
      run.running = false;
      run.transient = [];
      run.pendingApproval = null;
      if (run.abort !== null) {
        run.abort.abort();
        run.abort = null;
      }
      this.opts.onUpdate(sessionId);
      this.opts.onTurnClosed(sessionId);
    };

    const consume = (ev: HarnessEvent): void => {
      const last = this.since[sessionId] ?? 0;
      if (ev.seq <= last) return;
      this.since[sessionId] = ev.seq;
      this.handleEvent(sessionId, ev);
    };

    const pollOnce = async (): Promise<'closed' | 'active' | 'error'> => {
      try {
        const res = await apiHarnessEvents(sessionId, this.since[sessionId] ?? 0);
        if (!res.ok || res.data === undefined) return 'error';
        for (const ev of res.data.events) consume(ev);
        if (!res.data.active && run.running && !run.finalizing) {
          closeRun();
          return 'closed';
        }
        return 'active';
      } catch {
        return 'error';
      }
    };

    void (async () => {
      let streamBroken = false;
      let failures = 0;
      while (!signal.aborted && run.running) {
        if (desktop) {
          // 桌面端：本地 loopback WebSocket 推送（ADR-046）。断开/失败后用最新
          // since 重连，服务端从事件日志重放补齐；连续失败才报错停止。
          const since = this.since[sessionId] ?? 0;
          try {
            await streamHarnessEventsWS(sessionId, since, consume, signal, () => { failures = 0; });
          } catch {
            if (signal.aborted) break;
            failures += 1;
            if (failures >= 6) {
              this.statusFor(sessionId).error = '连接事件流失败，请刷新重试';
              run.running = false;
              run.transient = [];
              this.opts.onUpdate(sessionId);
              break;
            }
            await new Promise((resolve) => setTimeout(resolve, Math.min(800, 250 * failures)));
            continue;
          }
          if (signal.aborted || !run.running) break;
          await new Promise((resolve) => setTimeout(resolve, 250));
          continue;
        }
        const since = this.since[sessionId] ?? 0;
        try {
          if (streamBroken) throw new Error('poll-fallback');
          await streamHarnessEvents(sessionId, since, consume, signal);
          failures = 0;
        } catch {
          if (signal.aborted) break;
          streamBroken = true;
          failures += 1;
        }
        if (signal.aborted || !run.running) break;
        if (streamBroken) {
          const status = await pollOnce();
          if (status === 'closed') break;
          failures = status === 'error' ? failures + 1 : 0;
          if (failures >= 6) {
            this.statusFor(sessionId).error = '连接事件流失败，请刷新重试';
            run.running = false;
            run.transient = [];
            this.opts.onUpdate(sessionId);
            break;
          }
          await new Promise((resolve) => setTimeout(resolve, status === 'error' ? 800 : 180));
        } else {
          await new Promise((resolve) => setTimeout(resolve, 250));
        }
      }
    })();
  }
}

export function createHarnessAgent(opts: HarnessAgentOptions): HarnessAgent {
  return new HarnessAgent(opts);
}
