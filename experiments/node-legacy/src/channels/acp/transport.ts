import { spawn, type ChildProcess } from 'node:child_process';
import { createInterface, type Interface } from 'node:readline';

/**
 * ACP 的 stdio 传输：JSON-RPC 2.0，ndjson 分帧（一行一个消息）。
 *
 * 两个必须遵守的细节：
 * 1. 子进程必须清空继承的 `CODEBUDDY_*` 环境变量，否则一律返回 Authentication required；
 * 2. stdout 只允许出现 JSON 行，非 JSON 直接丢弃，不能让它污染请求响应匹配。
 */

const REQUEST_TIMEOUT_MS = 30_000;

export interface AcpTransportOptions {
  readonly command: string;
  readonly args: readonly string[];
  readonly cwd: string;
}

interface Pending {
  readonly resolve: (value: unknown) => void;
  readonly reject: (error: Error) => void;
  readonly timer: NodeJS.Timeout;
}

export class AcpTransport {
  private proc: ChildProcess | null = null;
  private reader: Interface | null = null;
  private readonly pending = new Map<number, Pending>();
  private notificationHandler: ((msg: Record<string, unknown>) => void) | null = null;
  private requestHandler: ((msg: Record<string, unknown>, id: number | string) => void) | null = null;
  private seq = 0;
  private starting: Promise<void> | null = null;
  private exited = false;

  constructor(private readonly options: AcpTransportOptions) {}

  onNotification(handler: (msg: Record<string, unknown>) => void): void {
    this.notificationHandler = handler;
  }

  /** agent 反向发来的请求（如 session/request_permission），必须响应否则对方一直等 */
  onRequest(handler: (msg: Record<string, unknown>, id: number | string) => void): void {
    this.requestHandler = handler;
  }

  respond(id: number | string, result: unknown): void {
    const proc = this.proc;
    if (proc === null || proc.stdin === null) return;
    proc.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', id, result })}\n`);
  }

  get running(): boolean {
    return this.proc !== null && !this.exited;
  }

  private handleLine(line: string): void {
    const trimmed = line.trim();
    if (trimmed.length === 0) return;
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(trimmed) as Record<string, unknown>;
    } catch {
      return;
    }
    const rawId = msg.id;

    // 带 method 的是对方发来的消息：有 id 为请求（需响应），无 id 为通知
    if (typeof msg.method === 'string') {
      if (typeof rawId === 'number' || typeof rawId === 'string') {
        this.requestHandler?.(msg, rawId);
      } else {
        this.notificationHandler?.(msg);
      }
      return;
    }

    if (typeof rawId !== 'number') return;
    const pending = this.pending.get(rawId);
    if (pending === undefined) return;
    this.pending.delete(rawId);
    clearTimeout(pending.timer);
    if (msg.error !== undefined) {
      const error = msg.error as { message?: string; code?: number };
      pending.reject(new Error(error.message ?? `ACP 请求失败（code=${String(error.code)}）`));
    } else {
      pending.resolve(msg.result);
    }
  }

  private failAll(reason: string): void {
    for (const [id, pending] of this.pending) {
      clearTimeout(pending.timer);
      pending.reject(new Error(reason));
      this.pending.delete(id);
    }
  }

  async start(): Promise<void> {
    if (this.running) return;
    if (this.starting !== null) return this.starting;

    this.exited = false;
    this.starting = new Promise<void>((resolve, reject) => {
      let settled = false;
      const env: NodeJS.ProcessEnv = { ...process.env };
      for (const key of Object.keys(env)) {
        if (key.startsWith('CODEBUDDY_')) delete env[key];
      }

      const proc = spawn(this.options.command, [...this.options.args], {
        cwd: this.options.cwd,
        env,
        stdio: ['pipe', 'pipe', 'pipe'],
        shell: process.platform === 'win32',
        windowsHide: true,
      });
      this.proc = proc;

      if (proc.stdout === null) {
        reject(new Error('ACP 进程无 stdout'));
        return;
      }
      this.reader = createInterface({ input: proc.stdout, crlfDelay: Infinity });
      this.reader.on('line', (line) => this.handleLine(line));
      proc.stderr?.on('data', () => undefined);

      proc.once('spawn', () => {
        settled = true;
        resolve();
      });
      proc.once('error', (error) => {
        this.proc = null;
        this.starting = null;
        if (!settled) reject(error instanceof Error ? error : new Error(String(error)));
      });
      proc.once('exit', (code, signal) => {
        this.exited = true;
        this.proc = null;
        this.starting = null;
        this.failAll(`ACP 进程退出（code=${String(code)}, signal=${String(signal)}）`);
      });
    });

    await this.starting;
  }

  request(method: string, params: unknown, timeoutMs = REQUEST_TIMEOUT_MS): Promise<unknown> {
    const proc = this.proc;
    if (proc === null || proc.stdin === null) {
      return Promise.reject(new Error('ACP 进程未启动'));
    }
    this.seq += 1;
    const id = this.seq;
    const payload = `${JSON.stringify({ jsonrpc: '2.0', id, method, params })}\n`;

    return new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`${method} 超时（${timeoutMs}ms）`));
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      proc.stdin?.write(payload);
    });
  }

  notify(method: string, params: unknown): void {
    const proc = this.proc;
    if (proc === null || proc.stdin === null) return;
    proc.stdin.write(`${JSON.stringify({ jsonrpc: '2.0', method, params })}\n`);
  }

  async close(): Promise<void> {
    const proc = this.proc;
    if (proc === null) return;
    this.reader?.close();
    this.reader = null;
    this.failAll('ACP 传输已关闭');
    proc.stdin?.end();
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        proc.kill();
        resolve();
      }, 2000);
      proc.once('exit', () => {
        clearTimeout(timer);
        resolve();
      });
    });
    this.proc = null;
    this.starting = null;
  }
}
