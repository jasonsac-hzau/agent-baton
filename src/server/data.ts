import { watchWorkBuddy } from '../adapters/workbuddy/adapter.js';
import { aggregateTurns, recentTurns, type Turn } from '../domain/turns.js';
import { fail, ok, type Result } from '../domain/result.js';
import { ERROR_CODES } from '../shared/codes.js';

export interface CollectOptions {
  readonly agent: string;
  readonly limit: number;
  /** 指定轮的 id，只有该轮保留回复全文，其余剥离以控制传输体积 */
  readonly detailTurnId?: string | undefined;
}

export interface TurnsPayload {
  readonly agent: string;
  readonly session: string;
  readonly sessionPath: string;
  readonly turns: readonly Turn[];
  readonly total: number;
  readonly updatedAt: string;
}

const SUPPORTED = new Set(['workbuddy']);

export async function collectTurns(
  rootPath: string,
  options: CollectOptions,
): Promise<Result<TurnsPayload>> {
  if (!SUPPORTED.has(options.agent)) {
    return fail(
      ERROR_CODES.ADAPTER_UNAVAILABLE,
      `暂只支持 ${[...SUPPORTED].join(' / ')}，收到 ${options.agent}`,
      { agent: options.agent },
    );
  }

  const watch = await watchWorkBuddy(rootPath, { limit: 4000 });
  if (watch === null) {
    return fail(ERROR_CODES.STREAM_UNREADABLE, '未找到该项目在该工具的会话文件', { rootPath });
  }

  const all = aggregateTurns(watch.events);
  const turns = recentTurns(all, options.limit);
  const withContent = turns.map((turn) =>
    turn.id === options.detailTurnId
      ? turn
      : {
          ...turn,
          steps: turn.steps.map((s) => {
            if (s.content === undefined) return s;
            const { content: _dropped, ...rest } = s;
            return rest;
          }),
        },
  );

  return ok({
    agent: options.agent,
    session: watch.events[0]?.session ?? '',
    sessionPath: watch.sessionPath,
    turns: withContent,
    total: all.length,
    updatedAt: new Date().toISOString(),
  });
}
