import { readdir, readFile, realpath, stat, writeFile } from 'node:fs/promises';
import { createReadStream } from 'node:fs';
import { dirname, extname, join, resolve, sep } from 'node:path';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { ERROR_CODES } from '../../shared/codes.js';
import { readBody, sendError, sendJson } from '../http-util.js';
import { resolveWorkspacePath } from './workspace.js';

/**
 * 工作区文件读写。三个硬要求：
 * 1. 路径必须落在工作区根内（`..`、符号链接、盘符切换都要拦）；
 * 2. 单层列目录，不递归、不建索引；
 * 3. 写入必须带 `ifMtime`，否则会静默覆盖 agent 刚改过的文件。
 */

const MAX_READ_BYTES = 2 * 1024 * 1024;
const MAX_WRITE_BYTES = 4 * 1024 * 1024;
const MAX_RAW_BYTES = 32 * 1024 * 1024;
const SNIFF_BYTES = 512;

/** 目录里出现这些名字一律不展示，避免把几万个文件塞进树 */
const IGNORED = new Set(['.git', 'node_modules', 'dist', 'build', '.next', 'target', '.cache', '.turbo']);

/** 走 `/fs/raw` 直接回流的类型；其余一律走 `/fs/read` 的文本链路 */
const BINARY_MIME = new Map<string, string>([
  ['.png', 'image/png'],
  ['.jpg', 'image/jpeg'],
  ['.jpeg', 'image/jpeg'],
  ['.gif', 'image/gif'],
  ['.webp', 'image/webp'],
  ['.bmp', 'image/bmp'],
  ['.ico', 'image/x-icon'],
  ['.avif', 'image/avif'],
  ['.svg', 'image/svg+xml'],
  ['.pdf', 'application/pdf'],
  ['.mp4', 'video/mp4'],
  ['.webm', 'video/webm'],
  ['.mp3', 'audio/mpeg'],
  ['.wav', 'audio/wav'],
]);

interface Entry {
  readonly name: string;
  readonly path: string;
  readonly type: 'dir' | 'file';
  readonly size: number;
  readonly mtime: number;
  readonly ext: string;
}

/**
 * 解析相对路径并做双重校验：字面 resolve 在根内 + realpath 也在根内。
 * 目标不存在时（新建文件）退化为校验父目录。
 */
async function ensureInside(root: string, rel: string): Promise<string | null> {
  const base = resolve(root);
  const target = resolve(base, rel);
  if (target !== base && !target.startsWith(base + sep)) return null;

  let realBase: string;
  try {
    realBase = await realpath(base);
  } catch {
    return null;
  }

  try {
    const realTarget = await realpath(target);
    if (realTarget !== realBase && !realTarget.startsWith(realBase + sep)) return null;
    return target;
  } catch {
    try {
      const realParent = await realpath(dirname(target));
      if (realParent !== realBase && !realParent.startsWith(realBase + sep)) return null;
      return target;
    } catch {
      return null;
    }
  }
}

async function listDir(root: string, rel: string, target: string, res: ServerResponse): Promise<void> {
  const dirents = await readdir(target, { withFileTypes: true });
  const entries: Entry[] = [];
  for (const dirent of dirents) {
    if (IGNORED.has(dirent.name)) continue;
    const full = join(target, dirent.name);
    const info = await stat(full).catch(() => null);
    if (info === null) continue;
    const isDir = info.isDirectory();
    entries.push({
      name: dirent.name,
      path: rel.length === 0 ? dirent.name : `${rel}/${dirent.name}`,
      type: isDir ? 'dir' : 'file',
      size: isDir ? 0 : info.size,
      mtime: info.mtimeMs,
      ext: isDir ? '' : extname(dirent.name).toLowerCase(),
    });
  }
  // 目录在前，同类按名称不区分大小写——与 VSCode 的排序一致
  entries.sort((a, b) => {
    if (a.type !== b.type) return a.type === 'dir' ? -1 : 1;
    return a.name.localeCompare(b.name, undefined, { sensitivity: 'base' });
  });
  sendJson(res, 200, { ok: true, root, path: rel, entries });
}

async function readText(root: string, rel: string, target: string, res: ServerResponse): Promise<void> {
  const info = await stat(target);
  if (info.isDirectory()) {
    sendError(res, 400, ERROR_CODES.USAGE, '目标是目录，不能读取为文件');
    return;
  }
  if (info.size > MAX_READ_BYTES) {
    sendJson(res, 200, { ok: true, kind: 'too-large', size: info.size, mtime: info.mtimeMs });
    return;
  }
  // 图片/PDF 在 NUL 探测之前分流：它们必然是二进制，但对前端是「可预览」
  const ext = extname(target).toLowerCase();
  const mime = BINARY_MIME.get(ext);
  if (mime !== undefined) {
    const kind = mime === 'application/pdf' ? 'pdf' : mime.startsWith('image/') ? 'image' : 'media';
    sendJson(res, 200, { ok: true, kind, size: info.size, mtime: info.mtimeMs, mime, ext });
    return;
  }
  const buffer = await readFile(target);
  const head = buffer.subarray(0, SNIFF_BYTES);
  if (head.includes(0)) {
    sendJson(res, 200, { ok: true, kind: 'binary', size: info.size, mtime: info.mtimeMs });
    return;
  }
  const text = buffer.toString('utf8');
  if (text.includes('\uFFFD')) {
    // 非 UTF-8（GBK 等）：能看不能改，避免把编码问题带进保存链路
    sendJson(res, 200, { ok: true, kind: 'binary', size: info.size, mtime: info.mtimeMs, reason: '非 UTF-8 编码' });
    return;
  }
  sendJson(res, 200, {
    ok: true,
    kind: 'text',
    root,
    path: rel,
    size: info.size,
    mtime: info.mtimeMs,
    text,
    lines: text.length === 0 ? 0 : text.split('\n').length,
    eol: text.includes('\r\n') ? 'crlf' : 'lf',
  });
}

async function writeText(root: string, target: string, req: IncomingMessage, res: ServerResponse): Promise<void> {
  let body: { text?: unknown; ifMtime?: unknown };
  try {
    body = JSON.parse(await readBody(req)) as typeof body;
  } catch {
    sendError(res, 400, ERROR_CODES.USAGE, '请求体不是合法 JSON');
    return;
  }
  if (typeof body.text !== 'string') {
    sendError(res, 400, ERROR_CODES.USAGE, 'text 必须是字符串');
    return;
  }
  const bytes = Buffer.byteLength(body.text, 'utf8');
  if (bytes > MAX_WRITE_BYTES) {
    sendError(res, 413, ERROR_CODES.USAGE, `内容超过 ${String(MAX_WRITE_BYTES)} 字节`);
    return;
  }

  const before = await stat(target).catch(() => null);
  const ifMtime = typeof body.ifMtime === 'number' ? body.ifMtime : Number.NaN;
  if (before !== null) {
    // 已存在的文件必须带版本号：不带就等于允许静默覆盖 agent 刚改的内容
    if (!Number.isFinite(ifMtime) || Math.abs(before.mtimeMs - ifMtime) > 1) {
      const current = await readFile(target, 'utf8').catch(() => '');
      sendJson(res, 409, {
        ok: false,
        error: { code: ERROR_CODES.FILE_STALE, message: '文件已被外部修改或缺少版本号，未写入' },
        current: { text: current, mtime: before.mtimeMs },
      });
      return;
    }
  }

  await writeFile(target, body.text, 'utf8');
  const after = await stat(target);
  sendJson(res, 200, { ok: true, root, mtime: after.mtimeMs, size: after.size });
}

/**
 * 二进制回流。图片/PDF/媒体都走这里，前端用 blob URL 而不是直接 src——
 * 因为鉴权走 Authorization 头，img/iframe 的 src 带不了头。
 */
async function sendRaw(target: string, res: ServerResponse): Promise<void> {
  const info = await stat(target);
  if (info.isDirectory()) {
    sendError(res, 400, ERROR_CODES.USAGE, '目标是目录，不能按文件读取');
    return;
  }
  if (info.size > MAX_RAW_BYTES) {
    sendError(res, 413, ERROR_CODES.USAGE, `文件超过 ${String(MAX_RAW_BYTES / 1024 / 1024)} MB`);
    return;
  }
  const mime = BINARY_MIME.get(extname(target).toLowerCase()) ?? 'application/octet-stream';
  res.writeHead(200, {
    'Content-Type': mime,
    'Content-Length': info.size,
    'Cache-Control': 'no-store',
    // SVG 可能内嵌脚本：即便前端用 img 加载，也在响应侧把能力收窄
    'Content-Security-Policy': "default-src 'none'; style-src 'unsafe-inline'; img-src data:",
    'X-Content-Type-Options': 'nosniff',
  });
  createReadStream(target).pipe(res);
}

/** 返回 true 表示已处理；未命中返回 false 交给后续路由 */
export async function handleFsRequest(
  url: URL,
  req: IncomingMessage,
  res: ServerResponse,
  projectRoot: string,
): Promise<boolean> {
  const prefix = '/api/v1/fs/';
  if (!url.pathname.startsWith(prefix)) return false;
  const action = url.pathname.slice(prefix.length);

  const resolved = resolveWorkspacePath(url, projectRoot);
  if (!resolved.ok) {
    sendError(res, 400, resolved.error.code, resolved.error.message);
    return true;
  }
  const root = resolved.data;
  const rel = (url.searchParams.get('path') ?? '').replace(/\\/gu, '/').replace(/^\/+/u, '');

  const target = await ensureInside(root, rel);
  if (target === null) {
    sendError(res, 403, ERROR_CODES.USAGE, '路径越界或不可访问');
    return true;
  }

  try {
    if (action === 'list' && req.method === 'GET') {
      await listDir(root, rel, target, res);
      return true;
    }
    if (action === 'read' && req.method === 'GET') {
      await readText(root, rel, target, res);
      return true;
    }
    if (action === 'raw' && req.method === 'GET') {
      await sendRaw(target, res);
      return true;
    }
    if (action === 'stat' && req.method === 'GET') {
      const info = await stat(target);
      sendJson(res, 200, { ok: true, size: info.size, mtime: info.mtimeMs, dir: info.isDirectory() });
      return true;
    }
    if (action === 'write' && req.method === 'PUT') {
      await writeText(root, target, req, res);
      return true;
    }
  } catch (error) {
    const message = error instanceof Error ? error.message : '文件操作失败';
    sendError(res, 500, ERROR_CODES.INTERNAL, message, { path: rel });
    return true;
  }

  sendError(res, 404, ERROR_CODES.USAGE, `未知的文件接口：${action}`);
  return true;
}
