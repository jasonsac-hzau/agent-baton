import type { EventKind, StreamEvent } from '../../shared/event.js';
import { MAX_SUMMARY_LENGTH } from '../../shared/event.js';

export interface DshContext {
  readonly agent: string;
  readonly session: string;
  readonly seq: number;
}

export type DshOutcome =
  | { readonly kind: 'event'; readonly event: StreamEvent }
  | { readonly kind: 'drop'; readonly reason: string };

/** 宿主自己写进会话的提示语，不是用户输入 */
const HARNESS_NOISE =
  /^\s*(Time sampled while preparing turn|<system-reminder>|Summary of the conversation so far)/u;

const TOOL_KIND: Record<string, EventKind> = {
  pwsh: 'cmd',
  bash: 'cmd',
  shell: 'cmd',
  read: 'read',
  read_image: 'read',
  grep: 'read',
  glob: 'read',
  edit: 'mod',
  write: 'mod',
  apply_patch: 'mod',
};

const SKIP_TOOLS = new Set(['present', 'list_agents', 'job_kill', 'job_output', 'skill', 'subagent']);

function clip(value: string, max = MAX_SUMMARY_LENGTH): string {
  const flat = value.replace(/\s+/gu, ' ').trim();
  return Array.from(flat).slice(0, max).join('');
}

function textOf(blocks: unknown): string {
  if (!Array.isArray(blocks)) return '';
  const parts: string[] = [];
  for (const block of blocks) {
    if (typeof block === 'string') {
      parts.push(block);
      continue;
    }
    if (typeof block === 'object' && block !== null) {
      const record = block as Record<string, unknown>;
      if (record.type === 'text' && typeof record.text === 'string') parts.push(record.text);
    }
  }
  return parts.join('\n').trim();
}

function parseArguments(raw: unknown): Record<string, unknown> {
  if (typeof raw === 'string') {
    try {
      const parsed: unknown = JSON.parse(raw);
      return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, unknown>) : {};
    } catch {
      return {};
    }
  }
  return typeof raw === 'object' && raw !== null ? (raw as Record<string, unknown>) : {};
}

/**
 * 从命令链里取第一个真实可执行名。
 * 需要跳过三类包装：目录切换（cd）、变量赋值（`$py = '...'`、`FOO=bar`）、回显（echo）。
 */
function primaryCommand(command: string): string {
  const firstLine = command.split('\n')[0] ?? command;
  for (const segment of firstLine.split(/&&|\|\||;/u)) {
    const trimmed = segment.trim().replace(/^\$?[A-Za-z_][\w]*\s*=\s*/u, '');
    const word = trimmed.split(/\s+/u)[0] ?? '';
    if (word.length === 0 || word.startsWith('"') || word.startsWith("'")) continue;
    if (word.includes('=')) continue;
    if (['cd', 'set', 'export', 'echo'].includes(word.toLowerCase())) continue;
    return clip(word, 24);
  }
  return clip(firstLine, 24);
}

function makeEvent(
  ctx: DshContext,
  kind: EventKind,
  ts: string,
  target: string,
  summary: string,
  ref: string,
): DshOutcome {
  return {
    kind: 'event',
    event: {
      seq: ctx.seq,
      ts,
      kind,
      target,
      summary: summary.slice(0, MAX_SUMMARY_LENGTH),
      ref,
      agent: ctx.agent,
      session: ctx.session,
    },
  };
}

function mapToolCall(record: Record<string, unknown>, ctx: DshContext, ts: string): DshOutcome {
  const data = (record.data ?? {}) as Record<string, unknown>;
  const name = typeof data.name === 'string' ? data.name : '';
  if (name.length === 0) return { kind: 'drop', reason: 'tool-without-name' };
  if (SKIP_TOOLS.has(name)) return { kind: 'drop', reason: `skip-tool:${name}` };

  const kind = TOOL_KIND[name];
  if (kind === undefined) return { kind: 'drop', reason: `unmapped-tool:${name}` };

  const args = parseArguments(data.arguments);
  const ref = typeof data.callId === 'string' ? `call:${data.callId.slice(0, 8)}` : '';

  if (kind === 'cmd') {
    const command = typeof args.command === 'string' ? args.command : '';
    const description = typeof args.description === 'string' ? args.description : '';
    if (command.length === 0) return { kind: 'drop', reason: 'cmd-without-command' };
    return makeEvent(ctx, 'cmd', ts, primaryCommand(command), clip(description), ref);
  }

  const path = typeof args.path === 'string' ? args.path : typeof args.file_path === 'string' ? args.file_path : '';
  const pattern = typeof args.pattern === 'string' ? args.pattern : '';
  const target = path.length > 0 ? clip(path, 48) : clip(pattern, 24);

  if (kind === 'mod') {
    return makeEvent(ctx, 'mod', ts, target, '', ref);
  }
  return makeEvent(ctx, 'read', ts, target, '', ref);
}

export function mapDshRecord(raw: unknown, ctx: DshContext): DshOutcome {
  if (typeof raw !== 'object' || raw === null) return { kind: 'drop', reason: 'not-object' };
  const record = raw as Record<string, unknown>;
  const type = typeof record.type === 'string' ? record.type : '';
  const time = typeof record.time === 'number' ? record.time : Date.now();
  const ts = new Date(time).toISOString();
  const data = (record.data ?? {}) as Record<string, unknown>;

  switch (type) {
    case 'user/message': {
      const text = textOf(data.content);
      if (text.length === 0) return { kind: 'drop', reason: 'empty-user-message' };
      // dsh 会把内部采样提示当成用户消息写进会话，它不是人说的话，聊天视图里必须剔除
      if (HARNESS_NOISE.test(text)) return { kind: 'drop', reason: 'harness-noise' };
      const outcome = makeEvent(ctx, 'ask', ts, '', clip(text), '');
      if (outcome.kind !== 'event') return outcome;
      // 聊天视图需要全文；摘要仍供列表与搜索使用
      return { kind: 'event', event: { ...outcome.event, content: text } };
    }
    case 'assistant/message': {
      const message = (data.message ?? {}) as Record<string, unknown>;
      const text = textOf(message.content);
      if (text.length === 0) return { kind: 'drop', reason: 'assistant-message-without-text' };
      const outcome = makeEvent(ctx, 'reply', ts, '', clip(text), '');
      if (outcome.kind !== 'event') return outcome;
      return { kind: 'event', event: { ...outcome.event, content: text } };
    }
    case 'tool/call':
      return mapToolCall(record, ctx, ts);
    case 'tool/result':
    case 'turn/start':
    case 'turn/end':
    case 'step/start':
    case 'step/end':
    case 'workspace/changes':
    case 'session':
      return { kind: 'drop', reason: `structural:${type}` };
    default:
      return { kind: 'drop', reason: `unmapped-type:${type}` };
  }
}
