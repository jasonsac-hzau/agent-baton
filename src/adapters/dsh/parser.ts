import { resolve } from 'node:path';
import type { ParseStats } from '../workbuddy/parser.js';
import type { StreamEvent } from '../../shared/event.js';
import { readFrames } from './frames.js';
import { mapDshRecord } from './mapping.js';
import { requireSession, type DshSession } from './locator.js';
import { ok, type Result } from '../../domain/result.js';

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

export interface DshWatchResult {
  readonly events: readonly StreamEvent[];
  readonly stats: ParseStats;
  readonly sessionPath: string;
  readonly sessionId: string;
  /** 本次实际解码的字节数，0 表示命中缓存 */
  readonly parsedBytes: number;
}

function bump(map: Record<string, number>, key: string): void {
  map[key] = (map[key] ?? 0) + 1;
}

/** 按帧增量解析：dsh 每次追加都是一个新 zstd 帧，只解码新增部分 */
export async function parseDshSession(
  session: DshSession,
  options: { readonly agent: string; readonly limit?: number | undefined },
): Promise<DshWatchResult> {
  let entry = cache.get(session.path);
  if (entry !== undefined && session.size < entry.offset) {
    // 文件被替换或轮转：重建
    cache.delete(session.path);
    entry = undefined;
  }
  if (entry === undefined) {
    entry = {
      offset: 0,
      events: [],
      stats: { totalLines: 0, failedJson: 0, dropped: 0, byKind: {}, dropReasons: {} },
    };
  }

  const from = entry.offset;
  const { lines, nextOffset } = await readFrames(session.path, from, session.size);
  const parsedBytes = nextOffset - from;

  if (parsedBytes > 0) {
    for (const line of lines) {
      entry.stats.totalLines += 1;
      let raw: unknown;
      try {
        raw = JSON.parse(line);
      } catch {
        entry.stats.failedJson += 1;
        bump(entry.stats.dropReasons, 'invalid-json');
        continue;
      }
      const outcome = mapDshRecord(raw, {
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
    entry.offset = nextOffset;
  }

  cache.set(session.path, entry);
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
    sessionPath: session.path,
    sessionId: session.sessionId,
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

export async function watchDsh(
  rootPath: string,
  options: { readonly limit?: number | undefined } = {},
): Promise<Result<DshWatchResult>> {
  const found = requireSession(resolve(rootPath));
  if (!found.ok) return found;

  const result = await parseDshSession(found.data, { agent: 'dsh', limit: options.limit });
  return ok(result);
}

export function clearDshCache(): void {
  cache.clear();
}
