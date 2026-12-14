import { spawn } from 'node:child_process';
import { join } from 'node:path';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { ERROR_CODES } from '../../shared/codes.js';
import { readBody, sendError, sendJson } from '../http-util.js';

/**
 * 把智能体的桌面窗口切到前台。
 *
 * 走 `plugins/workbuddy-uia/main.py` 的 `focus` 动作——它能按 exe 精确匹配再按标题兜底，
 * 比自己拼 PowerShell 的 SetForegroundWindow 可靠（后者在同一进程多窗口时常切错）。
 *
 * 安全：只接受白名单里的 agent，不接受任意进程名或路径——否则这就是个
 * 「远程激活任意窗口」的接口。
 */

const FOCUSABLE = new Set(['workbuddy', 'dsh', 'datalens']);
const TIMEOUT_MS = 10_000;

interface PluginResult {
  readonly ok: boolean;
  readonly title?: string;
  readonly message?: string;
  readonly code?: string;
}

/** 一次性调用插件：写一行请求、读一行响应、关掉 */
function focusOnce(projectRoot: string, agent: string): Promise<PluginResult> {
  const script = join(projectRoot, 'plugins', 'workbuddy-uia', 'main.py');
  return new Promise<PluginResult>((resolve) => {
    let proc;
    try {
      proc = spawn('python', [script], { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
    } catch (error) {
      resolve({ ok: false, message: error instanceof Error ? error.message : '无法启动插件' });
      return;
    }

    const timer = setTimeout(() => {
      proc.kill();
      resolve({ ok: false, message: '定位窗口超时' });
    }, TIMEOUT_MS);

    let stdout = '';
    proc.stdout.setEncoding('utf8');
    proc.stdout.on('data', (chunk: string) => {
      stdout += chunk;
    });
    proc.stderr.resume();

    proc.once('error', () => {
      clearTimeout(timer);
      resolve({ ok: false, message: '无法启动 python（插件依赖 uiautomation）' });
    });

    proc.once('close', () => {
      clearTimeout(timer);
      const line = stdout.split('\n').find((row) => row.trim().length > 0);
      if (line === undefined) {
        resolve({ ok: false, message: '插件未返回结果' });
        return;
      }
      try {
        const parsed = JSON.parse(line) as {
          ok?: boolean;
          result?: { title?: string };
          error?: { code?: string; message?: string };
        };
        if (parsed.ok === true) {
          resolve({ ok: true, ...(parsed.result?.title === undefined ? {} : { title: parsed.result.title }) });
        } else {
          resolve({
            ok: false,
            message: parsed.error?.message ?? '激活失败',
            ...(parsed.error?.code === undefined ? {} : { code: parsed.error.code }),
          });
        }
      } catch {
        resolve({ ok: false, message: '插件响应不是 JSON' });
      }
    });

    proc.stdin.write(`${JSON.stringify({ id: 'focus', method: 'focus', params: { agent } })}\n`);
    proc.stdin.end();
  });
}

export async function handleFocusRequest(
  url: URL,
  req: IncomingMessage,
  res: ServerResponse,
  projectRoot: string,
): Promise<boolean> {
  if (url.pathname !== '/api/v1/focus') return false;
  if (req.method !== 'POST') {
    sendError(res, 405, ERROR_CODES.USAGE, '只支持 POST');
    return true;
  }

  let body: { agent?: unknown };
  try {
    body = JSON.parse(await readBody(req)) as typeof body;
  } catch {
    sendError(res, 400, ERROR_CODES.USAGE, '请求体不是合法 JSON');
    return true;
  }
  const agent = body.agent;
  if (typeof agent !== 'string' || !FOCUSABLE.has(agent)) {
    sendError(res, 400, ERROR_CODES.USAGE, '不支持的目标智能体');
    return true;
  }

  const result = await focusOnce(projectRoot, agent);
  if (result.ok) {
    sendJson(res, 200, { ok: true, agent, title: result.title ?? null });
    return true;
  }
  // 窗口没开是可预期状态，用 404 让前端能区分「没开」和「切不过去」
  const notFound = result.code === 'ADAPTER_NOT_FOUND';
  sendJson(res, notFound ? 404 : 500, {
    ok: false,
    error: {
      code: notFound ? ERROR_CODES.USAGE : ERROR_CODES.INTERNAL,
      message: result.message ?? '激活失败',
    },
  });
  return true;
}
