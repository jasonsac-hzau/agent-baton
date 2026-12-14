import { open } from 'node:fs/promises';
import { zstdDecompressSync } from 'node:zlib';

const MAGIC = Buffer.from([0x28, 0xb5, 0x2f, 0xfd]);

export interface FrameReadResult {
  readonly lines: string[];
  /** 下次读取的起点：停在最后一个完整帧之后 */
  readonly nextOffset: number;
  readonly frames: number;
}

/**
 * dsh 的会话文件是**多帧拼接**的 zstd：每次追加都会新增一个独立帧。
 * 一次性 `zstdDecompressSync` 只能拿到第一帧（实测 9.8MB 文件只解出 1 行），
 * 因此必须按 magic 拆分逐帧解压。
 */
export async function readFrames(filePath: string, fromOffset: number, toOffset?: number): Promise<FrameReadResult> {
  const handle = await open(filePath, 'r');
  try {
    const stat = await handle.stat();
    const end = Math.min(toOffset ?? stat.size, stat.size);
    const start = Math.max(0, Math.min(fromOffset, end));
    const length = end - start;
    if (length <= 0) return { lines: [], nextOffset: start, frames: 0 };

    const buffer = Buffer.allocUnsafe(length);
    const { bytesRead } = await handle.read(buffer, 0, length, start);
    const chunk = buffer.subarray(0, bytesRead);

    const offsets: number[] = [];
    let cursor = chunk.indexOf(MAGIC);
    while (cursor !== -1) {
      offsets.push(cursor);
      cursor = chunk.indexOf(MAGIC, cursor + 4);
    }
    if (offsets.length === 0) return { lines: [], nextOffset: start + bytesRead, frames: 0 };

    const lines: string[] = [];
    let consumed = 0;
    let frames = 0;

    for (let i = 0; i < offsets.length; i += 1) {
      const from = offsets[i] as number;
      const to = i + 1 < offsets.length ? (offsets[i + 1] as number) : chunk.length;
      let text: string;
      try {
        text = zstdDecompressSync(chunk.subarray(from, to)).toString('utf8');
      } catch {
        // 末尾帧还没写完：不推进游标，等下次补齐
        break;
      }
      // 截断的 zstd 帧不抛错、只返回 0 字节（Node 行为）。末帧解出空内容只能视为未写完，
      // 否则游标会越过它，那一批事件永久丢失。中间帧后面还有 magic，必然是完整的。
      const isLastFrame = i === offsets.length - 1;
      if (text.length === 0 && isLastFrame) break;
      if (text.length > 0) lines.push(...text.split('\n').filter((line) => line.trim().length > 0));
      consumed = to;
      frames += 1;
    }

    return { lines, nextOffset: start + consumed, frames };
  } finally {
    await handle.close();
  }
}
