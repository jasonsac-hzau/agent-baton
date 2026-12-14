import type { Fact, FactKind } from '../shared/fact.js';

/** 注入排序权重：约束最重要，陷阱最次要（陷阱是提醒，不影响正确性） */
const KIND_WEIGHT: Readonly<Record<FactKind, number>> = {
  约束: 5,
  决策: 4,
  接口: 3,
  结构: 2,
  陷阱: 1,
};

/** 每条事实除正文外的格式开销（标记、缩进、换行） */
const PER_FACT_OVERHEAD = 8;

const HAN = /[\u4e00-\u9fff]/u;

/**
 * 粗略 token 估算：中文按 1 字 1 token，其余按 4 字符 1 token。
 * 目的是排序与截断，不追求与具体模型分词器一致。
 */
export function estimateTokens(text: string): number {
  let han = 0;
  let other = 0;
  for (const ch of text) {
    if (HAN.test(ch)) han += 1;
    else other += 1;
  }
  return han + Math.ceil(other / 4);
}

export interface BudgetInput {
  readonly facts: readonly Fact[];
  readonly maxTokens: number;
}

export interface BudgetOutput {
  readonly selected: readonly Fact[];
  readonly truncated: readonly string[];
  readonly usedTokens: number;
}

/** 权重降序；同权重按更新时间降序（新事实优先） */
export function rankFacts(facts: readonly Fact[]): Fact[] {
  return [...facts].sort((a, b) => {
    const byKind = KIND_WEIGHT[b.kind] - KIND_WEIGHT[a.kind];
    if (byKind !== 0) return byKind;
    return b.updatedAt.localeCompare(a.updatedAt);
  });
}

/**
 * 按预算裁剪。超出时截断而非压缩，并记录被截断的 id，
 * 供上层写入日志与 UI 提示，不允许静默丢弃。
 */
export function selectForInjection(input: BudgetInput): BudgetOutput {
  const ranked = rankFacts(input.facts);
  const selected: Fact[] = [];
  const truncated: string[] = [];
  let used = 0;

  for (const fact of ranked) {
    const cost = estimateTokens(fact.value) + PER_FACT_OVERHEAD;
    if (used + cost > input.maxTokens) {
      truncated.push(fact.id);
      continue;
    }
    selected.push(fact);
    used += cost;
  }

  return { selected, truncated, usedTokens: used };
}
