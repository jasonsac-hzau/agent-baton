import { open, stat } from 'node:fs/promises';
import { createParseState, ingestLines, type ParseState } from '../adapters/workbuddy/parser.js';
import type { ParseOptions } from '../adapters/workbuddy/parser.js';

/**
 * 会话文件的增量读取缓存。
 *
 * 面板每 3 秒轮询一次，而会话文件在真实使用中会长到 10MB 以上：
 * 每轮全量重解析要 1.7–3.5 秒，单线程 Node 会把后续请求全部堵住，
 * 表现为「点发送卡几秒」「目标应用连预览都发卡」。
 *
 * 这里按字节游标只读新增部分，未变化时直接返回缓存，代价降到 0。
 */
interface CacheEntry {
  /** 已处理到的绝对字节偏移（最后一个完整换行之后） */
  offset: number;
  mtimeMs: number;
  state: ParseState;
}

const MAX_CACHED_FILES = 4;
const cache = new Map<string, CacheEntry>();

function evictIfNeeded(): void {
  while (cache.size > MAX_CACHED_FILES) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) return;
    cache.delete(oldest);
  }
}

/** 读取自 offset 起的新增字节，返回完整行（丢弃末尾不完整行） */
async function readNewLines(
  filePath: string,
  offset: number,
  size: number,
): Promise<{ lines: string[]; consumed: number }> {
  const length = size - offset;
  if (length <= 0) return { lines: [], consumed: 0 };

  const handle = await open(filePath, 'r');
  try {
    const buffer = Buffer.allocUnsafe(length);
    const { bytesRead } = await handle.read(buffer, 0, length, offset);
    const chunk = buffer.subarray(0, bytesRead);
    const lastNewline = chunk.lastIndexOf(0x0a);
    if (lastNewline === -1) return { lines: [], consumed: 0 };

    const text = chunk.subarray(0, lastNewline + 1).toString('utf8');
    return { lines: text.split('\n'), consumed: lastNewline + 1 };
  } finally {
    await handle.close();
  }
}

export interface SessionReadResult {
  readonly state: ParseState;
  /** 本次是否真的读了磁盘（用于观测缓存命中率） */
  readonly parsedBytes: number;
}

export async function readSessionIncremental(
  filePath: string,
  options: ParseOptions,
): Promise<SessionReadResult> {
  const info = await stat(filePath);
  const cached = cache.get(filePath);

  // 文件被截断或替换（轮转）：游标失效，重新全量
  if (cached !== undefined && info.size >= cached.offset) {
    if (info.size === cached.offset) {
      return { state: cached.state, parsedBytes: 0 };
    }
    const { lines, consumed } = await readNewLines(filePath, cached.offset, info.size);
    if (consumed > 0) {
      ingestLines(lines.slice(0, -1), cached.state, options, cached.state.totalLines);
      cached.offset += consumed;
      cached.mtimeMs = info.mtimeMs;
    }
    return { state: cached.state, parsedBytes: consumed };
  }

  const state = createParseState();
  const { lines, consumed } = await readNewLines(filePath, 0, info.size);
  if (consumed > 0) {
    ingestLines(lines.slice(0, -1), state, options, 0);
  }
  cache.set(filePath, { offset: consumed, mtimeMs: info.mtimeMs, state });
  evictIfNeeded();
  return { state, parsedBytes: consumed };
}

/** 测试与诊断用：清空缓存 */
export function clearSessionCache(): void {
  cache.clear();
}
