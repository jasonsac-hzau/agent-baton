import type { AgentKey, Channel, ChannelCapabilities, ChannelEvent, SendInput, SendResult } from '../../ports/channel.js';
import { AcpTransport } from './transport.js';

/**
 * ACP 通道：Baton 作为 client，`codebuddy --acp` 作为 agent。
 *
 * `session/prompt` 是长请求（挂到 agent 跑完整轮），所以**不等待它返回**——
 * 立即返回 `accepted`，回复通过 `subscribe` 的 delta 事件流回。这样 HTTP 请求
 * 不会被几十秒的执行卡住。
 */

const PROMPT_TIMEOUT_MS = 10 * 60 * 1000;
const INIT_TIMEOUT_MS = 15_000;
const SESSION_TIMEOUT_MS = 20_000;

export interface AcpChannelOptions {
  readonly agent: AgentKey;
  readonly cwd: string;
  readonly command?: string | undefined;
  readonly args?: readonly string[] | undefined;
}

export function createAcpChannel(options: AcpChannelOptions): Channel {
  const transport = new AcpTransport({
    command: options.command ?? 'codebuddy',
    args: options.args ?? ['--acp'],
    cwd: options.cwd,
  });

  const listeners = new Set<(event: ChannelEvent) => void>();
  const capabilities: ChannelCapabilities = { send: true, stream: true, cancel: true };
  const now = (): string => new Date().toISOString();

  let sessionId: string | null = null;
  let ready: Promise<void> | null = null;
  let inFlight = false;

  const emit = (event: ChannelEvent): void => {
    for (const listener of listeners) {
      try {
        listener(event);
      } catch {
        /* 单个订阅者抛错不能影响其它订阅者 */
      }
    }
  };

  transport.onNotification((msg) => {
    if (msg.method !== 'session/update') return;
    const params = msg.params as { update?: Record<string, unknown> } | undefined;
    const update = params?.update;
    if (update === undefined) return;

    const kind = update.sessionUpdate;
    if (kind === 'agent_message_chunk') {
      const content = update.content as { text?: string } | undefined;
      if (typeof content?.text === 'string') {
        emit({ kind: 'delta', agent: options.agent, sessionId, at: now(), text: content.text });
      }
      return;
    }
    if (kind === 'agent_thought_chunk') {
      const content = update.content as { text?: string } | undefined;
      if (typeof content?.text === 'string') {
        emit({ kind: 'status', agent: options.agent, sessionId, at: now(), text: content.text, detail: { thought: true } });
      }
      return;
    }
    if (kind === 'tool_call' || kind === 'tool_call_update') {
      emit({
        kind: 'status',
        agent: options.agent,
        sessionId,
        at: now(),
        detail: { tool: update.title ?? update.toolCallId ?? 'tool' },
      });
    }
  });

  // agent 反向请求：权限确认必须响应，否则对方一直挂等
  transport.onRequest((msg, id) => {
    if (msg.method !== 'session/request_permission') {
      transport.respond(id, { error: { code: -32601, message: 'method not found' } });
      return;
    }
    const params = msg.params as { options?: Array<{ optionId?: string; kind?: string }> } | undefined;
    const choices = params?.options ?? [];
    // 安全默认：优先选 reject 类选项。不替用户批准任何工具执行——
    // 批准属于用户决策，Baton 不该静默代劳。
    const reject =
      choices.find((item) => typeof item.kind === 'string' && item.kind.startsWith('reject')) ??
      choices[choices.length - 1];
    if (typeof reject?.optionId === 'string') {
      transport.respond(id, { outcome: { outcome: 'selected', optionId: reject.optionId } });
      emit({ kind: 'status', agent: options.agent, sessionId, at: now(), text: '已拒绝工具执行（安全默认）' });
    } else {
      transport.respond(id, { outcome: { outcome: 'cancelled' } });
    }
  });

  async function ensureSession(): Promise<void> {
    if (ready !== null) return ready;
    ready = (async () => {
      await transport.start();

      const init = (await transport.request(
        'initialize',
        {
          protocolVersion: 1,
          clientCapabilities: { fs: { readTextFile: true, writeTextFile: true }, terminal: true },
        },
        INIT_TIMEOUT_MS,
      )) as { protocolVersion?: number };

      if (init.protocolVersion !== 1) {
        throw new Error(`ACP 协议版本不匹配：${String(init.protocolVersion)}`);
      }

      const created = (await transport.request(
        'session/new',
        { cwd: options.cwd, mcpServers: [] },
        SESSION_TIMEOUT_MS,
      )) as { sessionId?: string };

      if (typeof created.sessionId !== 'string' || created.sessionId.length === 0) {
        throw new Error('session/new 未返回 sessionId');
      }
      sessionId = created.sessionId;
    })();

    try {
      await ready;
    } catch (error) {
      ready = null; // 失败允许下次重试，不留半死的 promise
      throw error instanceof Error ? error : new Error(String(error));
    }
  }

  return {
    kind: 'acp',
    agent: options.agent,
    capabilities: () => capabilities,

    async send(input: SendInput): Promise<SendResult> {
      await ensureSession();
      if (sessionId === null) throw new Error('ACP 会话未就绪');
      if (inFlight) throw new Error('目标正在执行上一轮，请先取消或等待完成');

      inFlight = true;
      const activeSession = sessionId;
      emit({ kind: 'status', agent: options.agent, sessionId: activeSession, at: now(), text: '已投递' });

      // 不 await：prompt 会挂到 agent 跑完，等待会卡死 HTTP 请求
      void transport
        .request(
          'session/prompt',
          { sessionId: activeSession, prompt: [{ type: 'text', text: input.text }] },
          PROMPT_TIMEOUT_MS,
        )
        .then((result) => {
          const stop = (result as { stopReason?: string }).stopReason ?? 'end_turn';
          emit({ kind: 'done', agent: options.agent, sessionId: activeSession, at: now(), detail: { stopReason: stop } });
        })
        .catch((error: unknown) => {
          emit({
            kind: 'error',
            agent: options.agent,
            sessionId: activeSession,
            at: now(),
            text: error instanceof Error ? error.message : String(error),
          });
        })
        .finally(() => {
          inFlight = false;
        });

      return { mode: 'acp', accepted: true, sessionId: activeSession, chars: input.text.length };
    },

    subscribe(listener: (event: ChannelEvent) => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },

    async cancel(): Promise<void> {
      if (sessionId === null) return;
      transport.notify('session/cancel', { sessionId });
      inFlight = false;
    },

    async close(): Promise<void> {
      listeners.clear();
      await transport.close();
    },
  };
}
