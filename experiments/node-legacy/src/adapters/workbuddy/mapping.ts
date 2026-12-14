import { basename, sep } from 'node:path';
import { SECRET_PATTERNS, type EventKind, type StreamEvent } from '../../shared/event.js';
import { toRelativePosix } from '../../domain/path.js';

const WRITE_TOOLS = new Set(['Edit', 'Write', 'MultiEdit', 'NotebookEdit', 'apply_patch']);
const CMD_TOOLS = new Set(['Bash', 'Shell', 'run_command']);
const READ_TOOLS = new Set(['Read', 'Glob', 'Grep', 'LS', 'WebFetch', 'WebSearch']);
const ASK_TOOLS = new Set(['AskUserQuestion']);

/** 明确丢弃的记录类型，理由见 docs/20-spec/EVENT-MODEL.md §4 */
const DROPPED_TYPES: Record<string, string> = {
  'function_call_result': 'result-of-call',
  'file-history-snapshot': 'duplicate-of-write',
  'session-meta': 'session-metadata',
  'acp-terminal-state': 'terminal-noise',
  'context-usage': 'budget-signal',
  'ai-title': 'session-title',
};

/** dec 只保留有决策意味的句子，避免把「现在写 parser.ts」这类过程碎句当结论 */
const DECISION_MARKERS =
  /决定|改用|不采用|否决|保留|方案|结论|因为|权衡|取舍|定为|不再|所以|应该|建议|宁可|不如|意味着|根因|问题在|必须/u;
const MIN_DECISION_LENGTH = 12;
/**
 * 只保留「用户意图 / 拍板」类句子。
 * 实测放宽到通用决策词后，会把文档草稿与代码片段误判成结论（准确率约 20%），
 * agent 的推理过程属于它的私事，信息流只关心用户决定了什么。
 */
const USER_INTENT = /用户(决定|要求|决策|希望|想要|明确|批准|确认)|需求是|目标是|要求是|验收标准/u;

export interface MapOptions {
  /**
   * 是否把推理片段识别为 dec 事件。
   * 默认关闭：规则识别准确率约 60-70%，放进「一眼看清」的信息流会造成噪音。
   * 决策信息应走事实层（capture + 人工确认），而不是信息流。
   */
  readonly includeDecisions: boolean;
}

export interface RecordContext {
  readonly rootPath: string;
  readonly agent: string;
  readonly session: string;
  readonly seq: number;
}

export type MapOutcome =
  | { readonly kind: 'event'; readonly event: StreamEvent }
  | { readonly kind: 'drop'; readonly reason: string };

export function kindForTool(name: string): EventKind | null {
  if (WRITE_TOOLS.has(name)) return 'mod';
  if (CMD_TOOLS.has(name)) return 'cmd';
  if (READ_TOOLS.has(name)) return 'read';
  if (ASK_TOOLS.has(name)) return 'ask';
  return null;
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null;
}

function parseArguments(raw: unknown): Record<string, unknown> | null {
  if (typeof raw !== 'string') return asRecord(raw);
  try {
    return asRecord(JSON.parse(raw));
  } catch {
    return null;
  }
}

function extractText(blocks: unknown): string {
  if (!Array.isArray(blocks)) return '';
  for (const block of blocks) {
    const record = asRecord(block);
    if (record === null) continue;
    if (typeof record.text === 'string' && record.text.length > 0) return record.text;
  }
  return '';
}

function toIso(timestamp: unknown): string | null {
  if (typeof timestamp === 'number' && Number.isFinite(timestamp)) {
    return new Date(timestamp).toISOString();
  }
  if (typeof timestamp === 'string') {
    const parsed = new Date(timestamp);
    return Number.isNaN(parsed.getTime()) ? null : parsed.toISOString();
  }
  return null;
}

/** 用户消息里常混入 system-reminder 等注入块，展示前剥离 */
function stripSystemBlocks(text: string): string {
  return text
    .replace(/<([a-z][a-z0-9-]*)[^>]*>[\s\S]*?<\/\1>/giu, ' ')
    .replace(/<[^>]+>/gu, ' ')
    .trim();
}

function clean(value: string, max: number): string {
  const oneLine = value.replace(/\s+/gu, ' ').trim();
  const chars = Array.from(oneLine);
  return chars.length > max ? `${chars.slice(0, max).join('')}…` : oneLine;
}

function containsSecret(value: string): boolean {
  return SECRET_PATTERNS.some((pattern) => pattern.test(value));
}

function relativeOrBase(rootPath: string, filePath: string): string {
  const normalized = filePath.split(sep).join('/');
  const relative = toRelativePosix(rootPath, normalized);
  return relative ?? basename(normalized);
}

/**
 * 取命令链里第一个真正的可执行名，跳过 cd / export 这类前缀包装。
 * `cd "x" && python - <<'PY'` → `python`
 */
function primaryCommandName(command: string): string {
  const firstLine = command.split('\n')[0] ?? command;
  for (const segment of firstLine.split(/&&|\|\||;/u)) {
    const word = segment.trim().split(/\s+/u)[0] ?? '';
    if (word.length === 0 || word.startsWith('"') || word.startsWith("'")) continue;
    if (word === 'cd' || word === 'export' || word === 'echo' || word === 'set') continue;
    return word.slice(0, 24);
  }
  return clean(firstLine, 24);
}

interface Target {
  readonly path: string;
  readonly label: string;
}

function resolveTarget(args: Record<string, unknown>, rootPath: string): Target {
  const filePath = typeof args.file_path === 'string' ? args.file_path : undefined;
  if (filePath !== undefined && filePath.length > 0) {
    const path = relativeOrBase(rootPath, filePath);
    return { path, label: basename(path) };
  }
  const command = typeof args.command === 'string' ? args.command : undefined;
  if (command !== undefined && command.length > 0) {
    const label = primaryCommandName(command);
    return { path: label, label };
  }
  const query = typeof args.query === 'string' ? args.query : undefined;
  if (query !== undefined && query.length > 0) {
    const label = clean(query, 40);
    return { path: label, label };
  }
  return { path: '', label: '' };
}

function makeEvent(
  ctx: RecordContext,
  kind: EventKind,
  ts: string,
  target: Target,
  summary: string,
  ref: string,
): MapOutcome {
  if (containsSecret(summary) || containsSecret(target.path)) {
    return { kind: 'drop', reason: 'secret-pattern' };
  }
  return {
    kind: 'event',
    event: {
      seq: ctx.seq,
      ts,
      kind,
      target: target.path,
      summary: summary.length > 0 ? summary : '',
      ref,
      agent: ctx.agent,
      session: ctx.session,
    },
  };
}

function mapToolCall(
  record: Record<string, unknown>,
  ctx: RecordContext,
  ts: string,
): MapOutcome {
  const toolName = typeof record.name === 'string' ? record.name : '';
  const eventKind = kindForTool(toolName);
  if (eventKind === null) {
    return { kind: 'drop', reason: `unmapped-tool:${toolName}` };
  }

  const args = parseArguments(record.arguments) ?? {};
  const target = resolveTarget(args, ctx.rootPath);
  const description = typeof args.description === 'string' ? args.description : '';
  // mod 的目标已是路径，摘要再重复文件名没有信息量；有 description 时优先用它
  const summary = description.length > 0 ? clean(description, 60) : '';

  const ref = typeof record.id === 'string' ? `id:${record.id.slice(0, 8)}` : '';
  return makeEvent(ctx, eventKind, ts, target, summary, ref);
}

/**
 * 从推理文本里挑出用户意图句。
 * 严格模式：必须命中 USER_INTENT，且不是 Markdown 标题、表格行、代码行。
 */
function pickDecisionSentence(text: string): string {
  const candidates: string[] = [];
  for (const part of text.split(/[。；;!?！？\n]/u)) {
    const sentence = stripSystemBlocks(part).trim();
    if (Array.from(sentence).length < MIN_DECISION_LENGTH) continue;
    if (/^(#|\||-{3,}|```|[-*]\s|\d+\.\s|const |function |import |export )/u.test(sentence)) continue;
    if (/[：:，,]$/u.test(sentence)) continue;
    if (!USER_INTENT.test(sentence)) continue;
    candidates.push(sentence);
  }
  return candidates[0] ?? '';
}

function mapReasoning(
  record: Record<string, unknown>,
  ctx: RecordContext,
  ts: string,
): MapOutcome {
  const text = extractText(record.rawContent) || extractText(record.content);
  if (text.length === 0) return { kind: 'drop', reason: 'empty-reasoning' };

  const picked = pickDecisionSentence(text);
  if (picked.length === 0) return { kind: 'drop', reason: 'reasoning-not-decision' };

  const ref = typeof record.id === 'string' ? `id:${record.id.slice(0, 8)}` : '';
  return makeEvent(ctx, 'dec', ts, { path: '', label: '' }, clean(picked, 60), ref);
}

function mapMessage(
  record: Record<string, unknown>,
  ctx: RecordContext,
  ts: string,
): MapOutcome {
  const role = typeof record.role === 'string' ? record.role : '';
  const cleaned = stripSystemBlocks(extractText(record.content));
  if (cleaned.length === 0) return { kind: 'drop', reason: 'empty-message-after-strip' };

  const ref = typeof record.id === 'string' ? `id:${record.id.slice(0, 8)}` : '';
  const empty: Target = { path: '', label: '' };

  if (role === 'user') {
    // 用户消息保留全文：聊天视图直接用，摘要仍供列表/搜索使用
    const outcome = makeEvent(ctx, 'ask', ts, empty, clean(cleaned, 60), ref);
    if (outcome.kind !== 'event') return outcome;
    return { kind: 'event', event: { ...outcome.event, content: cleaned } };
  }
  if (role === 'assistant') {
    const firstSentence = cleaned.split(/[。；\n]/u)[0] ?? cleaned;
    const outcome = makeEvent(ctx, 'reply', ts, empty, clean(firstSentence, 60), ref);
    if (outcome.kind !== 'event') return outcome;
    return { kind: 'event', event: { ...outcome.event, content: cleaned } };
  }
  return { kind: 'drop', reason: `unknown-role:${role}` };
}

export function mapRecord(
  raw: unknown,
  ctx: RecordContext,
  options: MapOptions = { includeDecisions: false },
): MapOutcome {
  const record = asRecord(raw);
  if (record === null) return { kind: 'drop', reason: 'not-an-object' };

  const type = typeof record.type === 'string' ? record.type : '';
  const droppedReason = DROPPED_TYPES[type];
  if (droppedReason !== undefined) return { kind: 'drop', reason: droppedReason };

  const ts = toIso(record.timestamp);
  if (ts === null) return { kind: 'drop', reason: 'invalid-timestamp' };

  switch (type) {
    case 'function_call':
      return mapToolCall(record, ctx, ts);
    case 'reasoning':
      if (!options.includeDecisions) return { kind: 'drop', reason: 'decisions-disabled' };
      return mapReasoning(record, ctx, ts);
    case 'message':
      return mapMessage(record, ctx, ts);
    default:
      return { kind: 'drop', reason: `unknown-type:${type}` };
  }
}
