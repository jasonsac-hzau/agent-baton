import type { StreamEvent } from '../shared/event.js';

export interface Turn {
  readonly id: string;
  readonly sessionId: string;
  readonly agent: string;
  readonly startedAt: string;
  readonly endedAt: string | null;
  readonly userInput: StreamEvent;
  readonly steps: readonly StreamEvent[];
  readonly toolCalls: number;
  readonly fileCount: number;
  readonly failures: number;
}

interface MutableTurn {
  userInput: StreamEvent;
  steps: StreamEvent[];
}

const TOOL_KINDS = new Set(['mod', 'cmd', 'read']);
const FAILURE_HINTS = /失败|错误|error|failed|✗|exit code [1-9]/iu;

function countToolCalls(steps: readonly StreamEvent[]): number {
  return steps.filter((s) => TOOL_KINDS.has(s.kind)).length;
}

function countFiles(steps: readonly StreamEvent[]): number {
  const files = new Set<string>();
  for (const s of steps) {
    if (s.kind === 'mod' && s.target.length > 0) files.add(s.target);
  }
  return files.size;
}

/**
 * 失败计数用弱信号：命令或回复摘要里出现失败字样。
 * 精确计数需要回读 function_call_result，但那会破坏「不持久化内容」的约定，留给 P2 按需补。
 */
function countFailures(steps: readonly StreamEvent[]): number {
  return steps.filter((s) => (s.kind === 'cmd' || s.kind === 'reply') && FAILURE_HINTS.test(s.summary))
    .length;
}

function finalize(turn: MutableTurn, index: number): Turn {
  const last = turn.steps[turn.steps.length - 1];
  return {
    id: `${turn.userInput.session}-${index}`,
    sessionId: turn.userInput.session,
    agent: turn.userInput.agent,
    startedAt: turn.userInput.ts,
    endedAt: last === undefined ? null : last.ts,
    userInput: turn.userInput,
    steps: turn.steps,
    toolCalls: countToolCalls(turn.steps),
    fileCount: countFiles(turn.steps),
    failures: countFailures(turn.steps),
  };
}

/**
 * 按 ask 事件切分轮次。
 * 规则见 ARCHITECTURE.md §4.3：一轮 = 一个 ask 起，到下一个 ask 前止。
 * ask 之前的事件不属于任何轮，丢弃。
 */
export function aggregateTurns(events: readonly StreamEvent[]): Turn[] {
  const turns: Turn[] = [];
  let current: MutableTurn | null = null;

  for (const event of events) {
    if (event.kind === 'ask') {
      if (current !== null) turns.push(finalize(current, turns.length));
      current = { userInput: event, steps: [] };
      continue;
    }
    if (current === null) continue;
    current.steps.push(event);
  }

  if (current !== null) turns.push(finalize(current, turns.length));
  return turns;
}

/** 最近 N 轮，用于面板首屏 */
export function recentTurns(turns: readonly Turn[], limit: number): Turn[] {
  return turns.length <= limit ? [...turns] : turns.slice(turns.length - limit);
}

/** 面板摘要：一轮单行描述，供折叠态展示 */
export function summarizeTurn(turn: Turn): string {
  const parts: string[] = [];
  if (turn.fileCount > 0) parts.push(`${turn.fileCount} 文件`);
  if (turn.toolCalls > turn.fileCount) parts.push(`${turn.toolCalls} 操作`);
  if (turn.failures > 0) parts.push(`${turn.failures} 失败`);
  return parts.length === 0 ? '仅对话' : parts.join(' · ');
}
