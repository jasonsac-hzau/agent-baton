import { ADAPTER_PROTOCOL_VERSION, type Adapter, type DetectResult, type ProjectContext, type StreamPage } from '../../ports/adapter.js';
import { encodeProjectPath, findLatestSession, listSessions } from './locator.js';
import { parseSessionFile, type ParseStats } from './parser.js';

export interface WorkBuddyWatchResult extends StreamPage {
  readonly stats: ParseStats;
  readonly sessionPath: string;
}

/**
 * 批 B 只实现 watch。inject 与 capture 未实现，
 * detect 会在 capabilities 中如实声明，调用方据此跳过。
 */
export function createWorkBuddyAdapter(): Adapter {
  return {
    name: 'workbuddy',
    version: '0.1.0',
    protocol: ADAPTER_PROTOCOL_VERSION,

    async detect(ctx: ProjectContext): Promise<DetectResult> {
      const sessions = listSessions(ctx.rootPath);
      if (sessions.length === 0) {
        return {
          available: false,
          capabilities: { inject: false, capture: false, watch: false },
          reason: `未找到项目会话目录：projects/${encodeProjectPath(ctx.rootPath)}`,
        };
      }
      return {
        available: true,
        capabilities: { inject: false, capture: false, watch: true },
      };
    },

    async pull() {
      return null;
    },

    async inject() {
      throw new Error('workbuddy adapter 尚未实现 inject（M0 批 C）');
    },

    async capture() {
      throw new Error('workbuddy adapter 尚未实现 capture（M0 批 C）');
    },
  };
}

/** watch 的独立实现，便于 CLI 直接调用并拿到解析统计 */
export async function watchWorkBuddy(
  rootPath: string,
  options: { limit?: number | undefined; sessionPath?: string | undefined; includeDecisions?: boolean | undefined } = {},
): Promise<WorkBuddyWatchResult | null> {
  const latest = findLatestSession(rootPath);
  const target = options.sessionPath ?? latest?.path;
  if (target === undefined) return null;

  const sessionId = latest?.sessionId ?? extractSessionId(target);
  const parsed = await parseSessionFile(target, {
    rootPath,
    agent: 'workbuddy',
    session: sessionId,
    ...(options.limit !== undefined ? { limit: options.limit } : {}),
    includeDecisions: options.includeDecisions === true,
  });

  return {
    events: parsed.events,
    nextCursor: '',
    hasMore: false,
    degraded: null,
    stats: parsed.stats,
    sessionPath: target,
  };
}

function extractSessionId(filePath: string): string {
  const name = filePath.split(/[\\/]/u).pop() ?? filePath;
  return name.endsWith('.jsonl') ? name.slice(0, -'.jsonl'.length) : name;
}
