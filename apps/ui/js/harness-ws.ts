/**
 * 桌面端 Harness 事件 WebSocket 客户端。
 *
 * 连接 Wails 壳启动的 127.0.0.1 随机端口 WS 服务：
 *   - token 经 WebSocket subprotocol 传递（不放 URL/query）；
 *   - 连接后发送 subscribe{sessionId, since}，服务端先重放事件日志再推送实时事件；
 *   - 发现 seq 缺口时在同一连接上重新 subscribe（服务端按新 since 重放）；
 *   - 断线由调用方（HarnessAgent）捕获 Promise reject 后用最新 since 重连。
 */

import { apiHarnessStreamInfo } from './api.js';
import type {
  HarnessEvent, HarnessStreamInfoResponse, HarnessWSServerMessage,
} from './types.js';

let streamInfoPromise: Promise<HarnessStreamInfoResponse> | null = null;

function loadStreamInfo(): Promise<HarnessStreamInfoResponse> {
  if (streamInfoPromise === null) {
    streamInfoPromise = (async () => {
      const res = await apiHarnessStreamInfo();
      if (!res.ok || res.data === undefined || !res.data.url || !res.data.token) {
        throw new Error(res.error ?? '读取本地事件流信息失败');
      }
      return res.data;
    })().catch((err) => {
      streamInfoPromise = null;
      throw err;
    });
  }
  return streamInfoPromise;
}

function messageText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/**
 * 订阅某个会话的 WS 事件流，直到 signal abort 或连接异常结束。
 * 正常结束（abort）resolve；连接失败/服务端 error 帧/意外断开 reject。
 */
export function streamHarnessEventsWS(
  sessionId: string,
  since: number,
  onEvent: (event: HarnessEvent) => void,
  signal?: AbortSignal,
  onOpen?: () => void,
): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      resolve();
      return;
    }
    let settled = false;
    let socket: WebSocket | null = null;
    let abortListener: (() => void) | null = null;
    let lastSeq = since;
    let resyncing = false;

    const detach = (): void => {
      if (abortListener !== null) {
        signal?.removeEventListener('abort', abortListener);
        abortListener = null;
      }
      if (socket !== null) {
        socket.onopen = null;
        socket.onmessage = null;
        socket.onclose = null;
        socket.onerror = null;
      }
    };

    const finish = (err?: Error): void => {
      if (settled) return;
      settled = true;
      detach();
      if (err !== undefined) reject(err);
      else resolve();
    };

    const subscribeMessage = (sinceSeq: number): string => JSON.stringify({
      op: 'subscribe', sessionId, since: sinceSeq,
    });

    const onAbort = (): void => {
      const current = socket;
      finish();
      if (current !== null) {
        try {
          current.close(1000, 'aborted');
        } catch {
          /* 连接已断开 */
        }
      }
    };

    void (async () => {
      let info: HarnessStreamInfoResponse;
      try {
        info = await loadStreamInfo();
      } catch (err) {
        finish(new Error(messageText(err)));
        return;
      }
      if (settled || signal?.aborted) {
        finish();
        return;
      }
      try {
        // 在调用时读取全局 WebSocket，便于测试注入 fake 实现。
        const SocketCtor = globalThis.WebSocket;
        if (typeof SocketCtor !== 'function') {
          finish(new Error('当前环境不支持 WebSocket'));
          return;
        }
        socket = new SocketCtor(info.url, ['baton.v1', `baton.token.${info.token}`]);
      } catch (err) {
        finish(new Error(messageText(err)));
        return;
      }

      const current = socket;
      current.onopen = () => {
        if (settled) return;
        try {
          current.send(subscribeMessage(lastSeq));
        } catch (err) {
          finish(new Error(messageText(err)));
          return;
        }
        onOpen?.();
      };
      current.onmessage = (event: MessageEvent) => {
        if (settled) return;
        let msg: HarnessWSServerMessage;
        try {
          const raw = typeof event.data === 'string' ? event.data : String(event.data);
          msg = JSON.parse(raw) as HarnessWSServerMessage;
        } catch {
          return;
        }
        if (msg === null || typeof msg !== 'object') return;
        if (msg.type === 'error') {
          if (msg.sessionId !== undefined && msg.sessionId !== '' && msg.sessionId !== sessionId) return;
          finish(new Error(msg.message || '本地事件流错误'));
          return;
        }
        if (msg.type !== 'event' || msg.sessionId !== sessionId || msg.event === undefined) return;
        const ev = msg.event;
        if (typeof ev.seq !== 'number' || typeof ev.type !== 'string') return;
        if (ev.seq <= lastSeq) return;
        if (ev.seq > lastSeq + 1) {
          // 缺口：重新 subscribe，由服务端按 lastSeq 从事件日志重放补齐；当前
          // 事件会在重放中按序再次到达，不直接交付以免乱序。重放期间的后续
          // 乱序/超前帧先忽略，避免重复触发 subscribe。
          if (resyncing) return;
          resyncing = true;
          try {
            current.send(subscribeMessage(lastSeq));
          } catch (err) {
            finish(new Error(messageText(err)));
          }
          return;
        }
        resyncing = false;
        lastSeq = ev.seq;
        onEvent(ev);
      };
      current.onerror = () => {
        // 浏览器随后会触发 close；这里不重复报错，由 onclose 统一处理。
      };
      current.onclose = (event: CloseEvent) => {
        if (settled) return;
        if (signal?.aborted) {
          finish();
          return;
        }
        const reason = event?.reason ? `：${event.reason}` : '';
        finish(new Error(`本地事件流已断开${reason}`));
      };

      abortListener = onAbort;
      signal?.addEventListener('abort', onAbort, { once: true });
      if (signal?.aborted) onAbort();
    })();
  });
}
