import { request as httpRequest, type IncomingMessage } from 'node:http';
import { fail, ok, type Result } from '../../domain/result.js';

/**
 * dsh Web API 客户端。
 *
 * 两点必须遵守（实测得来）：
 * 1. token 只能用一次：`GET /?token=<t>` 会 303 + Set-Cookie，之后所有请求靠 cookie；
 * 2. 一元调用走 `POST /api/<endpoint>`，body 必须包成
 *    `{type:'client-request', rpcId, method, payload:{args:{request:{...}}}}`，
 *    且 endpoint 用斜杠（`session/prompt`），点号是网关自建路由不是 typert 方法。
 */

const DEFAULT_TIMEOUT_MS = 15_000;

export interface DshWebClientOptions {
  readonly baseUrl: string;
  readonly timeoutMs?: number | undefined;
}

interface ServerResponse {
  readonly type?: string;
  readonly rpcId?: string;
  readonly result?:
    | { readonly ok: true; readonly value?: unknown }
    | { readonly ok: false; readonly error?: { readonly code?: string; readonly message?: string } };
}

export class DshWebClient {
  private cookie = '';
  private seq = 0;

  constructor(private readonly options: DshWebClientOptions) {}

  get authenticated(): boolean {
    return this.cookie.length > 0;
  }

  private get timeoutMs(): number {
    return this.options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  }

  /** 用一次性 token 换取会话 cookie */
  async authenticate(token: string): Promise<Result<string>> {
    const url = `${this.options.baseUrl}/?token=${encodeURIComponent(token)}`;
    return new Promise<Result<string>>((resolve) => {
      const req = httpRequest(url, { method: 'GET', timeout: this.timeoutMs }, (res: IncomingMessage) => {
        res.resume();
        const raw = res.headers['set-cookie'];
        const cookies = Array.isArray(raw) ? raw : raw === undefined ? [] : [raw];
        const picked = cookies
          .map((line) => line.split(';')[0]?.trim() ?? '')
          .filter((pair) => pair.startsWith('dsh-auth-'));
        if (picked.length === 0) {
          resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 未返回鉴权 cookie（HTTP ${res.statusCode ?? 0}）`));
          return;
        }
        this.cookie = picked.join('; ');
        resolve(ok(this.cookie));
      });
      req.on('timeout', () => {
        req.destroy();
        resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', 'dsh web 鉴权超时'));
      });
      req.on('error', (error) => {
        resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 鉴权失败: ${error.message}`));
      });
      req.end();
    });
  }

  /** 一元 RPC。endpoint 形如 `session/prompt`。 */
  async call<T>(endpoint: string, request: unknown): Promise<Result<T>> {
    if (!this.authenticated) {
      return fail('BATON_E_ADAPTER_UNAVAILABLE', 'dsh web 尚未鉴权');
    }
    this.seq += 1;
    const body = JSON.stringify({
      type: 'client-request',
      rpcId: `baton-${this.seq}`,
      method: endpoint,
      payload: { args: { request } },
    });
    const url = `${this.options.baseUrl}/api/${endpoint}`;

    return new Promise<Result<T>>((resolve) => {
      const req = httpRequest(
        url,
        {
          method: 'POST',
          timeout: this.timeoutMs,
          headers: {
            'Content-Type': 'application/json',
            'Content-Length': Buffer.byteLength(body),
            Cookie: this.cookie,
          },
        },
        (res: IncomingMessage) => {
          const chunks: Buffer[] = [];
          res.on('data', (chunk: Buffer) => chunks.push(chunk));
          res.on('end', () => {
            const text = Buffer.concat(chunks).toString('utf8');
            if (text.length === 0) {
              resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 返回空响应（HTTP ${res.statusCode ?? 0}）`));
              return;
            }
            let parsed: ServerResponse;
            try {
              parsed = JSON.parse(text) as ServerResponse;
            } catch {
              resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 返回非 JSON：${text.slice(0, 120)}`));
              return;
            }
            const result = parsed.result;
            if (result === undefined) {
              resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 响应缺少 result：${text.slice(0, 120)}`));
              return;
            }
            if (!result.ok) {
              const code = result.error?.code ?? 'gateway/unknown';
              const message = result.error?.message ?? 'dsh web 调用失败';
              resolve(fail('BATON_E_ADAPTER_TARGET', `${message}（${code}）`, { endpoint }));
              return;
            }
            resolve(ok((result.value ?? null) as T));
          });
        },
      );
      req.on('timeout', () => {
        req.destroy();
        resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `${endpoint} 超时（${this.timeoutMs}ms）`));
      });
      req.on('error', (error) => {
        resolve(fail('BATON_E_ADAPTER_UNAVAILABLE', `dsh web 请求失败: ${error.message}`));
      });
      req.write(body);
      req.end();
    });
  }
}
