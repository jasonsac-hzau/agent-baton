import { createReadStream } from 'node:fs';
import { createInterface } from 'node:readline';
import type { StreamEvent } from '../../shared/event.js';
import { isOk } from '../../domain/result.js';
import type { Result } from '../../domain/result.js';
import { mapRecord } from './mapping.js';

export interface ParseStats {
  readonly totalLines: number;
  readonly parsed: number;
  readonly failedJson: number;
  readonly dropped: number;
  readonly byKind: Record<string, number>;
  readonly dropReasons: Record<string, number>;
}

export interface ParseResult {
  readonly events: readonly StreamEvent[];
  readonly stats: ParseStats;
}

export interface ParseOptions {
  readonly rootPath: string;
  readonly agent: string;
  readonly session: string;
  /** 只保留最后 N 条事件，统计仍按全量计算 */
  readonly limit?: number | undefined;
  /** 是否输出推理类 dec 事件，默认关闭 */
  readonly includeDecisions?: boolean | undefined;
}

function bump(map: Record<string, number>, key: string): void {
  map[key] = (map[key] ?? 0) + 1;
}

/** 可增量累积的解析状态：增量读取时复用同一份，避免重复解析整份文件 */
export interface ParseState {
  events: StreamEvent[];
  totalLines: number;
  failedJson: number;
  dropped: number;
  byKind: Record<string, number>;
  dropReasons: Record<string, number>;
}

export function createParseState(): ParseState {
  return {
    events: [],
    totalLines: 0,
    failedJson: 0,
    dropped: 0,
    byKind: {},
    dropReasons: {},
  };
}

/** 把若干行并入状态。startLineNo 为这些行之前已处理的行数 */
export function ingestLines(
  lines: readonly string[],
  state: ParseState,
  options: ParseOptions,
  startLineNo: number,
): void {
  let lineNo = startLineNo;

  for (const line of lines) {
    lineNo += 1;
    state.totalLines += 1;
    const trimmed = line.trim();
    if (trimmed.length === 0) continue;

    let raw: unknown;
    try {
      raw = JSON.parse(trimmed);
    } catch {
      state.failedJson += 1;
      bump(state.dropReasons, 'invalid-json');
      continue;
    }

    const outcome = mapRecord(
      raw,
      {
        rootPath: options.rootPath,
        agent: options.agent,
        session: options.session,
        seq: lineNo,
      },
      { includeDecisions: options.includeDecisions === true },
    );

    if (outcome.kind === 'event') {
      state.events.push(outcome.event);
      bump(state.byKind, outcome.event.kind);
    } else {
      state.dropped += 1;
      bump(state.dropReasons, outcome.reason);
    }
  }
}

/** 按时间排序并截断，返回可直接消费的事件数组 */
export function finalizeEvents(
  state: ParseState,
  limit?: number | undefined,
): readonly StreamEvent[] {
  const sorted = [...state.events].sort((a, b) =>
    a.ts === b.ts ? a.seq - b.seq : a.ts.localeCompare(b.ts),
  );
  return limit !== undefined && sorted.length > limit
    ? sorted.slice(sorted.length - limit)
    : sorted;
}

/** 逐行流式解析，避免大文件一次性载入内存 */
export async function parseSessionFile(
  filePath: string,
  options: ParseOptions,
): Promise<ParseResult> {
  const state = createParseState();
  const reader = createInterface({
    input: createReadStream(filePath, 'utf8'),
    crlfDelay: Number.POSITIVE_INFINITY,
  });

  const batch: string[] = [];
  for await (const line of reader) {
    batch.push(line);
    if (batch.length >= 512) {
      ingestLines(batch, state, options, state.totalLines);
      batch.length = 0;
    }
  }
  if (batch.length > 0) ingestLines(batch, state, options, state.totalLines);

  const events = finalizeEvents(state, options.limit);
  return {
    events,
    stats: {
      totalLines: state.totalLines,
      parsed: state.events.length,
      failedJson: state.failedJson,
      dropped: state.dropped,
      byKind: state.byKind,
      dropReasons: state.dropReasons,
    },
  };
}

/** 便于调用方判断解析是否可用 */
export function assertParseable(result: Result<ParseResult>): ParseResult {
  if (!isOk(result)) throw new Error(result.error.message);
  return result.data;
}
