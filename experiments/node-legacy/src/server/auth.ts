import { randomBytes, timingSafeEqual } from 'node:crypto';
import type { IncomingMessage } from 'node:http';

const TOKEN_BYTES = 16;

/** 进程级 token，重启即失效 */
export function createToken(): string {
  return randomBytes(TOKEN_BYTES).toString('hex');
}

function safeEqual(a: string, b: string): boolean {
  const left = Buffer.from(a);
  const right = Buffer.from(b);
  if (left.length !== right.length) return false;
  return timingSafeEqual(left, right);
}

/** 从 Authorization: Bearer <token> 中取出并校验 */
export function isAuthorized(req: IncomingMessage, token: string): boolean {
  const header = req.headers.authorization;
  if (typeof header !== 'string' || !header.startsWith('Bearer ')) return false;
  return safeEqual(header.slice(7).trim(), token);
}

/**
 * 防 DNS rebinding：Host 头必须是 127.0.0.1:port 或 localhost:port。
 * 否则恶意页面可通过 DNS 重绑定访问本地服务。
 */
export function isHostAllowed(req: IncomingMessage, port: number): boolean {
  const host = req.headers.host ?? '';
  return host === `127.0.0.1:${port}` || host === `localhost:${port}`;
}
