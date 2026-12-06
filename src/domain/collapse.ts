import type { StreamEvent } from '../shared/event.js';

export interface CollapsedEvent {
  readonly event: StreamEvent;
  /** 1 表示未合并；>1 表示 window 内同一目标的重复次数 */
  readonly repeat: number;
}

export interface CollapseOptions {
  /** 合并窗口，默认 5 分钟 */
  readonly windowMs?: number;
  /** 允许合并的事件类型，默认只合并 mod */
  readonly kinds?: readonly StreamEvent['kind'][];
}

const DEFAULT_WINDOW_MS = 5 * 60 * 1000;
const DEFAULT_KINDS: readonly StreamEvent['kind'][] = ['mod'];

/**
 * 把同一目标在窗口内连续发生的同类事件合并为一条。
 * 一个两小时的会话能产生 170+ 条「修改 x.ts」，不合并无法阅读；
 * 合并只影响展示，不改变底层事件，统计口径仍用原始集合。
 */
export function collapseEvents(
  events: readonly StreamEvent[],
  options: CollapseOptions = {},
): CollapsedEvent[] {
  const windowMs = options.windowMs ?? DEFAULT_WINDOW_MS;
  const kinds = options.kinds ?? DEFAULT_KINDS;
  const result: CollapsedEvent[] = [];

  for (const event of events) {
    const last = result[result.length - 1];
    const mergeable =
      last !== undefined &&
      kinds.includes(event.kind) &&
      last.event.kind === event.kind &&
      last.event.target === event.target &&
      last.event.target.length > 0 &&
      Date.parse(event.ts) - Date.parse(last.event.ts) <= windowMs;

    if (mergeable && last !== undefined) {
      result[result.length - 1] = { event, repeat: last.repeat + 1 };
      continue;
    }

    result.push({ event, repeat: 1 });
  }

  return result;
}

export function totalRepeats(collapsed: readonly CollapsedEvent[]): number {
  return collapsed.reduce((sum, c) => sum + c.repeat, 0);
}
