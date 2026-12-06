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

/** 逐行流式解析，避免大文件一次性载入内存 */
export async function parseSessionFile(
  filePath: string,
  options: ParseOptions,
): Promise<ParseResult> {
  const events: StreamEvent[] = [];
  const byKind: Record<string, number> = {};
  const dropReasons: Record<string, number> = {};
  let totalLines = 0;
  let failedJson = 0;
  let dropped = 0;

  const reader = createInterface({
    input: createReadStream(filePath, 'utf8'),
    crlfDelay: Number.POSITIVE_INFINITY,
  });

  for await (const line of reader) {
    totalLines += 1;
    const trimmed = line.trim();
    if (trimmed.length === 0) continue;

    let raw: unknown;
    try {
      raw = JSON.parse(trimmed);
    } catch {
      failedJson += 1;
      bump(dropReasons, 'invalid-json');
      continue;
    }

    const outcome = mapRecord(
      raw,
      {
        rootPath: options.rootPath,
        agent: options.agent,
        session: options.session,
        seq: totalLines,
      },
      { includeDecisions: options.includeDecisions === true },
    );

    if (outcome.kind === 'event') {
      events.push(outcome.event);
      bump(byKind, outcome.event.kind);
    } else {
      dropped += 1;
      bump(dropReasons, outcome.reason);
    }
  }

  events.sort((a, b) => (a.ts === b.ts ? a.seq - b.seq : a.ts.localeCompare(b.ts)));
  const limited =
    options.limit !== undefined && events.length > options.limit
      ? events.slice(events.length - options.limit)
      : events;

  return {
    events: limited,
    stats: {
      totalLines,
      parsed: events.length,
      failedJson,
      dropped,
      byKind,
      dropReasons,
    },
  };
}

/** 便于调用方判断解析是否可用 */
export function assertParseable(result: Result<ParseResult>): ParseResult {
  if (!isOk(result)) throw new Error(result.error.message);
  return result.data;
}
