import type { Fact, FactKind, FactScope } from '../shared/fact.js';
import type { DegradedReason, StreamEvent } from '../shared/event.js';

export const ADAPTER_PROTOCOL_VERSION = 1;

export interface ProjectContext {
  /** 规范化后的绝对路径，POSIX 分隔 */
  readonly rootPath: string;
  /** 按路径编码规则得到的项目目录名 */
  readonly encodedName: string;
  readonly batonDir: string;
}

export interface DetectResult {
  readonly available: boolean;
  readonly capabilities: {
    readonly inject: boolean;
    readonly capture: boolean;
    readonly watch: boolean;
  };
  readonly reason?: string;
}

export interface PulledBlock {
  readonly path: string;
  readonly content: string;
  readonly hash: string;
}

export interface InjectInput {
  readonly facts: readonly Fact[];
  readonly budget: { readonly maxTokens: number };
  readonly blockStart: string;
  readonly blockEnd: string;
}

export interface InjectResult {
  readonly path: string;
  readonly written: number;
  readonly truncated: readonly string[];
  readonly bytes: number;
}

export interface CaptureOptions {
  readonly since?: string | undefined;
  readonly sessionId?: string | undefined;
  readonly maxItems: number;
}

export interface CandidateFact {
  readonly scope: FactScope;
  readonly scopeRef: string;
  readonly kind: FactKind;
  readonly key: string;
  readonly value: string;
  readonly confidence: number;
  readonly sourceSession: string;
  readonly evidence: { readonly ref: string; readonly excerptLength: number };
}

export interface StreamPage {
  readonly events: readonly StreamEvent[];
  readonly nextCursor: string;
  readonly hasMore: boolean;
  readonly degraded: DegradedReason | null;
}

export interface Adapter {
  readonly name: string;
  readonly version: string;
  /** 必须等于 ADAPTER_PROTOCOL_VERSION，否则核心拒绝加载 */
  readonly protocol: number;

  detect(ctx: ProjectContext): Promise<DetectResult>;
  pull(ctx: ProjectContext): Promise<PulledBlock | null>;
  inject(ctx: ProjectContext, input: InjectInput): Promise<InjectResult>;
  capture(ctx: ProjectContext, opts: CaptureOptions): Promise<CandidateFact[]>;

  /** 可选。不实现则信息流面板显示「该工具未接入」 */
  watch?(ctx: ProjectContext, cursor?: string): Promise<StreamPage>;
}

export function supportsWatch(adapter: Adapter): boolean {
  return typeof adapter.watch === 'function';
}
