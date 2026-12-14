import { open, readFile } from 'node:fs/promises';
import type { EventKind, StreamEvent } from '../../shared/event.js';
import { MAX_SUMMARY_LENGTH } from '../../shared/event.js';
import type { ParseStats } from '../workbuddy/parser.js';
import type { DatalensSession } from './locator.js';

/**
 * CaDt-DataLens 的会话正文是追加式 JSONL，只有三类记录：
 *   { t: 'header', id, title, workspace, createdAt }   —— 首行
 *   { t: 'msg', m: { role, content, ts, ... } }        —— 消息（user/assistant/tool）
 *   { t: 'truncate', keep }                            —— 压缩标记
 *
 * `truncate` 只影响模型上下文重建，不产生新内容；面板是只读展示，忽略即可，
 * 代价是可能看到已被压缩掉的历史消息。
 */
const TOOL_KIND: Record<string, EventKind> = {
  run_command: 'cmd',
  background_command: 'cmd',
  browser_navigate: 'cmd',
  browser_click: 'cmd',
  browser_wait: 'cmd',
  edit_file: 'mod',
  write_file: 'mod',
  apply_patch: 'mod',
  read_file: 'read',
  list_dir: 'read',
  glob: 'read',
  search_text: 'read',
  browser_screenshot: 'read',
  browser_evaluate: 'read',
};

const SKIP_TOOLS = new Set(['ask_user', 'app_control', 'start_timer', 'skill_use', 'todo_write']);

interface CacheEntry {
  offset: number;
  events: StreamEvent[];
  stats: MutableStats;
}

interface MutableStats {
  totalLines: number;
  failedJson: number;
  dropped: number;
  byKind: Record<string, number>;
  dropReasons: Record<string, number>;
}

const cache = new Map<string, CacheEntry>();
const MAX_CACHED = 4;

export interface DatalensWatchResult {
  readonly events: readonly StreamEvent[];
  readonly stats: ParseStats;
  readonly sessionPath: string;
  readonly sessionId: string;
  readonly title: string;
  readonly parsedBytes: number;
}

function bump(map: Record<string, number>, key: string): void {
  map[key] = (map[key] ?? 0) + 1;
}

function clip(value: string, max = MAX_SUMMARY_LENGTH): string {
  const flat = value.replace(/\s+/gu, ' ').trim();
  return Array.from(flat).slice(0, max).join('');
}

/** 命令链取第一个可执行名，跳过 cd/set 一类包装 */
function primaryCommand(command: string): string {
  const firstLine = command.split('\n')[0] ?? command;
  for (const segment of firstLine.split(/&&|\|\||;/u)) {
    const word = segment.trim().replace(/^\$?[A-Za-z_][\w]*\s*=\s*/u, '').split(/\s+/u)[0] ?? '';
    if (word.length === 0 || word.startsWith('"') || word.startsWith("'") || word.includes('=')) continue;
    if (['cd', 'set', 'export', 'echo'].includes(word.toLowerCase())) continue;
    return clip(word, 24);
  }
  return clip(firstLine, 24);
}

function event(
  ctx: { agent: string; session: string; seq: number },
  kind: EventKind,
  ts: number,
  target: string,
  summary: string,
  content?: string,
): StreamEvent {
  return {
    seq: ctx.seq,
    ts: new Date(Number.isFinite(ts) ? ts : Date.now()).toISOString(),
    kind,
    target,
    summary: summary.slice(0, MAX_SUMMARY_LENGTH),
    ref: '',
    agent: ctx.agent,
    session: ctx.session,
    ...(content === undefined ? {} : { content }),
  };
}

type Outcome = { kind: 'event'; event: StreamEvent } | { kind: 'drop'; reason: string };

function mapToolMessage(
  m: Record<string, unknown>,
  ctx: { agent: string; session: string; seq: number },
  ts: number,
): Outcome {
  const name = typeof m.name === 'string' ? m.name : '';
  if (name.length === 0) return { kind: 'drop', reason: 'tool-without-name' };
  if (SKIP_TOOLS.has(name)) return { kind: 'drop', reason: `skip-tool:${name}` };

  const kind = TOOL_KIND[name];
  if (kind === undefined) return { kind: 'drop', reason: `unmapped-tool:${name}` };

  const args = (typeof m.arguments === 'object' && m.arguments !== null ? m.arguments : {}) as Record<string, unknown>;
  const content = typeof m.content === 'string' ? m.content : '';
  const status = typeof m.status === 'string' ? m.status : '';

  if (kind === 'cmd') {
    const command = typeof args.command === 'string' ? args.command : '';
    const target = command.length > 0 ? primaryCommand(command) : name;
    return { kind: 'event', event: event(ctx, 'cmd', ts, target, status) };
  }

  const path = typeof args.path === 'string' ? args.path : '';
  const query = typeof args.query === 'string' ? args.query : '';
  const target = path.length > 0 ? clip(path, 48) : query.length > 0 ? clip(query, 24) : name;
  if (kind === 'mod') {
    return { kind: 'event', event: event(ctx, 'mod', ts, target, status) };
  }
  return { kind: 'event', event: event(ctx, 'read', ts, target, status) };
}

function mapRecord(raw: unknown, ctx: { agent: string; session: string; seq: number }): Outcome {
  if (typeof raw !== 'object' || raw === null) return { kind: 'drop', reason: 'not-object' };
  const record = raw as Record<string, unknown>;
  const type = typeof record.t === 'string' ? record.t : '';

  // header/truncate/turn/tool/approval 都是结构性记录：正文内容已包含在 msg 里，
  // 单独再映射会和 msg 重复计数，因此统一按结构丢弃。
  if (['header', 'truncate', 'turn', 'tool', 'approval', 'meta'].includes(type)) {
    return { kind: 'drop', reason: `structural:${type}` };
  }
  if (type !== 'msg') return { kind: 'drop', reason: `unmapped-type:${type}` };

  const m = (typeof record.m === 'object' && record.m !== null ? record.m : {}) as Record<string, unknown>;
  const role = typeof m.role === 'string' ? m.role : '';
  const ts = typeof m.ts === 'number' ? m.ts : Date.now();
  const content = typeof m.content === 'string' ? m.content : '';

  if (role === 'user') {
    if (content.trim().length === 0) return { kind: 'drop', reason: 'empty-user-message' };
    return { kind: 'event', event: event(ctx, 'ask', ts, '', clip(content)) };
  }
  if (role === 'assistant') {
    if (content.trim().length === 0) return { kind: 'drop', reason: 'empty-assistant-message' };
    const firstLine = content.split('\n')[0] ?? content;
    return { kind: 'event', event: event(ctx, 'reply', ts, '', clip(firstLine), content) };
  }
  if (role === 'tool') return mapToolMessage(m, ctx, ts);
  return { kind: 'drop', reason: `unknown-role:${role}` };
}

async function readTitle(metaPath: string): Promise<string> {
  try {
    const parsed: unknown = JSON.parse(await readFile(metaPath, 'utf8'));
    if (typeof parsed === 'object' && parsed !== null) {
      const title = (parsed as Record<string, unknown>).title;
      if (typeof title === 'string') return title;
    }
  } catch {
    /* meta 缺失不影响正文 */
  }
  return '';
}

export async function parseDatalensSession(
  session: DatalensSession,
  options: { readonly agent: string; readonly limit?: number | undefined },
): Promise<DatalensWatchResult> {
  let entry = cache.get(session.logPath);
  if (entry !== undefined && session.size < entry.offset) {
    cache.delete(session.logPath);
    entry = undefined;
  }
  if (entry === undefined) {
    entry = { offset: 0, events: [], stats: { totalLines: 0, failedJson: 0, dropped: 0, byKind: {}, dropReasons: {} } };
  }

  const from = entry.offset;
  let parsedBytes = 0;
  if (session.size > from) {
    const handle = await open(session.logPath, 'r');
    try {
      const length = session.size - from;
      const buffer = Buffer.allocUnsafe(length);
      const { bytesRead } = await handle.read(buffer, 0, length, from);
      const chunk = buffer.subarray(0, bytesRead).toString('utf8');
      const lastNewline = chunk.lastIndexOf('\n');
      if (lastNewline >= 0) {
        const complete = chunk.slice(0, lastNewline);
        for (const line of complete.split('\n')) {
          if (line.trim().length === 0) continue;
          entry.stats.totalLines += 1;
          let raw: unknown;
          try {
            raw = JSON.parse(line);
          } catch {
            entry.stats.failedJson += 1;
            bump(entry.stats.dropReasons, 'invalid-json');
            continue;
          }
          const outcome = mapRecord(raw, {
            agent: options.agent,
            session: session.sessionId,
            seq: entry.stats.totalLines,
          });
          if (outcome.kind === 'event') {
            entry.events.push(outcome.event);
            bump(entry.stats.byKind, outcome.event.kind);
          } else {
            entry.stats.dropped += 1;
            bump(entry.stats.dropReasons, outcome.reason);
          }
        }
        parsedBytes = Buffer.byteLength(complete, 'utf8') + 1;
        entry.offset = from + parsedBytes;
      }
    } finally {
      await handle.close();
    }
  }

  cache.set(session.logPath, entry);
  while (cache.size > MAX_CACHED) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    cache.delete(oldest);
  }

  const sorted = [...entry.events].sort((a, b) => (a.ts === b.ts ? a.seq - b.seq : a.ts.localeCompare(b.ts)));
  const events = options.limit !== undefined && sorted.length > options.limit
    ? sorted.slice(sorted.length - options.limit)
    : sorted;

  return {
    events,
    sessionPath: session.logPath,
    sessionId: session.sessionId,
    title: session.title || (await readTitle(session.metaPath)),
    parsedBytes,
    stats: {
      totalLines: entry.stats.totalLines,
      parsed: entry.events.length,
      failedJson: entry.stats.failedJson,
      dropped: entry.stats.dropped,
      byKind: entry.stats.byKind,
      dropReasons: entry.stats.dropReasons,
    },
  };
}

export function clearDatalensCache(): void {
  cache.clear();
}
