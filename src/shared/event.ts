export const EVENT_KINDS = ['mod', 'read', 'dec', 'cmd', 'ask', 'reply', 'fact'] as const;
export type EventKind = (typeof EVENT_KINDS)[number];

export const DEGRADED_REASONS = [
  'unreadable',
  'cursor_stale',
  'adapter_unavailable',
] as const;
export type DegradedReason = (typeof DEGRADED_REASONS)[number];

export interface StreamEvent {
  readonly seq: number;
  readonly ts: string;
  readonly kind: EventKind;
  readonly target: string;
  readonly summary: string;
  readonly ref: string;
  readonly agent: string;
  readonly session: string;
  /** 仅 ask / reply 携带：用户提问与助手回复的全文。其余类型为空，避免传输膨胀 */
  readonly content?: string | undefined;
}

export interface StreamPage {
  readonly events: StreamEvent[];
  readonly nextCursor: string;
  readonly hasMore: boolean;
  readonly degraded: DegradedReason | null;
}

export const MAX_SUMMARY_LENGTH = 60;

export const SECRET_PATTERNS: readonly RegExp[] = [
  /sk-[A-Za-z0-9]{12,}/,
  /gh[pousr]_[A-Za-z0-9]{16,}/,
  /AKIA[0-9A-Z]{16}/,
  /xox[baprs]-[A-Za-z0-9-]{10,}/,
  /-----BEGIN [A-Z ]*PRIVATE KEY-----/,
  /:\/\/[^\s/@]+:[^\s/@]+@/,
  /(?:password|passwd|token)\s*=\s*\S+/i,
];
