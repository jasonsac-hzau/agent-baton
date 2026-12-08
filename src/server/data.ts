import { findLatestSession } from '../adapters/workbuddy/locator.js';
import { finalizeEvents } from '../adapters/workbuddy/parser.js';
import { readSessionIncremental } from './session-cache.js';
import { watchDsh } from '../adapters/dsh/parser.js';
import { findLatestSession as findDatalensSession, listWorkspaces } from '../adapters/datalens/locator.js';
import { parseDatalensSession } from '../adapters/datalens/parser.js';
import { aggregateTurns, recentTurns, type Turn } from '../domain/turns.js';
import { buildTimeline, type TimelineResult } from '../domain/timeline.js';
import { buildMessages, type ChatMessage } from '../domain/messages.js';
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

  const loaded = await collectEvents(rootPath, options.agent);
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

export interface LoadedEvents {
  readonly events: readonly import('../shared/event.js').StreamEvent[];
  readonly session: string;
  readonly sessionPath: string;
}

/** 按 agent 分派到各自的读取实现；三者都做增量，未变化时零解析 */
export async function collectEvents(rootPath: string, agent: string): Promise<Result<LoadedEvents>> {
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

export interface TimelinePayload {
  readonly workspace: string;
  readonly timeline: TimelineResult;
  /** 该工作区下不可用的工具与原因，前端据此显示「未接入 / 无会话」 */
  readonly skipped: ReadonlyArray<{ agent: string; reason: string }>;
}

/**
 * 并行视图：三个工具同时读，合并成一条时间线。
 * 单个工具读不到不报错——并行时某个工具没动过属于正常状态。
 */
export async function collectTimeline(
  rootPath: string,
  options: { agents: readonly string[]; limit: number },
): Promise<TimelinePayload> {
  const inputs: Array<{ agent: string; events: readonly import('../shared/event.js').StreamEvent[] }> = [];
  const skipped: Array<{ agent: string; reason: string }> = [];

  for (const agent of options.agents) {
    const loaded = await collectEvents(rootPath, agent);
    if (!loaded.ok) {
      skipped.push({ agent, reason: loaded.error.message });
      continue;
    }
    inputs.push({ agent, events: loaded.data.events });
  }

  return {
    workspace: rootPath,
    timeline: buildTimeline(inputs, { limit: options.limit }),
    skipped,
  };
}

export interface MessagesPayload {
  readonly workspace: string;
  readonly agent: string;
  readonly messages: readonly ChatMessage[];
  readonly hasMore: boolean;
  /** full=首次加载，incremental=只含 since 之后的新消息 */
  readonly mode: 'full' | 'incremental';
  /** 下一条请求的 since 值 */
  readonly cursor: string;
  readonly activity: TimelineResult['activity'];
  readonly conflicts: TimelineResult['conflicts'];
  readonly skipped: ReadonlyArray<{ agent: string; reason: string }>;
}

const ALL_AGENTS = ['workbuddy', 'dsh', 'datalens'] as const;

/**
 * 聊天视图的唯一数据源：消息 + 活跃度 + 冲突一次返回。
 *
 * 三个接口各自解析一遍同一批会话是浪费——这里读一次事件，投影出消息与时间线。
 * `agent=all` 为群聊，其余为单聊。
 */
export async function collectMessages(
  rootPath: string,
  options: {
    agent: string;
    limit: number;
    before?: string | undefined;
    since?: string | undefined;
  },
): Promise<MessagesPayload> {
  const targets = options.agent === 'all' ? [...ALL_AGENTS] : [options.agent];
  const inputs: Array<{ agent: string; events: readonly import('../shared/event.js').StreamEvent[] }> = [];
  const skipped: Array<{ agent: string; reason: string }> = [];

  for (const agent of targets) {
    const loaded = await collectEvents(rootPath, agent);
    if (!loaded.ok) {
      skipped.push({ agent, reason: loaded.error.message });
      continue;
    }
    inputs.push({ agent, events: loaded.data.events });
  }

  const built = buildMessages(inputs, {
    limit: options.limit,
    ...(options.before === undefined ? {} : { before: options.before }),
    ...(options.since === undefined ? {} : { since: options.since }),
  });
  const timeline = buildTimeline(inputs, { limit: 1, nowMs: Date.now() });

  return {
    workspace: rootPath,
    agent: options.agent,
    messages: built.messages,
    hasMore: built.hasMore,
    mode: options.since === undefined ? 'full' : 'incremental',
    cursor: built.cursor,
    activity: timeline.activity,
    conflicts: timeline.conflicts,
    skipped,
  };
}
