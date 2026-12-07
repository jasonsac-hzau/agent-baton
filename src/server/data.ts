import { findLatestSession } from '../adapters/workbuddy/locator.js';
import { finalizeEvents } from '../adapters/workbuddy/parser.js';
import { readSessionIncremental } from './session-cache.js';
import { watchDsh } from '../adapters/dsh/parser.js';
import { findLatestSession as findDatalensSession, listWorkspaces } from '../adapters/datalens/locator.js';
import { parseDatalensSession } from '../adapters/datalens/parser.js';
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

const SUPPORTED = new Set(['workbuddy', 'dsh', 'datalens']);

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

  const loaded = await loadEvents(rootPath, options.agent);
  if (!loaded.ok) return loaded;

  const all = aggregateTurns(loaded.data.events);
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
    session: loaded.data.session,
    sessionPath: loaded.data.sessionPath,
    turns: withContent,
    total: all.length,
    updatedAt: new Date().toISOString(),
  });
}

interface LoadedEvents {
  readonly events: readonly import('../shared/event.js').StreamEvent[];
  readonly session: string;
  readonly sessionPath: string;
}

/** 按 agent 分派到各自的读取实现；两者都做增量，未变化时零解析 */
async function loadEvents(rootPath: string, agent: string): Promise<Result<LoadedEvents>> {
  if (agent === 'datalens') {
    const session = findDatalensSession(rootPath);
    if (session === null) {
      return fail(ERROR_CODES.STREAM_UNREADABLE, '未找到该项目在 CaDt-DataLens 下的会话', {
        expected: 'APPDATA/CandySweet/CaDt-DataLens/ai-sessions',
        availableWorkspaces: listWorkspaces().slice(0, 8),
      });
    }
    const parsed = await parseDatalensSession(session, { agent });
    return ok({
      events: parsed.events,
      session: parsed.title.length > 0 ? `${parsed.sessionId}·${parsed.title}` : parsed.sessionId,
      sessionPath: parsed.sessionPath,
    });
  }

  if (agent === 'dsh') {
    const dsh = await watchDsh(rootPath);
    if (!dsh.ok) return dsh;
    return ok({
      events: dsh.data.events,
      session: dsh.data.sessionId,
      sessionPath: dsh.data.sessionPath,
    });
  }

  const latest = findLatestSession(rootPath);
  if (latest === null) {
    return fail(ERROR_CODES.STREAM_UNREADABLE, '未找到该项目在该工具的会话文件', { rootPath });
  }
  const { state } = await readSessionIncremental(latest.path, {
    rootPath,
    agent,
    session: latest.sessionId,
  });
  return ok({
    events: finalizeEvents(state),
    session: latest.sessionId,
    sessionPath: latest.path,
  });
}
