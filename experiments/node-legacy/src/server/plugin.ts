import { spawn, type ChildProcess } from 'node:child_process';
import { createInterface, type Interface } from 'node:readline';
import type { ErrorCode } from '../shared/codes.js';
import type { Failure } from '../domain/result.js';

export interface AdapterCapabilities {
  /** 能否由程序直接写入输入框并提交 */
  readonly write: boolean;
  /** 能否把文本交给系统剪贴板（写入不可用时的降级路径） */
  readonly clipboard: boolean;
}

export interface PluginResult {
  readonly ok: boolean;
  readonly result?: unknown;
  readonly error?: { readonly code: string; readonly message: string; readonly detail?: unknown };
}

interface Pending {
  readonly resolve: (value: unknown) => void;
  readonly reject: (error: Failure) => void;
  readonly timer: NodeJS.Timeout;
}

const CALL_TIMEOUT_MS = 10_000;
const PROBE_TIMEOUT_MS = 5_000;

/** 适配器错误码 → 领域错误码。适配器是独立进程，不能让它决定 HTTP 语义。 */
const ADAPTER_CODE_MAP: Record<string, ErrorCode> = {
  ADAPTER_UNAVAILABLE: 'BATON_E_ADAPTER_UNAVAILABLE',
  ADAPTER_TARGET_NOT_FOUND: 'BATON_E_ADAPTER_TARGET',
  ADAPTER_WRITE_FAILED: 'BATON_E_ADAPTER_WRITE',
  ADAPTER_BAD_REQUEST: 'BATON_E_USAGE',
};

/**
 * UIA 适配器进程管理。协议见 docs/20-spec/ADAPTER-PROTOCOL.md：
 * stdin 每行一个请求，stdout 每行一个响应，含 event 字段的是事件。
 */
export class UiaAdapter {
  private proc: ChildProcess | null = null;
  private reader: Interface | null = null;
  private readonly pending = new Map<string, Pending>();
  private seq = 0;
  private starting: Promise<void> | null = null;
  private caps: AdapterCapabilities = { write: false, clipboard: true };

  constructor(
    private readonly pythonPath: string,
    private readonly scriptPath: string,
  ) {}

  private handleLine(line: string): void {
    let msg: Record<string, unknown>;
    try {
      msg = JSON.parse(line) as Record<string, unknown>;
    } catch {
      return;
    }
    if (typeof msg.event === 'string') return;
    const id = typeof msg.id === 'string' ? msg.id : '';
    const pending = this.pending.get(id);
    if (pending === undefined) return;
    this.pending.delete(id);
    clearTimeout(pending.timer);
    if (msg.ok === true) pending.resolve(msg.result);
    else {
      const error = (msg.error ?? {}) as { code?: string; message?: string; detail?: unknown };
      const adapterCode = error.code ?? '';
      pending.reject({
        code: ADAPTER_CODE_MAP[adapterCode] ?? 'BATON_E_INTERNAL',
        message: error.message ?? '适配器返回失败',
        detail: { adapterCode, ...(error.detail === undefined ? {} : { diagnostic: error.detail }) },
      });
    }
  }

  private failAll(reason: string): void {
    for (const [id, pending] of this.pending) {
      clearTimeout(pending.timer);
      pending.reject({ code: 'BATON_E_ADAPTER_UNAVAILABLE', message: reason });
      this.pending.delete(id);
    }
  }

  async start(): Promise<void> {
    if (this.proc !== null) return;
    if (this.starting !== null) return this.starting;

    this.starting = new Promise<void>((resolve, reject) => {
      let settled = false;
      const proc = spawn(this.pythonPath, [this.scriptPath], {
        stdio: ['pipe', 'pipe', 'pipe'],
        windowsHide: true,
      });
      this.proc = proc;

      if (proc.stdout === null) {
        reject(new Error('适配器无 stdout'));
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
        if (!settled) reject(error);
      });
      proc.once('exit', () => {
        this.proc = null;
        this.starting = null;
        this.failAll('适配器进程已退出');
      });
    });

    await this.starting;

    const probe = await this.call('probe', {}, PROBE_TIMEOUT_MS);
    const info = probe as {
      protocol?: number;
      available?: boolean;
      capabilities?: { write?: boolean; clipboard?: boolean };
    };
    if (info.protocol !== 1) {
      await this.close();
      throw new Error(`适配器协议版本不匹配：${String(info.protocol)}`);
    }
    this.caps = {
      write: info.available === true && info.capabilities?.write === true,
      clipboard: info.capabilities?.clipboard !== false,
    };
  }

  call(method: string, params: unknown, timeoutMs = CALL_TIMEOUT_MS): Promise<unknown> {
    const proc = this.proc;
    if (proc === null || proc.stdin === null) {
      return Promise.reject<unknown>({
        code: 'BATON_E_ADAPTER_UNAVAILABLE',
        message: '适配器未启动',
      } satisfies Failure);
    }

    this.seq += 1;
    const id = `r-${this.seq}`;
    const payload = `${JSON.stringify({ id, method, params })}\n`;

    return new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject({ code: 'BATON_E_ADAPTER_UNAVAILABLE', message: `${method} 超时` } satisfies Failure);
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      proc.stdin?.write(payload);
    });
  }

  /** 能力在 probe 后确定，未就绪时按「不可写」处理，避免误伤目标编辑器 */
  capabilities(): AdapterCapabilities {
    return this.caps;
  }

  async write(text: string, submit: boolean): Promise<{ submitted: boolean; chars: number }> {
    await this.start();
    const result = await this.call('write', { text, submit });
    const payload = result as { submitted?: boolean; chars?: number };
    return { submitted: payload.submitted === true, chars: payload.chars ?? 0 };
  }

  async close(): Promise<void> {
    const proc = this.proc;
    this.proc = null;
    this.starting = null;
    this.reader?.close();
    this.reader = null;
    this.failAll('适配器已关闭');
    if (proc === null) return;
    try {
      proc.stdin?.write(`${JSON.stringify({ id: 'r-close', method: 'shutdown', params: {} })}\n`);
    } catch {
      /* 进程可能已退出 */
    }
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        proc.kill();
        resolve();
      }, 3000);
      proc.once('exit', () => {
        clearTimeout(timer);
        resolve();
      });
    });
  }
}
