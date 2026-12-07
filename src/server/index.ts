import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, join, normalize, resolve, sep } from 'node:path';
import { createToken, isAuthorized, isHostAllowed } from './auth.js';
import { collectTurns } from './data.js';
import { scoreAgents, type AgentStats } from '../domain/route.js';
import { HTTP_STATUS, type ErrorCode } from '../shared/codes.js';
import { runTask, status as cliStatus } from '../adapters/codebuddy-cli/index.js';
import type { UiaAdapter } from './plugin.js';

export interface ServerOptions {
  readonly port: number;
  readonly projectRoot: string;
  readonly uiDir: string;
  readonly adapter: UiaAdapter;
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

const MAX_BODY_BYTES = 64 * 1024;

async function readBody(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    const buf = chunk as Buffer;
    size += buf.length;
    if (size > MAX_BODY_BYTES) throw new Error('请求体超过 64KB');
    chunks.push(buf);
  }
  return Buffer.concat(chunks).toString('utf8');
}

function sendJson(res: ServerResponse, status: number, body: unknown): void {
  const payload = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  });
  res.end(payload);
}

function sendError(
  res: ServerResponse,
  status: number,
  code: string,
  message: string,
  detail?: unknown,
): void {
  const error: Record<string, unknown> = { code, message };
  if (detail !== undefined) error.detail = detail;
  sendJson(res, status, { error });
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
      sendJson(res, 200, { ok: true, version: '0.1.0', dispatch: cliStatus() });
      return;
    }

    if (!isAuthorized(req, token)) {
      sendError(res, 401, 'BATON_E_AUTH', 'token 无效');
      return;
    }

    if (url.pathname === '/api/v1/dispatch' && req.method === 'POST') {
      let body: { text?: string; taskId?: string; allowTools?: boolean; timeoutMs?: number };
      try {
        body = JSON.parse(await readBody(req)) as typeof body;
      } catch {
        sendError(res, 400, 'BATON_E_USAGE', '请求体不是合法 JSON');
        return;
      }
      const prompt = typeof body.text === 'string' ? body.text.trim() : '';
      if (prompt.length === 0) {
        sendError(res, 400, 'BATON_E_USAGE', 'text 不能为空');
        return;
      }

      const result = await runTask({
        prompt,
        cwd: options.projectRoot,
        allowTools: body.allowTools === true,
        ...(typeof body.taskId === 'string' && body.taskId.length > 0 ? { taskId: body.taskId } : {}),
        ...(typeof body.timeoutMs === 'number' ? { timeoutMs: body.timeoutMs } : {}),
      });

      if (!result.ok) {
        const code = result.error.code;
        sendError(res, HTTP_STATUS[code] ?? 503, code, result.error.message, result.error.detail);
        return;
      }
      sendJson(res, 200, {
        ok: true,
        mode: 'dispatch',
        reply: result.data.reply,
        sessionId: result.data.sessionId,
        usage: result.data.usage,
        durationMs: result.data.durationMs,
      });
      return;
    }

    if (url.pathname === '/api/v1/send' && req.method === 'POST') {
      let parsed: { agent?: string; text?: string; submit?: boolean };
      try {
        parsed = JSON.parse(await readBody(req)) as typeof parsed;
      } catch {
        sendError(res, 400, 'BATON_E_USAGE', '请求体不是合法 JSON');
        return;
      }
      const textLen = typeof parsed.text === 'string' ? parsed.text.length : 0;
      if (textLen === 0) {
        sendError(res, 400, 'BATON_E_USAGE', 'text 不能为空');
        return;
      }
      if (!options.adapter.capabilities().write) {
        // 目标应用忽略合成输入，强行写入会破坏其编辑器状态（见 ADR-016）。
        // 降级为剪贴板：由前端复制，用户粘贴一次即可。
        sendJson(res, 200, { ok: true, mode: 'clipboard', chars: textLen });
        return;
      }
      try {
        const out = await options.adapter.write(parsed.text as string, parsed.submit !== false);
        sendJson(res, 200, { ok: true, mode: 'inject', submitted: out.submitted, chars: out.chars });
      } catch (error) {
        const failure = error as { code?: string; message?: string; detail?: unknown };
        const code = failure.code ?? 'BATON_E_ADAPTER_UNAVAILABLE';
        sendError(res, HTTP_STATUS[code as ErrorCode] ?? 503, code, failure.message ?? '适配器调用失败', failure.detail);
      }
      return;
    }

    if (url.pathname === '/api/v1/route') {
      const task = url.searchParams.get('task') ?? '';
      const agents = ['workbuddy', 'dsh'];
      const stats: AgentStats[] = [];
      const skipped: Array<{ agent: string; reason: string }> = [];

      for (const agent of agents) {
        const collected = await collectTurns(options.projectRoot, { agent, limit: 400 });
        if (!collected.ok) {
          skipped.push({ agent, reason: collected.error.message });
          continue;
        }
        const turns = collected.data.turns;
        let steps = 0;
        let files = 0;
        let failures = 0;
        let replies = 0;
        for (const turn of turns) {
          steps += turn.steps.length;
          files += turn.fileCount;
          failures += turn.failures;
          replies += turn.steps.filter((step) => step.kind === 'reply').length;
        }
        stats.push({ agent, turns: turns.length, steps, files, failures, replies });
      }

      const scores = scoreAgents(stats, task);
      sendJson(res, 200, {
        ok: true,
        task,
        recommendation: scores[0]?.agent ?? null,
        scores,
        skipped,
        note: '基于本地历史会话的启发式打分，样本不足时仅供参考',
      });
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
    close: async () => {
      await options.adapter.close();
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    },
  };
}
