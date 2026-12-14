import { spawn, type ChildProcess } from 'node:child_process';
import { existsSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { findLatestSession } from '../../adapters/dsh/locator.js';
import type {
  AgentKey,
  Channel,
  ChannelCapabilities,
  SendInput,
  SendResult,
} from '../../ports/channel.js';
import { DshWebClient } from './client.js';

/**
 * dsh Web 通道：直接调 dsh 的本地 Web API，写进**和桌面端同一份会话**。
 *
 * 为什么不是 ACP：ACP 起的是独立运行时，写进 `~/.codebuddy` / 独立 profile，
 * 桌面端窗口看不到。dsh 的 Web API 才是浏览器 UI 自己走的那条路——
 * 同一会话，同一 inbox，才是真正的「同会话双端」。
 *
 * token 不持久化（每次启动随机），所以通道自己拉起一个 dsh 实例：
 * 用独立端口，从 stdout 读 `dsh web: http://.../?token=...`。
 */

const DEFAULT_PORT = 3081;
const START_TIMEOUT_MS = 90_000;
const AGENT: AgentKey = 'dsh';

export interface DshWebChannelOptions {
  readonly cwd: string;
  readonly port?: number | undefined;
  /** 复用外部已鉴权的实例时直接给 token，跳过启动 */
  readonly token?: string | undefined;
  readonly command?: string | undefined;
}

/** dsh 要求 node >= 24.9；它自带的运行时正好满足，优先用它 */
function dshNodeBinDir(): string | null {
  const candidate = join(
    homedir(),
    '.dsh',
    'dsh-runtimes',
    'dsh-primary-runtime',
    'dependencies',
    'node',
    'bin',
  );
  return existsSync(candidate) ? candidate : null;
}

/** shell: true 时 kill() 只杀 shell，node 子进程会变孤儿占住端口，必须杀进程树 */
function killTree(child: ChildProcess): Promise<void> {
  if (child.pid === undefined) return Promise.resolve();
  if (process.platform === 'win32') {
    return new Promise<void>((resolve) => {
      const killer = spawn('taskkill', ['/T', '/F', '/PID', String(child.pid)], { stdio: 'ignore' });
      killer.once('exit', () => resolve());
      killer.once('error', () => resolve());
    });
  }
  child.kill();
  return Promise.resolve();
}

function readToken(proc: ChildProcess, timeoutMs: number): Promise<string | null> {
  const stdout = proc.stdout;
  if (stdout === null) return Promise.resolve(null);

  return new Promise<string | null>((resolve) => {
    let settled = false;
    const finish = (value: string | null): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      reader.close();
      resolve(value);
    };
    const timer = setTimeout(() => finish(null), timeoutMs);
    const reader = createInterface({ input: stdout, crlfDelay: Infinity });
    reader.on('line', (line) => {
      const match = /dsh web:\s*(http:\/\/\S+)/u.exec(line);
      if (match?.[1] === undefined) return;
      try {
        const token = new URL(match[1]).searchParams.get('token');
        finish(token);
      } catch {
        finish(null);
      }
    });
    proc.once('exit', () => finish(null));
  });
}

export function createDshWebChannel(options: DshWebChannelOptions): Channel {
  const port = options.port ?? Number(process.env.BATON_DSH_PORT ?? DEFAULT_PORT);
  const client = new DshWebClient({ baseUrl: `http://127.0.0.1:${String(port)}` });
  const capabilities: ChannelCapabilities = { send: true, stream: false, cancel: true };

  let proc: ChildProcess | null = null;
  let ready: Promise<void> | null = null;
  /** 本通道自己创建的会话；dsh 的写句柄独占，桌面端持有既有会话时只能另开 */
  let ownSessionId: string | null = null;

  async function ensureReady(): Promise<void> {
    if (ready !== null) return ready;
    ready = (async () => {
      if (options.token !== undefined) {
        const authed = await client.authenticate(options.token);
        if (!authed.ok) throw new Error(authed.error.message);
        return;
      }

      const nodeDir = dshNodeBinDir();
      const env: NodeJS.ProcessEnv = { ...process.env };
      if (nodeDir !== null) {
        env.PATH = `${nodeDir};${process.env.PATH ?? ''}`;
      }

      const child = spawn(
        options.command ?? 'npx',
        ['--yes', '@deepseek-ai/dsh@latest', 'web', '--port', String(port), '--no-open'],
        {
          cwd: options.cwd,
          env,
          stdio: ['ignore', 'pipe', 'pipe'],
          shell: process.platform === 'win32',
          windowsHide: true,
        },
      );
      proc = child;
      child.stderr?.on('data', () => undefined);
      child.once('exit', () => {
        proc = null;
        ready = null;
      });

      const token = await readToken(child, START_TIMEOUT_MS);
      if (token === null) {
        killTree(child);
        proc = null;
        throw new Error('dsh web 未在规定时间内输出 token');
      }
      const authed = await client.authenticate(token);
      if (!authed.ok) throw new Error(authed.error.message);
    })();

    try {
      await ready;
    } catch (error) {
      ready = null;
      throw error instanceof Error ? error : new Error(String(error));
    }
  }

  /** 未显式指定会话时，取当前项目下最新的 dsh 会话——与读取层同源 */
  function resolveSessionId(input: SendInput): string | null {
    if (input.sessionId !== undefined && input.sessionId.length > 0) return input.sessionId;
    if (ownSessionId !== null) return ownSessionId;
    const latest = findLatestSession(options.cwd);
    return latest?.sessionId ?? null;
  }

  /** 新建一个归本通道所有的会话（写句柄独占，不能抢桌面端的既有会话） */
  async function createOwnSession(): Promise<string> {
    const created = await client.call<{ sessionId?: string }>('session/create', {
      cwd: options.cwd,
    });
    if (!created.ok) throw new Error(created.error.message);
    const sid = created.data?.sessionId;
    if (typeof sid !== 'string' || sid.length === 0) {
      throw new Error('session/create 未返回 sessionId');
    }
    ownSessionId = sid;
    return sid;
  }

  return {
    kind: 'web',
    agent: AGENT,
    capabilities: () => capabilities,

    async send(input: SendInput): Promise<SendResult> {
      await ensureReady();
      let sessionId = resolveSessionId(input);
      if (sessionId === null) {
        sessionId = await createOwnSession();
      }

      const requestId = `baton-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
      const payload = {
        requestId,
        sessionId,
        mode: 'queue',
        content: [{ type: 'text', text: input.text }],
        clientTimeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      };

      let result = await client.call<{ accepted?: boolean }>('session/prompt', payload);
      // 既有会话被桌面端持有写句柄时，改用自己的新会话重试一次
      if (!result.ok && result.error.message.includes('writer-held')) {
        ownSessionId = null;
        sessionId = await createOwnSession();
        result = await client.call<{ accepted?: boolean }>('session/prompt', {
          ...payload,
          sessionId,
          requestId: `baton-${Date.now().toString(36)}-retry`,
        });
      }
      if (!result.ok) throw new Error(result.error.message);

      return {
        mode: 'web',
        accepted: result.data.accepted === true,
        sessionId,
        chars: input.text.length,
      };
    },

    async cancel(): Promise<void> {
      if (!client.authenticated) return;
      const sid = ownSessionId ?? findLatestSession(options.cwd)?.sessionId ?? null;
      if (sid === null) return;
      await client.call('session/cancel', { sessionId: sid });
    },

    async close(): Promise<void> {
      const child = proc;
      proc = null;
      ready = null;
      ownSessionId = null;
      if (child !== null) await killTree(child);
    },
  };
}
