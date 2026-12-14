import type { StreamEvent } from '../shared/event.js';

/**
 * 跨工具时间线：把三个 agent 的事件按时间合并，并顺带做两件并行才成立的事。
 *
 * 1. 活跃度：哪个 agent 最近还在动（并行时这是唯一有用的「谁在跑」信号）。
 * 2. 冲突：同一文件在同一时间窗内被两个 agent 修改——串行使用不会出现，
 *    并行才需要，也正是「多 agent 一致性」里最实在的一条。
 */

const RUNNING_WINDOW_MS = 90_000;
const CONFLICT_WINDOW_MS = 10 * 60_000;

export interface TimelineEvent extends StreamEvent {
  readonly agent: string;
}

export interface AgentActivity {
  readonly agent: string;
  readonly events: number;
  readonly lastEventAt: string | null;
  readonly running: boolean;
}

export interface TimelineConflict {
  readonly target: string;
  readonly agents: readonly string[];
  readonly firstAt: string;
  readonly lastAt: string;
}

export interface TimelineResult {
  readonly events: readonly TimelineEvent[];
  readonly activity: readonly AgentActivity[];
  readonly conflicts: readonly TimelineConflict[];
}

export interface TimelineInput {
  readonly agent: string;
  readonly events: readonly StreamEvent[];
}

export interface TimelineOptions {
  /** 只保留最后 N 条，避免一次传输上万条 */
  readonly limit?: number;
  /** 用于判断 running 的「现在」，便于测试注入 */
  readonly nowMs?: number;
}

function merge(inputs: readonly TimelineInput[]): TimelineEvent[] {
  const merged: TimelineEvent[] = [];
  for (const input of inputs) {
    for (const event of input.events) merged.push({ ...event, agent: input.agent });
  }
  merged.sort((a, b) => (a.ts === b.ts ? a.seq - b.seq : a.ts.localeCompare(b.ts)));
  return merged;
}

function computeActivity(inputs: readonly TimelineInput[], nowMs: number): AgentActivity[] {
  return inputs.map((input) => {
    const last = input.events[input.events.length - 1];
    const lastMs = last === undefined ? 0 : Date.parse(last.ts);
    return {
      agent: input.agent,
      events: input.events.length,
      lastEventAt: last?.ts ?? null,
      running: lastMs > 0 && nowMs - lastMs < RUNNING_WINDOW_MS,
    };
  });
}

/**
 * 只统计 mod 事件：改同一文件才是真冲突。
 * `cmd` / `read` 撞同一目标很常见，报警只会变成噪音。
 */
function computeConflicts(events: readonly TimelineEvent[]): TimelineConflict[] {
  const byTarget = new Map<string, TimelineEvent[]>();
  for (const event of events) {
    if (event.kind !== 'mod' || event.target.length === 0) continue;
    const list = byTarget.get(event.target);
    if (list === undefined) byTarget.set(event.target, [event]);
    else list.push(event);
  }

  const conflicts: TimelineConflict[] = [];
  for (const [target, list] of byTarget) {
    const agents = new Set(list.map((item) => item.agent));
    if (agents.size < 2) continue;

    // 按时间窗滑动：只有两次修改彼此接近才算撞车
    const times = list.map((item) => Date.parse(item.ts)).sort((a, b) => a - b);
    const first = times[0] ?? 0;
    const last = times[times.length - 1] ?? 0;
    if (last - first > CONFLICT_WINDOW_MS) continue;

    conflicts.push({
      target,
      agents: [...agents],
      firstAt: list[0]?.ts ?? '',
      lastAt: list[list.length - 1]?.ts ?? '',
    });
  }

  return conflicts.sort((a, b) => b.lastAt.localeCompare(a.lastAt));
}

export function buildTimeline(
  inputs: readonly TimelineInput[],
  options: TimelineOptions = {},
): TimelineResult {
  const nowMs = options.nowMs ?? Date.now();
  const merged = merge(inputs);
  const limit = options.limit ?? 200;
  const events = merged.length > limit ? merged.slice(merged.length - limit) : merged;

  return {
    events,
    activity: computeActivity(inputs, nowMs),
    conflicts: computeConflicts(events),
  };
}
