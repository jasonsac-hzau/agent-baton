import { closeSync, openSync, readSync } from 'node:fs';
import { zstdDecompressSync } from 'node:zlib';

/**
 * L1：从会话文件里反向读出工作区路径。
 *
 * 为什么不用路径编码：三个工具各有一套有损规则（WorkBuddy 把 `/` 压成 `-`，
 * dsh 再加 `--…--`），`C:/a-b` 与 `C:/a/b` 会编码成同一个目录名。会话里记录的
 * `cwd` 是唯一可靠来源。实测 WorkBuddy 的 `cwd` 出现在第 3 行，前 20 行有 18 行带它。
 */

const WORKBUDDY_HEAD_BYTES = 32 * 1024;
const DSH_HEAD_BYTES = 160 * 1024;
const DSH_MAX_FRAMES = 24;
const ZSTD_MAGIC = Buffer.from([0x28, 0xb5, 0x2f, 0xfd]);
const CWD_PATTERN = /"cwd"\s*:\s*"((?:[^"\\]|\\.)*)"/u;

function readHead(filePath: string, bytes: number): Buffer {
  let fd: number | null = null;
  try {
    fd = openSync(filePath, 'r');
    const buffer = Buffer.allocUnsafe(bytes);
    const read = readSync(fd, buffer, 0, bytes, 0);
    return buffer.subarray(0, read);
  } catch {
    return Buffer.alloc(0);
  } finally {
    if (fd !== null) closeSync(fd);
  }
}

/** JSON 里的路径带转义（`c:\\Users\\...`），解回来才能与真实路径比较 */
function unescapePath(escaped: string): string | null {
  try {
    return JSON.parse(`"${escaped}"`) as string;
  } catch {
    return null;
  }
}

function matchCwd(text: string): string | null {
  const hit = CWD_PATTERN.exec(text);
  if (hit === null) return null;
  const raw = hit[1];
  if (raw === undefined) return null;
  return unescapePath(raw);
}

export function probeWorkbuddyCwd(sessionPath: string): string | null {
  return matchCwd(readHead(sessionPath, WORKBUDDY_HEAD_BYTES).toString('utf8'));
}

/**
 * dsh 的会话是多帧拼接的 zstd：整块解压只拿到第一帧，所以这里按 magic 拆帧，
 * 逐帧解压直到命中或达到上限。末帧可能是未写完的，解出空内容直接跳过。
 */
export function probeDshCwd(sessionPath: string): string | null {
  const head = readHead(sessionPath, DSH_HEAD_BYTES);
  if (head.length === 0) return null;

  const offsets: number[] = [];
  let cursor = 0;
  for (;;) {
    const index = head.indexOf(ZSTD_MAGIC, cursor);
    if (index === -1) break;
    offsets.push(index);
    cursor = index + ZSTD_MAGIC.length;
  }

  for (let i = 0; i < Math.min(offsets.length, DSH_MAX_FRAMES); i += 1) {
    const from = offsets[i];
    if (from === undefined) continue;
    const to = offsets[i + 1] ?? head.length;
    let text: string;
    try {
      text = zstdDecompressSync(head.subarray(from, to)).toString('utf8');
    } catch {
      continue;
    }
    if (text.length === 0) continue;
    const cwd = matchCwd(text);
    if (cwd !== null) return cwd;
  }
  return null;
}
