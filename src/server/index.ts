import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, join, normalize, resolve, sep } from 'node:path';
import { createToken, isAuthorized, isHostAllowed } from './auth.js';
import { collectTurns } from './data.js';
import { handleRouteRequest } from './routes/route.js';
import { handleWorkspaceRequest, resolveWorkspacePath } from './routes/workspace.js';
import { handleViewRequest } from './routes/views.js';
import { HTTP_STATUS, type ErrorCode } from '../shared/codes.js';
import { runTask, status as cliStatus } from '../adapters/codebuddy-cli/index.js';
import { isAgentKey } from '../ports/channel.js';
import type { ChannelRegistry } from '../channels/registry.js';
import { MIME, readBody, sendError, sendJson } from './http-util.js';
import { handleFsRequest } from './routes/fs.js';
import { handleFocusRequest } from './routes/focus.js';

export interface ServerOptions {
  readonly port: number;
  readonly projectRoot: string;
  readonly uiDir: string;
  /** 发送通道注册表；每个 agent 一条主通道 + 剪贴板降级 */
  readonly channels: ChannelRegistry;
  readonly token?: string | undefined;
}

export interface RunningServer {
  readonly server: Server;
  readonly port: number;
  readonly token: string;
  readonly url: string;
  close(): Promise<void>;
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
      // no-store 之外再压一层：WebView2 对 127.0.0.1 的空缓存偶有残留，
      // 加 Pragma/Expires 让「改了 ui 却看到旧页面」这件事不再复发
      'Cache-Control': 'no-store, no-cache, must-revalidate',
      Pragma: 'no-cache',
      Expires: '0',
    });
    res.end(body);
    return true;
  } catch {
    return false;
  }
}

export async function startServer(options: ServerOptions): Promise<RunningServer> {
  const token = options.token ?? createToken();
  // 传 0 时由系统分配：监听前 port 是 0，监听后才有真实值。
  // Host 白名单与 URL 基准都必须用真实端口，否则请求会被当成伪造 Host 拒绝（403）。
  const requestedPort = options.port;
  let port = requestedPort;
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
      const active = resolveWorkspacePath(url, options.projectRoot);
      sendJson(res, 200, {
        ok: true,
        version: '0.1.0',
        dispatch: { ...cliStatus(), enabled: process.env.BATON_ENABLE_DISPATCH === '1' },
        workspace: active.ok ? active.data : options.projectRoot,
      });
      return;
    }

    if (!isAuthorized(req, token)) {
      sendError(res, 401, 'BATON_E_AUTH', 'token 无效');
      return;
    }

    // 工作区文件读写（list/read/stat/write），路径沙箱在路由内做
    if (await handleFsRequest(url, req, res, options.projectRoot)) return;

    // 把智能体桌面窗口切到前台（双击左侧好友触发）
    if (await handleFocusRequest(url, req, res, options.projectRoot)) return;

    if (url.pathname === '/api/v1/dispatch' && req.method === 'POST') {
      if (process.env.BATON_ENABLE_DISPATCH !== '1') {
        sendError(res, 410, 'BATON_E_USAGE', 'CLI 派发已暂时废弃；如需启用请设置 BATON_ENABLE_DISPATCH=1');
        return;
      }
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

      const dispatchRoot = resolveWorkspacePath(url, options.projectRoot);
      const result = await runTask({
        prompt,
        cwd: dispatchRoot.ok ? dispatchRoot.data : options.projectRoot,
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
      const text = typeof parsed.text === 'string' ? parsed.text : '';
      if (text.length === 0) {
        sendError(res, 400, 'BATON_E_USAGE', 'text 不能为空');
        return;
      }
      const agent = typeof parsed.agent === 'string' ? parsed.agent : 'workbuddy';
      if (!isAgentKey(agent)) {
        sendError(res, 400, 'BATON_E_USAGE', 'agent 必须是 workbuddy / dsh / datalens');
        return;
      }

      const channel = options.channels.resolve(agent);
      const submit = parsed.submit !== false;
      try {
        const result = await channel.send({ agent, text, submit });
        // accepted=false 表示走了剪贴板降级：前端据此提示用户粘贴
        sendJson(res, 200, { ok: true, ...result });
      } catch (error) {
        const message = error instanceof Error ? error.message : '通道投递失败';
        // ACP 不可用（未安装 / 未登录 / 进程崩溃）不该让用户连文本都拿不到：
        // 自动退到剪贴板，把原因带回前端
        const degraded = await options.channels.fallback(agent).send({ agent, text, submit });
        sendJson(res, 200, { ok: true, ...degraded, degradedReason: message });
      }
      return;
    }

    if (url.pathname === '/api/v1/channels' && req.method === 'GET') {
      sendJson(res, 200, { ok: true, channels: options.channels.describe() });
      return;
    }

    if (await handleWorkspaceRequest(url, req, res, { sendJson, fallbackRoot: options.projectRoot })) {
      return;
    }

    if (await handleViewRequest(url, res, { projectRoot: options.projectRoot, sendJson })) {
      return;
    }

    const routed = resolveWorkspacePath(url, options.projectRoot);
    if (
      await handleRouteRequest(url, res, {
        projectRoot: routed.ok ? routed.data : options.projectRoot,
        sendJson,
      })
    ) {
      return;
    }

    if (url.pathname === '/api/v1/turns') {
      const resolved = resolveWorkspacePath(url, options.projectRoot);
      if (!resolved.ok) {
        sendError(res, 400, resolved.error.code, resolved.error.message);
        return;
      }
      const result = await collectTurns(resolved.data, {
        agent: url.searchParams.get('agent') ?? 'workbuddy',
        limit: Number.parseInt(url.searchParams.get('limit') ?? '20', 10) || 20,
        detailTurnId: url.searchParams.get('detail') ?? undefined,
      });
      if (!result.ok) {
        // detail 里可能带 availableWorkspaces，拼进 message 便于直接改 agent 或换项目
        const detail = result.error.detail as { availableWorkspaces?: Array<{ workspace: string }> } | undefined;
        const hint = detail?.availableWorkspaces
          ?.slice(0, 3)
          .map((item) => item.workspace)
          .join('、');
        const message = hint !== undefined && hint.length > 0
          ? `${result.error.message}（已有会话的工作区：${hint}）`
          : result.error.message;
        sendError(res, 422, result.error.code, message, result.error.detail);
        return;
      }
      sendJson(res, 200, result.data);
      return;
    }

    sendError(res, 404, 'BATON_E_USAGE', '接口不存在');
  }

  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(requestedPort, '127.0.0.1', () => resolve());
  });

  const address = server.address();
  const actualPort =
    typeof address === 'object' && address !== null ? address.port : requestedPort;
  port = actualPort;

  return {
    server,
    port: actualPort,
    token,
    url: `http://127.0.0.1:${actualPort}/?token=${token}`,
    close: async () => {
      await options.channels.closeAll();
      await new Promise<void>((resolve) => {
        server.close(() => resolve());
      });
    },
  };
}
