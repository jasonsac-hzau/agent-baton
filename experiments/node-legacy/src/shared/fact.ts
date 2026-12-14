export const FACT_KINDS = ['约束', '决策', '接口', '结构', '陷阱'] as const;
export type FactKind = (typeof FACT_KINDS)[number];

export const FACT_STATUSES = [
  'pending',
  'active',
  'conflicted',
  'superseded',
  'retracted',
  'stale',
] as const;
export type FactStatus = (typeof FACT_STATUSES)[number];

export const FACT_SCOPES = ['project', 'module', 'file'] as const;
export type FactScope = (typeof FACT_SCOPES)[number];

export interface Fact {
  readonly id: string;
  readonly projectId: string;
  readonly scope: FactScope;
  readonly scopeRef: string;
  readonly kind: FactKind;
  readonly key: string;
  readonly value: string;
  readonly confidence: number;
  readonly status: FactStatus;
  readonly sourceTool: string;
  readonly sourceSession: string;
  readonly createdAt: string;
  readonly updatedAt: string;
  readonly supersededBy: string | null;
}

export const MAX_VALUE_LENGTH = 500;
export const MAX_KEY_LENGTH = 120;
