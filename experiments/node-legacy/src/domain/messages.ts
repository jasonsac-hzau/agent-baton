import type { EventKind, StreamEvent } from '../shared/event.js';

/**
 * 消息级投影：把「事件流」压成「聊天记录」。
 *
 * 与 `turns.ts` 的区别：轮次用于复盘（一轮 = 一个 ask 起），消息用于聊天界面
 * （一条提问 / 一条回复 / 一张工具卡片）。两者都从同一份事件派生，互不依赖。
 *
 * 连续的工具事件合并成一张卡片：真实会话里有 172 次文件写入，逐条铺开无法阅读。
 */

const TOOL_KINDS = new Set<EventKind>(['mod', 'cmd', 'read']);
const FAILURE_HINTS = /失败|错误|error|failed|✗|exit code [1-9]/iu;
const MAX_TOOLS_PER_CARD = 40;

export interface ChatTool {
  readonly kind: EventKind;
  readonly target: string;
  readonly summary: string;
  readonly failed: boolean;
}

export interface ChatMessage {
  readonly id: string;
  readonly role: 'user' | 'assistant' | 'tool';
  readonly agent: string;
  readonly ts: string;
  readonly text: string;
  readonly tools: readonly ChatTool[];
}

export interface MessageInput {
  readonly agent: string;
  readonly events: readonly StreamEvent[];
}

export interface MessageResult {
  readonly messages: readonly ChatMessage[];
  readonly hasMore: boolean;
  /** 本次结果里最后一条消息的时间，供下次 since 使用 */
  readonly cursor: string;
}

function toTool(event: StreamEvent): ChatTool {
  return {
    kind: event.kind,
    target: event.target,
    summary: event.summary,
    failed: event.kind === 'cmd' && FAILURE_HINTS.test(event.summary),
  };
}

/** 单个 agent 的事件 → 消息；连续工具事件合并，其余按条映射 */
function projectAgent(input: MessageInput): ChatMessage[] {
  const out: ChatMessage[] = [];
  let pending: ChatTool[] = [];
  let pendingTs = '';

  const flush = (): void => {
    if (pending.length === 0) return;
    out.push({
      id: `t-${input.agent}-${pendingTs}-${out.length}`,
      role: 'tool',
      agent: input.agent,
      ts: pendingTs,
      text: '',
      tools: pending.slice(0, MAX_TOOLS_PER_CARD),
    });
    pending = [];
  };

  for (const event of input.events) {
    if (TOOL_KINDS.has(event.kind)) {
      if (pending.length === 0) pendingTs = event.ts;
      pending.push(toTool(event));
      continue;
    }
    flush();

    if (event.kind === 'ask') {
      out.push({
        id: `u-${input.agent}-${event.seq}`,
        role: 'user',
        agent: input.agent,
        ts: event.ts,
        text: event.content ?? event.summary,
        tools: [],
      });
      continue;
    }
    if (event.kind === 'reply') {
      out.push({
        id: `a-${input.agent}-${event.seq}`,
        role: 'assistant',
        agent: input.agent,
        ts: event.ts,
        text: event.content ?? event.summary,
        tools: [],
      });
    }
  }
  flush();
  return out;
}

/** 合并多个 agent，按时间排序，支持 before 游标与 limit 截断 */
export function buildMessages(
  inputs: readonly MessageInput[],
  options: { limit: number; before?: string | undefined; since?: string | undefined },
): MessageResult {
  const merged: ChatMessage[] = [];
  for (const input of inputs) merged.push(...projectAgent(input));

  merged.sort((a, b) => (a.ts === b.ts ? a.id.localeCompare(b.id) : a.ts.localeCompare(b.ts)));

  const before = options.before;
  const since = options.since;
  const scoped =
    before === undefined || before.length === 0
      ? merged
      : merged.filter((message) => message.ts < before);

  // since 是「只要更新的」：增量轮询用，避免每次重传整段历史
  const fresh =
    since === undefined || since.length === 0
      ? scoped
      : scoped.filter((message) => message.ts > since);

  const hasMore = since === undefined && fresh.length > options.limit;
  const messages = hasMore ? fresh.slice(fresh.length - options.limit) : fresh;
  const cursor = messages[messages.length - 1]?.ts ?? (since ?? '');
  return { messages, hasMore, cursor };
}
