import type { EventKind, StreamEvent } from '../shared/event.js';
import type { Fact, FactStatus } from '../shared/fact.js';

const KIND_LABEL: Record<EventKind, string> = {
  mod: '修改',
  read: '读取',
  dec: '决策',
  cmd: '命令',
  ask: '提问',
  reply: '回复',
  fact: '事实',
};

export function eventKindLabel(kind: EventKind): string {
  return KIND_LABEL[kind];
}

/** 事件行：本地时间 类型 目标 摘要（repeat>1 时追加 ×N） */
export function formatEventLine(event: StreamEvent, repeat = 1): string {
  const at = new Date(event.ts);
  const time = `${String(at.getHours()).padStart(2, '0')}:${String(at.getMinutes()).padStart(2, '0')}`;
  const head = `${time}  ${pad(KIND_LABEL[event.kind], 4)}`;
  const suffix = repeat > 1 ? `  ×${repeat}` : '';
  if (event.summary.length === 0) return `${head}  ${event.target}${suffix}`.trimEnd();
  return `${head}  ${pad(event.target, 32)}  ${event.summary}${suffix}`.trimEnd();
}


const STATUS_LABEL: Record<FactStatus, string> = {
  pending: '待确认',
  active: '有效',
  conflicted: '冲突',
  superseded: '已取代',
  retracted: '已撤销',
  stale: '过期',
};

export function statusLabel(status: FactStatus): string {
  return STATUS_LABEL[status];
}

export function printJson(data: unknown): void {
  process.stdout.write(`${JSON.stringify(data, null, 2)}\n`);
}

export function printLine(text: string): void {
  process.stdout.write(`${text}\n`);
}

/** 终端显示宽度：CJK 与全角符号占 2 列 */
function displayWidth(value: string): number {
  let width = 0;
  for (const ch of value) {
    width += /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe4f\uff00-\uff60]/.test(
      ch,
    )
      ? 2
      : 1;
  }
  return width;
}

export function pad(value: string, width: number): string {
  const current = displayWidth(value);
  return current >= width ? value : value + ' '.repeat(width - current);
}

/** 单行展示：ID 类型 状态 内容 作用域 */
export function formatFactLine(fact: Fact): string {
  const scope = fact.scopeRef.length > 0 ? `${fact.scope}:${fact.scopeRef}` : fact.scope;
  return [
    pad(fact.id, 26),
    pad(fact.kind, 4),
    pad(statusLabel(fact.status), 6),
    pad(fact.value, 40),
    scope,
  ].join(' ').trimEnd();
}

export interface ListSummary {
  readonly shown: number;
  readonly total: number;
}

export function formatListSummary(summary: ListSummary): string {
  if (summary.total === 0) return '共 0 条事实';
  return `显示 ${summary.shown} 条 / 共 ${summary.total} 条`;
}
