/**
 * Harness 输入区控件的纯渲染逻辑：ZCode 风格的模型选择器、上下文用量圆环面板与账户信息。
 * 不依赖 DOM，便于在 scripts/check-harness-chrome.mjs 中直接测试生成的标记。
 */

import type { HarnessStatus } from './harness-agent.js';
import { icon } from './icons.js';
import type { HarnessAccountInfo, HarnessCatalog, HarnessProviderState } from './types.js';
import { esc } from './util.js';

export interface ContextUsageSnapshot {
  ratio: number;
  used: number;
  total: number;
  percent: string;
  level: 'ok' | 'warning' | 'critical' | 'emergency';
  hasUsage: boolean;
}

export interface ModelTriggerView {
  label: string;
  title: string;
  available: boolean;
}

export interface ModelSelection {
  provider: string;
  model: string;
}

export interface DraftWorkspaceOption {
  path: string;
  alias: string;
}

export const CONTEXT_RING_RADIUS = 10;
export const CONTEXT_RING_CIRCUMFERENCE = 2 * Math.PI * CONTEXT_RING_RADIUS;

export function formatTokenCount(value: number): string {
  const n = Number.isFinite(value) ? value : 0;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}m`;
  if (n >= 10_000) return `${Math.round(n / 1000)}k`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(Math.round(n));
}

export function formatContextPercent(ratio: number): string {
  const bounded = Math.max(0, Math.min(1, Number.isFinite(ratio) ? ratio : 0));
  const pct = bounded * 100;
  if (pct >= 10) return `${Math.round(pct)}%`;
  const text = pct.toFixed(1);
  return `${text.endsWith('.0') ? text.slice(0, -2) : text}%`;
}

export function contextUsage(status?: HarnessStatus): ContextUsageSnapshot {
  const estimated = Number(status?.estimatedInputTokens ?? 0);
  const contextWindow = Number(status?.contextWindow ?? 0);
  const usable = Number(status?.usableTokens ?? 0);
  const total = usable > 0 ? usable : contextWindow;
  let ratio = Number(status?.u ?? 0);
  if (!(ratio > 0) && total > 0 && estimated > 0) ratio = estimated / total;
  ratio = Math.max(0, Math.min(1, Number.isFinite(ratio) ? ratio : 0));
  const used = estimated > 0 ? estimated : Math.round(ratio * total);
  const level = ratio >= 0.9 ? 'emergency' : ratio >= 0.8 ? 'critical' : ratio >= 0.7 ? 'warning' : 'ok';
  const hasUsage = total > 0 || used > 0 || ratio > 0;
  return { ratio, used, total, percent: formatContextPercent(ratio), level, hasUsage };
}

export function contextRingDashOffset(ratio: number): number {
  const bounded = Math.max(0, Math.min(1, Number.isFinite(ratio) ? ratio : 0));
  return CONTEXT_RING_CIRCUMFERENCE * (1 - bounded);
}

function modelProviders(catalog: HarnessCatalog | null | undefined): HarnessProviderState[] {
  // 模型选择器只列已配置 key 且带模型列表的提供商，避免把预置但不可用的目录塞进菜单。
  return (catalog?.providers ?? []).filter((provider) => provider.keyConfigured && (provider.models?.length ?? 0) > 0);
}

export function harnessHasModels(catalog: HarnessCatalog | null | undefined): boolean {
  return modelProviders(catalog).length > 0;
}

export function modelTriggerView(
  catalog: HarnessCatalog | null | undefined,
  providerId: string,
  model: string,
): ModelTriggerView {
  const providers = modelProviders(catalog);
  const available = providers.length > 0;
  if (!available) {
    return { label: '选择模型', title: '选择模型', available: false };
  }
  const provider = providers.find((item) => item.id === providerId)
    ?? providers.find((item) => item.active)
    ?? providers.find((item) => item.keyConfigured)
    ?? providers[0];
  const resolvedModel = model || provider?.selectedModel || catalog?.activeModel || '';
  if (provider === undefined || resolvedModel === '') {
    return { label: '选择模型', title: '选择模型', available: true };
  }
  return {
    label: resolvedModel,
    title: `${provider.label} · ${resolvedModel}`,
    available: true,
  };
}

export function modelUsageKey(provider: string, model: string): string {
  return `${provider.trim().toLowerCase()}|${model.trim().toLowerCase()}`;
}

export function normalizeModelUsage(raw: unknown): Record<string, number> {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return {};
  const out: Record<string, number> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    const name = key.trim().toLowerCase();
    const count = Math.floor(Number(value));
    if (name !== '' && Number.isFinite(count) && count > 0) out[name] = count;
  }
  return out;
}

export function modelSelectionAvailable(
  catalog: HarnessCatalog | null | undefined,
  providerId: string,
  model: string,
): boolean {
  const provider = modelProviders(catalog).find((item) => item.id === providerId);
  if (provider === undefined || model.trim() === '') return false;
  const needle = model.trim().toLowerCase();
  return (provider.models ?? []).some((item) => item.toLowerCase() === needle);
}

/** 新会话默认模型：优先本地统计中使用次数最多的已启用模型，其次当前/默认模型，最后首个可用模型。 */
export function preferredModelSelection(
  catalog: HarnessCatalog | null | undefined,
  usage: Record<string, number> | null | undefined,
): ModelSelection | null {
  const entries: Array<{ provider: string; model: string; count: number; order: number; active: boolean; selected: boolean }> = [];
  for (const provider of modelProviders(catalog)) {
    const seen = new Set<string>();
    for (const raw of provider.models ?? []) {
      const model = String(raw ?? '').trim();
      if (model === '') continue;
      const lower = model.toLowerCase();
      if (seen.has(lower)) continue;
      seen.add(lower);
      const count = Math.max(0, Math.floor(Number(usage?.[modelUsageKey(provider.id, model)] ?? 0)) || 0);
      entries.push({
        provider: provider.id,
        model,
        count,
        order: entries.length,
        active: provider.id === catalog?.activeProvider && model.toLowerCase() === (catalog?.activeModel ?? '').toLowerCase(),
        selected: model.toLowerCase() === (provider.selectedModel ?? '').toLowerCase(),
      });
    }
  }
  if (entries.length === 0) return null;
  entries.sort((a, b) => (
    b.count - a.count
    || Number(b.active) - Number(a.active)
    || Number(b.selected) - Number(a.selected)
    || a.order - b.order
  ));
  const top = entries[0];
  return top === undefined ? null : { provider: top.provider, model: top.model };
}

export function draftGreeting(hour: number): string {
  const h = Number.isFinite(hour) ? ((Math.floor(hour) % 24) + 24) % 24 : 12;
  if (h >= 5 && h < 9) return '早上好，今天想做点什么？';
  if (h >= 9 && h < 12) return '上午好，今天想做点什么？';
  if (h >= 12 && h < 14) return '中午好，今天想做点什么？';
  if (h >= 14 && h < 18) return '下午好，今天想做点什么？';
  if (h >= 18 && h < 23) return '晚上好，今天想做点什么？';
  return '夜深了，想做点什么？';
}

function sameWorkspacePath(a: string, b: string): boolean {
  const normalize = (value: string) => value.replace(/\\/g, '/').replace(/\/+$/u, '').toLowerCase();
  return normalize(a) === normalize(b);
}

export function renderWorkspacePickerList(
  options: readonly DraftWorkspaceOption[],
  selectedPath: string,
  query: string,
): string {
  const needle = query.trim().toLowerCase();
  const filtered = needle === ''
    ? options
    : options.filter((item) => item.alias.toLowerCase().includes(needle) || item.path.toLowerCase().includes(needle));
  if (options.length === 0) return '<div class="ws-picker-empty">暂无工作区，先在「外部工作区」纳管目录</div>';
  if (filtered.length === 0) return '<div class="ws-picker-empty">没有匹配的工作区</div>';
  return filtered.map((item) => {
    const selected = sameWorkspacePath(item.path, selectedPath);
    return `<button class="ws-picker-item${selected ? ' active' : ''}" type="button" role="option" aria-selected="${selected}" data-draft-workspace="${esc(item.path)}" title="${esc(item.path)}">
      <span class="ws-picker-ico">${icon('folder', 15)}</span>
      <span class="ws-picker-main">
        <span class="ws-picker-name">${esc(item.alias)}</span>
        <span class="ws-picker-path">${esc(item.path)}</span>
      </span>
      ${selected ? `<span class="ws-picker-check">${icon('check', 14)}</span>` : ''}
    </button>`;
  }).join('');
}

export function resolveModelMenuProvider(
  catalog: HarnessCatalog | null | undefined,
  currentProviderId: string,
  focusId: string,
): string {
  const providers = modelProviders(catalog);
  if (providers.length === 0) return '';
  if (focusId && providers.some((item) => item.id === focusId)) return focusId;
  return (
    providers.find((item) => item.id === currentProviderId)?.id
    ?? providers.find((item) => item.active && item.keyConfigured)?.id
    ?? providers.find((item) => item.keyConfigured)?.id
    ?? providers[0]?.id
    ?? ''
  );
}

export function renderModelProviderList(
  catalog: HarnessCatalog | null | undefined,
  currentProviderId: string,
  focusId: string,
): string {
  const providers = modelProviders(catalog);
  if (providers.length === 0) return '';
  const resolvedFocus = resolveModelMenuProvider(catalog, currentProviderId, focusId);
  return providers.map((provider) => {
    const focused = provider.id === resolvedFocus;
    return `<button class="mp-provider${focused ? ' focused' : ''}" type="button" role="option" aria-selected="${focused}" data-mp-provider="${esc(provider.id)}" title="${esc(provider.label)}">
      <span class="mp-dot${provider.keyConfigured ? ' on' : ''}" aria-hidden="true"></span>
      <span class="mp-provider-name">${esc(provider.label)}</span>
    </button>`;
  }).join('');
}

export function renderModelList(
  catalog: HarnessCatalog | null | undefined,
  currentProviderId: string,
  focusId: string,
  query: string,
  currentModel: string,
  usage?: Record<string, number>,
): string {
  const resolvedFocus = resolveModelMenuProvider(catalog, currentProviderId, focusId);
  const provider = modelProviders(catalog).find((item) => item.id === resolvedFocus);
  if (provider === undefined) return '';
  const models = [...(provider.models ?? [])];
  if (provider.selectedModel && !models.some((item) => item.toLowerCase() === provider.selectedModel.toLowerCase())) {
    models.push(provider.selectedModel);
  }
  const needle = query.trim().toLowerCase();
  const filtered = needle === '' ? models : models.filter((item) => item.toLowerCase().includes(needle));
  if (filtered.length === 0) return '<div class="mp-empty">—</div>';
  const countOf = (model: string): number => Math.max(
    0,
    Math.floor(Number(usage?.[modelUsageKey(provider.id, model)] ?? 0)) || 0,
  );
  if (usage !== undefined && needle === '') {
    filtered.sort((a, b) => countOf(b) - countOf(a));
  }
  const favorite = countOf(filtered[0] ?? '') > 0 ? filtered[0] : '';
  const selectable = provider.keyConfigured;
  return filtered.map((model) => {
    const current = provider.id === currentProviderId && model === currentModel;
    return `<button class="mp-model${current ? ' active' : ''}" type="button" role="option" aria-selected="${current}" data-mp-provider="${esc(provider.id)}" data-mp-model="${esc(model)}"${selectable ? '' : ' disabled'} title="${esc(model)}">
      <span class="mp-model-name">${esc(model)}</span>${model === favorite ? '<span class="mp-model-tag">常用</span>' : ''}${current ? icon('check', 14, 'mp-check') : ''}
    </button>`;
  }).join('');
}

export interface ContextPanelInput {
  status?: HarnessStatus;
  account: HarnessAccountInfo | null;
  accountLoading: boolean;
  providerId: string;
  fmtTime: (iso?: string) => string;
}

function renderContextMetrics(status?: HarnessStatus): string {
  if (status === undefined) return '';
  const rows: string[] = [];
  if (status.inputTokens > 0 || status.outputTokens > 0) {
    rows.push(`<div class="ctx-kv"><span>输入</span><b>${formatTokenCount(status.inputTokens)}</b></div>`);
    rows.push(`<div class="ctx-kv"><span>输出</span><b>${formatTokenCount(status.outputTokens)}</b></div>`);
  }
  if (status.cachedInputTokens > 0) {
    rows.push(`<div class="ctx-kv"><span>缓存</span><b>${formatTokenCount(status.cachedInputTokens)}</b></div>`);
  }
  if (status.tokensPerSecond > 0) {
    rows.push(`<div class="ctx-kv"><span>速率</span><b>${status.tokensPerSecond.toFixed(1)} tok/s</b></div>`);
  }
  if (status.compactions > 0) {
    const saved = status.savedTokens > 0 ? ` · -${formatTokenCount(status.savedTokens)}` : '';
    rows.push(`<div class="ctx-kv"><span>压缩</span><b>${status.compactions}${saved}</b></div>`);
  }
  return rows.length === 0 ? '' : `<div class="ctx-metrics">${rows.join('')}</div>`;
}

function quotaRows(account: HarnessAccountInfo | null, fmtTime: (iso?: string) => string): string {
  const quotas = account?.subscription?.quotas ?? [];
  if (quotas.length === 0) return '';
  const items = quotas.map((quota) => {
    const label = quota.label || ({ rolling: '5 小时', weekly: '每周', monthly: '每月' } as Record<string, string>)[quota.id] || quota.id;
    const used = Math.max(0, Math.min(100, Number(quota.usedPercent ?? 0)));
    const remaining = Math.max(0, Math.min(100, Number(quota.remainingPercent ?? 100 - used)));
    const tone = remaining <= 10 ? 'danger' : remaining <= 30 ? 'warn' : '';
    const reset = quota.resetsAt ? `<span class="ctx-quota-reset">${esc(fmtTime(quota.resetsAt))}</span>` : '';
    return `<div class="ctx-quota" title="已用 ${Math.round(used)}% · 剩余 ${Math.round(remaining)}%">
      <div class="ctx-quota-head"><span>${esc(label)}</span><b>${Math.round(used)}%</b></div>
      <div class="ctx-quota-bar"><i class="${tone}" style="width:${used}%"></i></div>
      ${reset}
    </div>`;
  }).join('');
  return `<div class="ctx-quota-list">${items}</div>`;
}

export function accountSummaryView(
  account: HarnessAccountInfo | null,
  loading: boolean,
): { text: string; title: string; tone: 'ok' | 'warn' | 'danger' } | null {
  if (loading || account === null) return null;
  if (account.balance?.display) {
    return { text: account.balance.display, title: account.note || `余额 ${account.balance.display}`, tone: 'ok' };
  }
  const sub = account.subscription;
  if (sub?.quotas && sub.quotas.length > 0) {
    const pick = sub.quotas.find((item) => item.id === 'monthly') ?? sub.quotas[0];
    if (pick === undefined) return null;
    const labels: Record<string, string> = { rolling: '5 小时', weekly: '每周', monthly: '每月' };
    const label = pick.label || labels[pick.id] || pick.id;
    const used = Math.round(Math.max(0, Math.min(100, Number(pick.usedPercent ?? 0))));
    const remaining = Math.round(Math.max(0, Math.min(100, Number(pick.remainingPercent ?? 100 - used))));
    const title = sub.quotas.map((quota) => {
      const quotaLabel = quota.label || labels[quota.id] || quota.id;
      const quotaUsed = Math.round(Math.max(0, Math.min(100, Number(quota.usedPercent ?? 0))));
      return `${quotaLabel} 已用${quotaUsed}%`;
    }).join(' · ');
    const tone: 'ok' | 'warn' | 'danger' = remaining <= 10 ? 'danger' : remaining <= 30 ? 'warn' : 'ok';
    return { text: `${label} ${used}%`, title, tone };
  }
  if (sub?.planType) {
    return { text: sub.planType, title: sub.note || sub.planType, tone: 'ok' };
  }
  return null;
}

function renderAccountRows(input: ContextPanelInput): string {
  if (!input.providerId) return '';
  const rows: string[] = [];
  if (input.accountLoading) {
    rows.push('<div class="ctx-account-row"><span class="ctx-account-label">余额</span><span class="ctx-skeleton" aria-hidden="true"></span></div>');
    return `<div class="ctx-section ctx-account">${rows.join('')}</div>`;
  }
  const account = input.account;
  const plan = account?.subscription?.planType || input.status?.planType || '';
  const nextReset = account?.subscription?.nextResetAt || input.status?.nextResetAt || '';
  const balance = account?.balance?.display || '';
  const note = account?.subscription?.note || account?.note || '';
  if (plan) {
    rows.push(`<div class="ctx-account-row"><span class="ctx-account-label">订阅</span><span class="ctx-account-value">${esc(plan)}</span></div>`);
  }
  if (balance) {
    const title = account?.note ? ` title="${esc(account.note)}"` : '';
    rows.push(`<div class="ctx-account-row"><span class="ctx-account-label">余额</span><span class="ctx-account-value"${title}>${esc(balance)}</span></div>`);
  }
  const quotas = account?.subscription?.quotas ?? [];
  if (quotas.length > 0) {
    rows.push(quotaRows(account, input.fmtTime));
  } else if (nextReset) {
    const title = note ? ` title="${esc(note)}"` : '';
    rows.push(`<div class="ctx-account-row"><span class="ctx-account-label">下次刷新</span><span class="ctx-account-value"${title}>${esc(input.fmtTime(nextReset))}</span></div>`);
  }
  if (rows.length === 0) {
    const label = account?.kind === 'subscription' ? '订阅' : '余额';
    const reason = account?.error || note || '';
    const title = reason ? ` title="${esc(reason)}"` : '';
    rows.push(`<div class="ctx-account-row"><span class="ctx-account-label">${label}</span><span class="ctx-account-value muted"${title}>—</span></div>`);
  }
  return `<div class="ctx-section ctx-account">${rows.join('')}</div>`;
}

export function renderContextPanelHtml(input: ContextPanelInput): string {
  const usage = contextUsage(input.status);
  const summary = usage.hasUsage
    ? (usage.total > 0
      ? `${formatTokenCount(usage.used)}/${formatTokenCount(usage.total)} (${usage.percent})`
      : `${formatTokenCount(usage.used)} (${usage.percent})`)
    : '—';
  const width = Math.round(usage.ratio * 1000) / 10;
  const progress = usage.hasUsage && usage.total > 0
    ? `<div class="ctx-progress"><div class="ctx-progress-fill ${usage.level}" style="width:${width}%"></div></div>`
    : '';
  const contextSection = `<div class="ctx-section">
    <div class="ctx-head"><span class="ctx-title">上下文容量</span><span class="ctx-summary">${summary}</span></div>
    ${progress}${renderContextMetrics(input.status)}
  </div>`;
  return `${contextSection}${renderAccountRows(input)}`;
}
