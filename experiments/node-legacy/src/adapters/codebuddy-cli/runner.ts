import { spawn } from 'node:child_process';
import { fail, ok, type Result } from '../../domain/result.js';
import { ERROR_CODES, type ErrorCode } from '../../shared/codes.js';
import type { CliLocation } from './locator.js';

export interface DispatchOptions {
  readonly prompt: string;
  readonly cwd: string;
  /** 会话 id；同一 id 连续调用可延续上下文。必须由调用方保证唯一，禁止并发共用 */
  readonly sessionId: string;
  /** 是否放开工具（会改文件、执行命令）。默认 false，仅返回文本 */
  readonly allowTools?: boolean | undefined;
  readonly timeoutMs?: number | undefined;
}

export interface DispatchResult {
  readonly reply: string;
  readonly sessionId: string;
  readonly usage: { readonly input: number; readonly output: number };
  readonly durationMs: number;
}

const DEFAULT_TIMEOUT_MS = 180_000;
const MAX_OUTPUT_BYTES = 8 * 1024 * 1024;

/**
 * 构造干净的子进程环境。
 *
 * WorkBuddy 宿主会向子进程注入 180+ 个 `CODEBUDDY_*` 变量（含 DISABLE_USER_STATE、
 * REMOTE_CONFIG_DISABLED 等），带着它们执行 `-p` 会直接返回 Authentication required。
 * 这里全部剔除，只保留定位器要求的那几个。
 */
export function buildCleanEnv(location: CliLocation): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (key.startsWith('CODEBUDDY_') || key.startsWith('WORKBUDDY_')) continue;
    env[key] = value;
  }
  return { ...env, ...location.env };
}

/** 从 CLI 的 JSON 输出里取最后一条带 result 的记录 */
export function parseCliOutput(stdout: string): { reply: string; sessionId: string; usage: { input: number; output: number } } | null {
  const trimmed = stdout.trim();
  if (trimmed.length === 0) return null;

  let payload: unknown;
  try {
    payload = JSON.parse(trimmed);
  } catch {
    return null;
  }

  const items = Array.isArray(payload) ? payload : [payload];
  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i];
    if (typeof item !== 'object' || item === null) continue;
    const record = item as Record<string, unknown>;
    const reply = typeof record.result === 'string' ? record.result : '';
    const sessionId = typeof record.session_id === 'string' ? record.session_id : '';
    const usage = record.usage;
    if (reply.length === 0 && sessionId.length === 0) continue;
    const input = typeof usage === 'object' && usage !== null ? Number((usage as Record<string, unknown>).input_tokens ?? 0) : 0;
    const output = typeof usage === 'object' && usage !== null ? Number((usage as Record<string, unknown>).output_tokens ?? 0) : 0;
    return { reply, sessionId, usage: { input: Number.isFinite(input) ? input : 0, output: Number.isFinite(output) ? output : 0 } };
  }
  return null;
}

function argsFor(options: DispatchOptions): string[] {
  const args = ['-p', options.prompt, '--session-id', options.sessionId, '--output-format', 'json'];
  if (options.allowTools === true) {
    args.push('-y');
  } else {
    // 不放开工具：只做文本往返，避免派发即改文件
    args.push('--tools', '');
  }
  return args;
}

function classifyFailure(stderr: string, exitCode: number | null): { code: ErrorCode; message: string } {
  if (/Authentication required/iu.test(stderr)) {
    return {
      code: ERROR_CODES.AUTH,
      message: 'CLI 未登录或登录态失效，请先在终端执行 codebuddy 并完成 /login',
    };
  }
  if (/ENOENT/iu.test(stderr)) {
    return { code: ERROR_CODES.ADAPTER_UNAVAILABLE, message: 'CLI 入口不存在，可能已被卸载或升级' };
  }
  return {
    code: ERROR_CODES.ADAPTER_UNAVAILABLE,
    message: `CLI 执行失败（exit=${String(exitCode)}）`,
  };
}

export function dispatch(
  location: CliLocation,
  options: DispatchOptions,
): Promise<Result<DispatchResult>> {
  const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const startedAt = Date.now();

  return new Promise<Result<DispatchResult>>((resolvePromise) => {
    const child = spawn(location.nodePath, [location.scriptPath, ...argsFor(options)], {
      cwd: options.cwd,
      env: buildCleanEnv(location),
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
    });

    let stdout = '';
    let stderr = '';
    let overflow = false;
    let settled = false;

    const finish = (result: Result<DispatchResult>): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolvePromise(result);
    };

    const timer = setTimeout(() => {
      child.kill();
      finish(fail(ERROR_CODES.ADAPTER_UNAVAILABLE, `CLI 超时（${timeoutMs}ms）`, { sessionId: options.sessionId }));
    }, timeoutMs);

    child.stdout?.on('data', (chunk: Buffer) => {
      stdout += chunk.toString('utf8');
      if (stdout.length > MAX_OUTPUT_BYTES) {
        overflow = true;
        child.kill();
      }
    });
    child.stderr?.on('data', (chunk: Buffer) => {
      stderr += chunk.toString('utf8');
    });

    child.once('error', (error) => {
      finish(fail(ERROR_CODES.ADAPTER_UNAVAILABLE, '无法启动 CLI', { reason: error.message }));
    });

    child.once('close', (exitCode) => {
      if (overflow) {
        finish(fail(ERROR_CODES.ADAPTER_UNAVAILABLE, 'CLI 输出超过 8MB，已中止'));
        return;
      }
      if (exitCode !== 0) {
        const failure = classifyFailure(stderr, exitCode);
        finish(fail(failure.code, failure.message, { stderr: stderr.slice(-2000) }));
        return;
      }
      const parsed = parseCliOutput(stdout);
      if (parsed === null) {
        finish(
          fail(ERROR_CODES.ADAPTER_UNAVAILABLE, '无法解析 CLI 输出', {
            stdoutHead: stdout.slice(0, 500),
            stderrTail: stderr.slice(-500),
          }),
        );
        return;
      }
      finish(
        ok({
          reply: parsed.reply,
          sessionId: parsed.sessionId || options.sessionId,
          usage: parsed.usage,
          durationMs: Date.now() - startedAt,
        }),
      );
    });
  });
}
