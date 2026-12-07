import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, join, normalize, resolve, sep } from 'node:path';
import { createToken, isAuthorized, isHostAllowed } from './auth.js';
import { collectTurns } from './data.js';

export interface ServerOptions {
  readonly port: number;
  readonly projectRoot: string;
  readonly uiDir: string;
  readonly token?: string | undefined;
}

export interface RunningServer {
  readonly server: Server;
  readonly port: number;
  readonly token: string;
  readonly url: string;
  close(): Promise<void>;
}

const MIME: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.ico': 'image/x-icon',
};

function sendJson(res: ServerResponse, status: number, body: unknown): void {
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  });
  res.end(payload);
}

function sendError(res: ServerResponse, status: number, code: string, message: string): void {
  sendJson(res, status, { error: { code, message } });
}

/** 解析并防路径穿越：结果必须落在 uiDir 之内 */
function resolveStatic(uiDir: string, urlPath: string): string | null {
  const rel = normalize(decodeURIComponent(urlPath)).replace(/^([/\\])+/, '');
  const full = resolve(uiDir, rel === '' ? 'index.html' : rel);
  const base = resolve(uiDir);
  return full === base || full.startsWith(base + sep) ? full : null;
}

async function serveStatic(uiDir: string, urlPath: string, res: ServerResponse): Promise<boolean> {
  const full = resolveStatic(uiDir, urlPath);
  if (full === null) {
    sendError(res, 403, 'BATON_E_USAGE', '路径越界');
    return true;
  }
  try {
    const body = await readFile(full);
    res.writeHead(200, {
      'Content-Type': MIME[extname(full)] ?? 'application/octet-stream',
      'Cache-Control': 'no-store',
    });
    res.end(body);
    return true;
  } catch {
    return false;
  }
}

export async function startServer(options: ServerOptions): Promise<RunningServer> {
  const token = options.token ?? createToken();
  const port = options.port;
  const uiDir = resolve(options.uiDir);

  const server = createServer((req, res) => {
    void handle(req, res).catch(() => sendError(res, 500, 'BATON_E_INTERNAL', '内部错误'));
  });

  async function handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const url = new URL(req.url ?? '/', `http://127.0.0.1:${port}`);

    if (!isHostAllowed(req, port)) {
      sendError(res, 403, 'BATON_E_AUTH', 'Host 不被允许');
      return;
    }

    if (!url.pathname.startsWith('/api/')) {
      if (await serveStatic(uiDir, url.pathname, res)) return;
      sendError(res, 404, 'BATON_E_USAGE', '资源不存在');
      return;
    }

    if (url.pathname === '/api/v1/health') {
      sendJson(res, 200, { ok: true, version: '0.1.0' });
      return;
    }

    if (!isAuthorized(req, token)) {
      sendError(res, 401, 'BATON_E_AUTH', 'token 无效');
      return;
    }

    if (url.pathname === '/api/v1/turns') {
      const result = await collectTurns(options.projectRoot, {
        agent: url.searchParams.get('agent') ?? 'workbuddy',
        limit: Number.parseInt(url.searchParams.get('limit') ?? '20', 10) || 20,
        detailTurnId: url.searchParams.get('detail') ?? undefined,
      });
      if (!result.ok) {
        sendError(res, 422, result.error.code, result.error.message);
        return;
      }
      sendJson(res, 200, result.data);
      return;
    }

    sendError(res, 404, 'BATON_E_USAGE', '接口不存在');
  }

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(port, '127.0.0.1', () => resolve());
  });

  const address = server.address();
  const actualPort = typeof address === 'object' && address !== null ? address.port : port;

  return {
    server,
    port: actualPort,
    token,
    url: `http://127.0.0.1:${actualPort}/?token=${token}`,
    close: () =>
      new Promise<void>((resolve) => {
        server.close(() => resolve());
      }),
  };
}
