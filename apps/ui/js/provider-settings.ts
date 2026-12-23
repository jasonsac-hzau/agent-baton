/**
 * 设置页「模型与提供商」面板：
 * - 传输配置（providers.json v2）与 API Key（auth.json）分离；
 * - 输入 API Key 后自动检测模型目录并勾选启用；
 * - 当前模型 / 提供商 / 协议统一使用自定义下拉样式（enhanceSelects）。
 */

import { apiHarnessAccount, apiHarnessConfig, apiHarnessDiscover, apiHarnessSaveConfig } from './api.js';
import { closeDropdowns, enhanceSelects, refreshSelect, updateDropdownDirection } from './dropdown.js';
import { icon } from './icons.js';
import type {
  HarnessAccountInfo, HarnessCatalog, HarnessConfigUpdate, HarnessDiscoverRequest,
  HarnessModelInfo, HarnessModelMeta, HarnessProviderPatch, HarnessProviderState,
} from './types.js';
import { esc } from './util.js';

export interface ProviderSettingsOptions {
  toast: (message: string) => void;
  onChange?: (catalog: HarnessCatalog) => void;
  onAccount?: (providerId: string, account: HarnessAccountInfo | null) => void;
}

function fmtDateTime(iso?: string): string {
  if (!iso) return '';
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return `${date.getMonth() + 1}-${String(date.getDate()).padStart(2, '0')} ${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`;
}

function keySourceLabel(source: string): string {
  if (!source || source === 'none') return '未配置';
  if (source === 'settings') return '本地设置';
  if (source.startsWith('env:')) return `env ${source.slice(4)}`;
  if (source === 'codex-auth') return 'Codex';
  if (source === 'claude-settings') return 'Claude';
  return source;
}

function splitModels(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,，\n]/u)) {
    const item = part.trim();
    if (!item) continue;
    const key = item.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(item);
  }
  return out;
}

function formatHeaderLines(value?: Record<string, string>): string {
  return Object.entries(value ?? {}).map(([key, item]) => `${key}: ${item}`).join('\n');
}

function parseHeaderLines(raw: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of raw.split(/\r?\n/u)) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const index = trimmed.indexOf(':');
    if (index <= 0) continue;
    const key = trimmed.slice(0, index).trim();
    const value = trimmed.slice(index + 1).trim();
    if (key && value) out[key] = value;
  }
  return out;
}

function parseOptionalInt(raw: string): number | undefined | null {
  if (raw === '') return undefined;
  if (!/^\d+$/u.test(raw)) return null;
  const value = Number(raw);
  return Number.isSafeInteger(value) ? value : null;
}

function fmtCompactTokens(value?: number): string {
  if (!value || value <= 0) return '';
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/u, '')}m`;
  if (value >= 1000) return `${Math.round(value / 1000)}k`;
  return String(value);
}

function modelInfoFromState(provider: HarnessProviderState | null, creating: boolean): HarnessModelInfo[] {
  if (creating || provider === null) return [];
  if ((provider.modelCatalog ?? []).length > 0) return (provider.modelCatalog ?? []).map((item) => ({ ...item }));
  return (provider.models ?? []).map((slug) => ({ slug, source: 'config' }));
}

export class ProviderSettings {
  private container: HTMLElement;
  private opts: ProviderSettingsOptions;
  private catalog: HarnessCatalog | null = null;
  private selectedId = '';
  private account: HarnessAccountInfo | null = null;
  private accountLoading = false;
  private saving = false;

  private availableModels: HarnessModelInfo[] = [];
  private selectedModels = new Set<string>();
  private modelQuery = '';
  private discovering = false;
  private discoverPromise: Promise<void> | null = null;
  private discoverSeq = 0;
  private discoverMessage = '';
  private discoverTone: '' | 'ok' | 'error' | 'pending' = '';

  constructor(container: HTMLElement, opts: ProviderSettingsOptions) {
    this.container = container;
    this.opts = opts;
    this.container.addEventListener('click', (event) => {
      const target = event.target instanceof Element ? event.target : null;
      if (target === null) return;

      const trigger = target.closest<HTMLElement>('#psModelsTrigger');
      if (trigger !== null) {
        const dropdown = this.container.querySelector<HTMLElement>('#psModelsDropdown');
        if (dropdown === null) return;
        const wasOpen = dropdown.classList.contains('open');
        closeDropdowns();
        if (!wasOpen) {
          updateDropdownDirection(dropdown, 280);
          dropdown.classList.add('open');
          trigger.setAttribute('aria-expanded', 'true');
          const menu = this.container.querySelector<HTMLElement>('#psModelsMenu');
          if (menu !== null) menu.hidden = false;
          this.container.querySelector<HTMLInputElement>('#psModelSearch')?.focus({ preventScroll: true });
        }
        return;
      }

      const modelAction = target.closest<HTMLElement>('[data-ps-models-action]');
      if (modelAction !== null) {
        const action = modelAction.getAttribute('data-ps-models-action');
        if (action === 'all') {
          for (const item of this.availableModels) this.selectedModels.add(item.slug);
        } else if (action === 'clear') {
          this.selectedModels.clear();
        }
        this.renderModelOptions();
        this.updateModelWidgets();
        return;
      }

      const actionTarget = target.closest<HTMLElement>('[data-ps-action]');
      if (actionTarget === null) return;
      const action = actionTarget.getAttribute('data-ps-action') ?? '';
      if (action === 'refresh') void this.refresh();
      else if (action === 'save') void this.save(false);
      else if (action === 'save-active') void this.save(true);
      else if (action === 'clear-key') void this.clearKey();
      else if (action === 'refresh-account') void this.loadAccount();
      else if (action === 'discover') void this.discoverModels(false);
    });
    this.container.addEventListener('input', (event) => {
      const target = event.target;
      if (target instanceof HTMLInputElement && target.id === 'psModelSearch') {
        this.modelQuery = target.value;
        this.renderModelOptions();
      }
    });
    this.container.addEventListener('change', (event) => {
      const target = event.target;
      if (target instanceof HTMLSelectElement && target.id === 'psProviderSelect') {
        const next = target.value;
        if (!next) return;
        this.selectedId = next;
        this.account = null;
        this.modelQuery = '';
        this.discoverMessage = '';
        this.discoverTone = '';
        this.render();
        void this.loadAccount();
        if (this.selected()?.keyConfigured) void this.discoverModels(true);
        return;
      }
      if (target instanceof HTMLSelectElement && target.id === 'psModel') {
        this.syncModelMetaInputs(target.value);
        return;
      }
      if (target instanceof HTMLInputElement && target.id === 'psApiKey') {
        if (target.value.trim() !== '') void this.discoverModels(true);
        return;
      }
      if (target instanceof HTMLInputElement && target.matches('[data-ps-model-toggle]')) {
        const slug = target.getAttribute('data-ps-model-toggle') ?? '';
        if (slug === '') return;
        if (target.checked) this.selectedModels.add(slug);
        else this.selectedModels.delete(slug);
        this.updateModelWidgets();
      }
    });
    document.addEventListener('click', (event) => {
      const target = event.target instanceof Element ? event.target : null;
      if (target === null || target.closest('#psModelsDropdown') === null) this.closeModelMenu();
    });
    document.addEventListener('keydown', (event) => {
      if (event.key === 'Escape') this.closeModelMenu();
    });
  }

  /** 重新读取配置（自动检测环境变量与外部 CLI 配置），默认选 activeProvider。 */
  async refresh(selectId = ''): Promise<void> {
    const res = await apiHarnessConfig();
    if (!res.ok || res.data === undefined) {
      this.opts.toast(res.error ?? '读取模型配置失败');
      return;
    }
    this.catalog = res.data.config;
    const providers = this.catalog.providers;
    const wanted = selectId || this.selectedId || this.catalog.activeProvider || providers[0]?.id || '';
    this.selectedId = providers.some((item) => item.id === wanted) ? wanted : (providers[0]?.id ?? '');
    this.render();
    this.opts.onChange?.(this.catalog);
    await this.loadAccount();
  }

  /** 外部（如主界面模型选择器）修改配置后同步设置面板。 */
  applyCatalog(catalog: HarnessCatalog): void {
    this.catalog = catalog;
    if (!catalog.providers.some((item) => item.id === this.selectedId)) {
      this.selectedId = catalog.activeProvider || catalog.providers[0]?.id || '';
    }
    this.render();
    void this.loadAccount();
  }

  private selected(): HarnessProviderState | null {
    if (this.catalog === null || this.selectedId === '__new__') return null;
    return this.catalog.providers.find((item) => item.id === this.selectedId) ?? null;
  }

  private closeModelMenu(): void {
    const dropdown = this.container.querySelector<HTMLElement>('#psModelsDropdown');
    if (dropdown === null) return;
    dropdown.classList.remove('open');
    const menu = this.container.querySelector<HTMLElement>('#psModelsMenu');
    if (menu !== null) menu.hidden = true;
    dropdown.querySelector<HTMLElement>('#psModelsTrigger')?.setAttribute('aria-expanded', 'false');
  }

  private initModelsFromProvider(provider: HarnessProviderState | null, creating: boolean): void {
    this.availableModels = modelInfoFromState(provider, creating);
    this.selectedModels = new Set();
    if (creating || provider === null) return;
    const enabled = new Set((provider.models ?? []).map((item) => item.toLowerCase()));
    for (const item of this.availableModels) {
      if (enabled.has(item.slug.toLowerCase())) this.selectedModels.add(item.slug);
    }
  }

  private orderedSelectedModels(): HarnessModelInfo[] {
    return this.availableModels.filter((item) => this.selectedModels.has(item.slug));
  }

  private modelInfoFor(slug: string): HarnessModelInfo | undefined {
    const needle = slug.trim().toLowerCase();
    if (!needle) return undefined;
    return this.availableModels.find((item) => item.slug.toLowerCase() === needle)
      ?? (this.selected()?.modelCatalog ?? []).find((item) => item.slug.toLowerCase() === needle);
  }

  private syncModelMetaInputs(model: string): void {
    const info = this.modelInfoFor(model);
    const contextEl = this.container.querySelector<HTMLInputElement>('#psModelContextWindow');
    const outputEl = this.container.querySelector<HTMLInputElement>('#psModelMaxOutput');
    if (contextEl !== null) contextEl.value = info?.contextWindow ? String(info.contextWindow) : '';
    if (outputEl !== null) outputEl.value = info?.maxOutputTokens ? String(info.maxOutputTokens) : '';
  }

  private async loadAccount(): Promise<void> {
    const id = this.selectedId;
    if (!id || id === '__new__') {
      this.account = null;
      this.accountLoading = false;
      this.renderAccountOnly();
      return;
    }
    this.accountLoading = true;
    this.account = null;
    this.renderAccountOnly();
    const res = await apiHarnessAccount(id);
    if (this.selectedId !== id) return;
    this.accountLoading = false;
    this.account = res.ok && res.data !== undefined ? res.data.account : null;
    this.renderAccountOnly();
    this.opts.onAccount?.(id, this.account);
  }

  private renderAccountOnly(): void {
    const box = this.container.querySelector<HTMLElement>('[data-ps-account]');
    if (box !== null) box.innerHTML = this.accountHtml();
    this.updateDiscoverStatus();
  }

  private accountHtml(): string {
    if (!this.selectedId || this.selectedId === '__new__') return '';
    if (this.accountLoading) {
      return '<div class="ps-account-card"><div class="ps-account-row"><span>余额</span><span class="ctx-skeleton" aria-hidden="true"></span></div></div>';
    }
    const account = this.account;
    const rows: string[] = [];
    if (account === null) {
      rows.push('<div class="ps-account-row"><span>余额</span><b class="muted">—</b></div>');
    } else {
      const sub = account.subscription;
      if (account.balance?.display) {
        const title = account.note ? ` title="${esc(account.note)}"` : '';
        rows.push(`<div class="ps-account-row"${title}><span>余额</span><b class="ps-account-balance">${esc(account.balance.display)}</b></div>`);
      }
      if (sub?.planType) {
        rows.push(`<div class="ps-account-row"><span>订阅</span><b>${esc(sub.planType)}</b></div>`);
      }
      if (sub?.quotas && sub.quotas.length > 0) {
        for (const quota of sub.quotas) {
          const label = quota.label || ({ rolling: '5 小时', weekly: '每周', monthly: '每月' } as Record<string, string>)[quota.id] || quota.id;
          const used = Math.max(0, Math.min(100, quota.usedPercent));
          const remaining = Math.max(0, Math.min(100, quota.remainingPercent));
          const tone = remaining <= 10 ? ' danger' : remaining <= 30 ? ' warn' : '';
          const reset = quota.resetsAt ? `<span class="ps-quota-reset">${esc(fmtDateTime(quota.resetsAt))}</span>` : '';
          rows.push(`<div class="ps-quota" title="已用 ${used}% · 剩余 ${remaining}%">
            <div class="ps-quota-head"><span>${esc(label)}</span><b>${Math.round(used)}%</b></div>
            <div class="ps-quota-bar"><i class="${tone}" style="width:${used}%"></i></div>
            ${reset}
          </div>`);
        }
      } else if (sub?.nextResetAt) {
        rows.push(`<div class="ps-account-row"><span>下次刷新</span><b>${esc(fmtDateTime(sub.nextResetAt))}</b></div>`);
      }
      if (rows.length === 0) {
        const label = account.kind === 'subscription' ? '订阅' : '余额';
        const reason = account.error || account.note || '';
        const title = reason ? ` title="${esc(reason)}"` : '';
        rows.push(`<div class="ps-account-row"${title}><span>${label}</span><b class="muted">—</b></div>`);
      }
    }
    return `<div class="ps-account-card">${rows.join('')}</div>
      <button class="ps-link-btn" type="button" data-ps-action="refresh-account">刷新</button>`;
  }

  private render(): void {
    const catalog = this.catalog;
    if (catalog === null) {
      this.container.innerHTML = '<section class="ps-section"><div class="ps-head"><div><h2>模型与提供商</h2></div></div><div class="ps-desc">加载中…</div></section>';
      return;
    }
    const creating = this.selectedId === '__new__';
    const provider = this.selected();
    this.initModelsFromProvider(provider, creating);
    const isPreset = provider !== null && !provider.isCustom;
    const idValue = creating ? '' : (provider?.id ?? '');
    const labelValue = creating ? '' : (provider?.label ?? '');
    const kindValue = creating ? 'openai-compatible' : (provider?.kind ?? 'openai-compatible');
    const baseValue = creating ? '' : (provider?.baseUrl ?? '');
    const modelValue = creating ? '' : (provider?.selectedModel || '');
    const envKeyValue = creating ? '' : (provider?.envKey ?? '');
    const envKeyPlaceholder = provider?.defaultEnvKey ? `默认 ${provider.defaultEnvKey}` : '例如 MY_API_KEY';
    const envKeyInstructionsValue = creating ? '' : (provider?.envKeyInstructions ?? '');
    const headersValue = creating ? '' : formatHeaderLines(provider?.headers);
    const envHeadersValue = creating ? '' : formatHeaderLines(provider?.envHeaders);
    const timeoutValue = creating || !provider?.timeoutMs ? '' : String(provider.timeoutMs);
    const selectedInfos = this.orderedSelectedModels();
    const currentModel = selectedInfos.some((item) => item.slug === modelValue)
      ? modelValue
      : (selectedInfos[0]?.slug ?? '');
    const currentMeta = this.modelInfoFor(currentModel);
    const contextValue = currentMeta?.contextWindow ? String(currentMeta.contextWindow) : '';
    const outputValue = currentMeta?.maxOutputTokens ? String(currentMeta.maxOutputTokens) : '';
    const keyStatus = creating
      ? '尚未保存'
      : provider?.keyConfigured
        ? `已配置 ${provider.keyMasked ?? ''} · ${keySourceLabel(provider.keySource)}`
        : '未配置';
    const keyPlaceholder = !creating && provider?.credentialSaved ? '留空保持不变' : '输入 API Key';
    const canClear = !creating && provider !== null && provider.credentialSaved === true;

    const options = catalog.providers.map((item) => {
      const marker = item.keyConfigured ? '✓' : '·';
      const active = item.active ? ' · 当前' : '';
      const custom = item.isCustom ? ' · 自定义' : '';
      return `<option value="${esc(item.id)}"${!creating && item.id === this.selectedId ? ' selected' : ''}>${marker} ${esc(item.label)}${active}${custom}</option>`;
    }).join('');
    const modelOptions = selectedInfos.map((item) =>
      `<option value="${esc(item.slug)}"${item.slug === currentModel ? ' selected' : ''}>${esc(item.displayName || item.slug)}</option>`,
    ).join('') || '<option value="">未启用模型</option>';

    const warnings = (catalog.warnings ?? []).length > 0
      ? `<div class="ps-warnings">${(catalog.warnings ?? []).map((item) => `<div>${esc(item)}</div>`).join('')}</div>`
      : '';

    this.container.innerHTML = `
      <section class="ps-section">
        <div class="ps-head">
          <div>
            <h2>模型与提供商</h2>
            <p class="ps-desc">Provider 配置在 providers.json，API Key 在 auth.json</p>
          </div>
          <button class="btn-soft" type="button" data-ps-action="refresh">重新检测</button>
        </div>
        ${warnings}
        <div class="ps-grid">
          <div class="ps-side">
            <label class="ps-label" for="psProviderSelect">模型提供商</label>
            <select class="ps-select" id="psProviderSelect" aria-label="模型提供商">
              ${options}
              <option value="__new__"${creating ? ' selected' : ''}>＋ 新增自定义提供商</option>
            </select>
            <div class="ps-summary">
              <div><span>当前：</span><b>${esc(catalog.activeProvider || '未配置')}</b>${catalog.activeModel ? ` · ${esc(catalog.activeModel)}` : ''}</div>
              <div class="ps-key-status">${esc(keyStatus)}</div>
            </div>
            <div class="ps-account" data-ps-account>${this.accountHtml()}</div>
          </div>
          <div class="ps-editor">
            <div class="ps-group">
              <div class="ps-group-title">传输</div>
              <div class="ps-row2">
                <div>
                  <label class="ps-label" for="psId">提供商 ID</label>
                  <input class="ps-input" id="psId" value="${esc(idValue)}" ${creating ? 'placeholder="例如 my-relay"' : 'readonly'} autocomplete="off">
                </div>
                <div>
                  <label class="ps-label" for="psLabel">显示名称</label>
                  <input class="ps-input" id="psLabel" value="${esc(labelValue)}" placeholder="可选">
                </div>
              </div>
              <div class="ps-row2">
                <div>
                  <label class="ps-label" for="psKind">协议</label>
                  <select class="ps-input" id="psKind" ${isPreset ? 'disabled' : ''}>
                    <option value="openai-compatible"${kindValue !== 'anthropic' ? ' selected' : ''}>OpenAI 兼容</option>
                    <option value="anthropic"${kindValue === 'anthropic' ? ' selected' : ''}>Anthropic</option>
                  </select>
                </div>
                <div>
                  <label class="ps-label" for="psBaseUrl">Base URL</label>
                  <input class="ps-input" id="psBaseUrl" value="${esc(baseValue)}" placeholder="https://api.example.com/v1" autocomplete="off">
                </div>
              </div>
              <details class="ps-advanced">
                <summary>高级</summary>
                <div class="ps-group-body">
                  <div>
                    <label class="ps-label" for="psTimeoutMs">超时（ms）</label>
                    <input class="ps-input" id="psTimeoutMs" value="${esc(timeoutValue)}" placeholder="默认" inputmode="numeric" autocomplete="off">
                  </div>
                  <div>
                    <label class="ps-label" for="psHeaders">请求头（每行 Name: Value）</label>
                    <textarea class="ps-input ps-textarea" id="psHeaders" rows="2" placeholder="X-Team: core" spellcheck="false">${esc(headersValue)}</textarea>
                  </div>
                  <div>
                    <label class="ps-label" for="psEnvHeaders">环境请求头（每行 Header: ENV_NAME）</label>
                    <textarea class="ps-input ps-textarea" id="psEnvHeaders" rows="2" placeholder="X-Trace: TRACE_ENV" spellcheck="false">${esc(envHeadersValue)}</textarea>
                  </div>
                </div>
              </details>
            </div>
            <div class="ps-group">
              <div class="ps-group-title">认证</div>
              <div>
                <div class="ps-label-row">
                  <label class="ps-label" for="psApiKey">API Key（auth.json）</label>
                  <button class="ps-link-btn" type="button" data-ps-action="discover">${this.discovering ? '检测中…' : '检测模型与连通'}</button>
                </div>
                <input class="ps-input" id="psApiKey" type="password" autocomplete="off" placeholder="${esc(keyPlaceholder)}">
                <div class="ps-discover-status ${this.discoverTone}" id="psDiscoverStatus"></div>
              </div>
              <div class="ps-row2">
                <div>
                  <label class="ps-label" for="psEnvKey">环境变量</label>
                  <input class="ps-input" id="psEnvKey" value="${esc(envKeyValue)}" placeholder="${esc(envKeyPlaceholder)}" autocomplete="off">
                </div>
                <div>
                  <label class="ps-label" for="psEnvKeyInstructions">环境变量提示</label>
                  <input class="ps-input" id="psEnvKeyInstructions" value="${esc(envKeyInstructionsValue)}" placeholder="可选" autocomplete="off">
                </div>
              </div>
            </div>
            <div class="ps-group">
              <div class="ps-group-title">模型</div>
              <div class="ps-row2">
                <div>
                  <div class="ps-label-row">
                    <span class="ps-label">可用模型</span>
                    <span class="ps-model-count" id="psModelCount"></span>
                  </div>
                  <div class="ui-multiselect" id="psModelsDropdown">
                    <button class="ui-select-trigger" id="psModelsTrigger" type="button" aria-haspopup="listbox" aria-expanded="false">
                      <span class="ui-select-label" id="psModelsLabel">未启用模型</span>
                      <span class="ui-select-chev" aria-hidden="true">${icon('chevron-down', 14)}</span>
                    </button>
                    <div class="ui-select-menu ps-models-menu" id="psModelsMenu" role="listbox" hidden>
                      <div class="ps-models-toolbar">
                        <input class="ps-models-search" id="psModelSearch" type="text" placeholder="搜索模型" autocomplete="off" spellcheck="false">
                        <button class="ps-models-action" type="button" data-ps-models-action="all">全选</button>
                        <button class="ps-models-action" type="button" data-ps-models-action="clear">清空</button>
                      </div>
                      <div class="ps-models-options" id="psModelOptions"></div>
                    </div>
                  </div>
                </div>
                <div>
                  <label class="ps-label" for="psModel">当前模型</label>
                  <select class="ps-input" id="psModel" aria-label="当前模型">${modelOptions}</select>
                </div>
              </div>
              <div class="ps-row2">
                <div>
                  <label class="ps-label" for="psModelContextWindow">上下文窗口</label>
                  <input class="ps-input" id="psModelContextWindow" value="${esc(contextValue)}" placeholder="默认" inputmode="numeric" autocomplete="off">
                </div>
                <div>
                  <label class="ps-label" for="psModelMaxOutput">最大输出</label>
                  <input class="ps-input" id="psModelMaxOutput" value="${esc(outputValue)}" placeholder="默认" inputmode="numeric" autocomplete="off">
                </div>
              </div>
            </div>
            <div class="ps-actions">
              <button class="btn-primary" type="button" data-ps-action="save-active"${this.saving ? ' disabled' : ''}>保存并设为当前</button>
              <button class="btn-soft" type="button" data-ps-action="save"${this.saving ? ' disabled' : ''}>仅保存</button>
              ${canClear ? `<button class="btn-soft ps-danger" type="button" data-ps-action="clear-key"${this.saving ? ' disabled' : ''}>清除 Key</button>` : ''}
            </div>
          </div>
        </div>
      </section>`;

    enhanceSelects(this.container);
    this.renderModelOptions();
    this.updateModelWidgets();
    this.updateDiscoverStatus();
    if (provider?.keyConfigured && (provider.models?.length ?? 0) === 0 && !this.discovering) {
      void this.discoverModels(true);
    }
  }

  private renderModelOptions(): void {
    const box = this.container.querySelector<HTMLElement>('#psModelOptions');
    if (box === null) return;
    const query = this.modelQuery.trim().toLowerCase();
    const list = query === ''
      ? this.availableModels
      : this.availableModels.filter((item) =>
        item.slug.toLowerCase().includes(query) || (item.displayName ?? '').toLowerCase().includes(query));
    if (list.length === 0) {
      box.innerHTML = `<div class="ps-models-empty">${this.availableModels.length === 0 ? '输入 API Key 后自动检测模型' : '未找到模型'}</div>`;
      return;
    }
    box.innerHTML = list.map((item) => {
      const checked = this.selectedModels.has(item.slug);
      const title = item.contextWindow ? `${item.slug} · 上下文 ${fmtCompactTokens(item.contextWindow)}` : item.slug;
      const name = item.displayName || item.slug;
      const sub = item.displayName && item.displayName !== item.slug ? `<span class="ps-model-slug">${esc(item.slug)}</span>` : '';
      const meta = item.contextWindow ? `<span class="ps-model-ctx">${esc(fmtCompactTokens(item.contextWindow))}</span>` : '';
      return `<label class="ps-model-option" title="${esc(title)}">
        <input type="checkbox" data-ps-model-toggle="${esc(item.slug)}"${checked ? ' checked' : ''}>
        <span class="ps-model-option-main"><span class="ps-model-option-name">${esc(name)}</span>${sub}</span>
        ${meta}
      </label>`;
    }).join('');
  }

  private updateModelWidgets(): void {
    const total = this.availableModels.length;
    const selected = this.orderedSelectedModels();
    const countEl = this.container.querySelector<HTMLElement>('#psModelCount');
    if (countEl !== null) countEl.textContent = total > 0 ? `${selected.length}/${total}` : '';
    const labelEl = this.container.querySelector<HTMLElement>('#psModelsLabel');
    if (labelEl !== null) labelEl.textContent = selected.length > 0 ? `已启用 ${selected.length} 个模型` : '未启用模型';
    this.rebuildCurrentModelSelect();
  }

  private rebuildCurrentModelSelect(preferred?: string): void {
    const select = this.container.querySelector<HTMLSelectElement>('#psModel');
    if (select === null) return;
    const previous = preferred ?? select.value ?? '';
    const selected = this.orderedSelectedModels();
    if (selected.length === 0) {
      select.innerHTML = '<option value="">未启用模型</option>';
      select.value = '';
      refreshSelect(select);
      this.syncModelMetaInputs('');
      return;
    }
    select.innerHTML = selected.map((item) =>
      `<option value="${esc(item.slug)}">${esc(item.displayName || item.slug)}</option>`,
    ).join('');
    if (selected.some((item) => item.slug === previous)) select.value = previous;
    else select.value = selected[0]?.slug ?? '';
    refreshSelect(select);
    this.syncModelMetaInputs(select.value);
  }

  private updateDiscoverStatus(): void {
    const el = this.container.querySelector<HTMLElement>('#psDiscoverStatus');
    if (el === null) return;
    el.textContent = this.discoverMessage;
    el.className = `ps-discover-status${this.discoverTone ? ` ${this.discoverTone}` : ''}`;
    const button = this.container.querySelector<HTMLButtonElement>('[data-ps-action="discover"]');
    if (button !== null) {
      button.disabled = this.discovering;
      button.textContent = this.discovering ? '检测中…' : '检测模型与连通';
    }
  }

  private readRaw(id: string): string {
    const el = this.container.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(`#${id}`);
    return el === null ? '' : el.value.trim();
  }

  private discoverModels(auto: boolean): Promise<void> {
    if (this.discovering) return this.discoverPromise ?? Promise.resolve();
    const providerId = (this.readRaw('psId') || (this.selectedId !== '__new__' ? this.selectedId : '')).toLowerCase();
    if (!providerId) {
      if (!auto) this.opts.toast('请填写提供商 ID');
      return Promise.resolve();
    }
    const baseUrl = this.readRaw('psBaseUrl');
    const kind = this.readRaw('psKind');
    const envKey = this.readRaw('psEnvKey');
    const timeoutMs = parseOptionalInt(this.readRaw('psTimeoutMs'));
    if (timeoutMs === null) {
      this.discoverMessage = '超时需为非负整数（毫秒）';
      this.discoverTone = 'error';
      this.updateDiscoverStatus();
      return Promise.resolve();
    }
    const apiKey = (this.container.querySelector<HTMLInputElement>('#psApiKey')?.value ?? '').trim();
    const request: HarnessDiscoverRequest = {
      providerId,
      baseUrl,
      kind: kind || undefined,
      envKey,
      apiKey: apiKey || undefined,
      headers: parseHeaderLines(this.rawTextarea('psHeaders')),
      envHeaders: parseHeaderLines(this.rawTextarea('psEnvHeaders')),
      timeoutMs,
    };
    const seq = ++this.discoverSeq;
    this.discovering = true;
    this.discoverMessage = '检测中…';
    this.discoverTone = 'pending';
    this.updateDiscoverStatus();
    const run = (async () => {
      const res = await apiHarnessDiscover(request);
      if (seq !== this.discoverSeq) return;
      this.discovering = false;
      if (!res.ok || res.data === undefined) {
        this.discoverMessage = res.error ?? '检测失败';
        this.discoverTone = 'error';
        if (!auto) this.opts.toast(this.discoverMessage);
        this.updateDiscoverStatus();
        return;
      }
      const result = res.data.result;
      if (!result.connected) {
        this.discoverMessage = `连接失败：${result.error || '未知错误'}`;
        this.discoverTone = 'error';
        if (!auto) this.opts.toast(this.discoverMessage);
        this.updateDiscoverStatus();
        return;
      }
      const discovered = result.models ?? [];
      if (discovered.length > 0) {
        const previous = [...this.selectedModels];
        const discoveredKeys = new Set(discovered.map((item) => item.slug));
        this.availableModels = discovered;
        const kept = previous.filter((slug) => discoveredKeys.has(slug));
        this.selectedModels = new Set(kept.length > 0 ? kept : discovered.map((item) => item.slug));
        this.modelQuery = '';
        const searchEl = this.container.querySelector<HTMLInputElement>('#psModelSearch');
        if (searchEl !== null) searchEl.value = '';
        this.renderModelOptions();
        this.updateModelWidgets();
      }
      this.discoverMessage = `已连通 · ${discovered.length} 个模型 · ${result.latencyMs}ms`;
      this.discoverTone = 'ok';
      this.updateDiscoverStatus();
    })();
    this.discoverPromise = run;
    void run.finally(() => {
      if (this.discoverPromise === run) this.discoverPromise = null;
    });
    return run;
  }

  private rawTextarea(id: string): string {
    const el = this.container.querySelector<HTMLTextAreaElement>(`#${id}`);
    return el === null ? '' : el.value;
  }

  private readForm(): { providerId: string; update: HarnessConfigUpdate } | null {
    const get = (id: string): string => this.readRaw(id);
    const providerId = get('psId').toLowerCase();
    const creating = this.selectedId === '__new__';
    if (!providerId) {
      this.opts.toast('请填写提供商 ID');
      return null;
    }
    if (creating && !/^[a-z0-9][a-z0-9._-]{0,47}$/u.test(providerId)) {
      this.opts.toast('提供商 ID 只能包含小写字母、数字、点、下划线和连字符');
      return null;
    }
    const label = get('psLabel');
    const kindEl = this.container.querySelector<HTMLSelectElement>('#psKind');
    const kind = kindEl === null || kindEl.disabled ? undefined : get('psKind');
    const baseUrl = get('psBaseUrl');
    if (creating && !baseUrl) {
      this.opts.toast('新增自定义提供商需要填写 Base URL');
      return null;
    }
    const timeoutRaw = get('psTimeoutMs');
    const timeoutMs = parseOptionalInt(timeoutRaw);
    if (timeoutMs === null) {
      this.opts.toast('超时需为非负整数（毫秒）');
      return null;
    }
    const contextWindow = parseOptionalInt(get('psModelContextWindow'));
    const maxOutputTokens = parseOptionalInt(get('psModelMaxOutput'));
    if (contextWindow === null || maxOutputTokens === null) {
      this.opts.toast('上下文窗口/最大输出需为非负整数');
      return null;
    }
    if (this.availableModels.length > 0 && this.selectedModels.size === 0) {
      this.opts.toast('请至少启用一个模型');
      return null;
    }

    const enabled = this.orderedSelectedModels().map((item) => item.slug);
    const model = get('psModel');
    const provider: HarnessProviderPatch = { id: providerId };
    if (label) provider.label = label;
    if (kind) provider.kind = kind;
    if (baseUrl || creating) provider.baseUrl = baseUrl;
    provider.envKey = get('psEnvKey');
    provider.envKeyInstructions = get('psEnvKeyInstructions');
    provider.headers = parseHeaderLines(this.rawTextarea('psHeaders'));
    provider.envHeaders = parseHeaderLines(this.rawTextarea('psEnvHeaders'));
    provider.timeoutMs = timeoutMs ?? 0;
    if (enabled.length > 0 || creating) provider.models = enabled.length > 0 ? enabled : splitModels(get('psModels'));
    if (model) provider.model = model;

    // 把检测到的模型元数据随启用模型一起持久化；当前模型的上下文/输出以表单覆盖。
    const metaMap: Record<string, HarnessModelMeta> = {};
    for (const item of this.orderedSelectedModels()) {
      const meta: HarnessModelMeta = {};
      if (item.displayName) meta.displayName = item.displayName;
      if (item.contextWindow) meta.contextWindow = item.contextWindow;
      if (item.maxOutputTokens) meta.maxOutputTokens = item.maxOutputTokens;
      if (meta.displayName || meta.contextWindow || meta.maxOutputTokens) metaMap[item.slug] = meta;
    }
    if (model) {
      const existing = metaMap[model] ?? {};
      const meta: HarnessModelMeta = { ...existing };
      if (contextWindow !== undefined) meta.contextWindow = contextWindow;
      if (maxOutputTokens !== undefined) meta.maxOutputTokens = maxOutputTokens;
      metaMap[model] = meta;
    }
    if (Object.keys(metaMap).length > 0) provider.modelMeta = metaMap;

    const update: HarnessConfigUpdate = { provider };
    const apiKey = (this.container.querySelector<HTMLInputElement>('#psApiKey')?.value ?? '').trim();
    if (apiKey) update.credential = { providerId, apiKey };
    return { providerId, update };
  }

  private async save(setActive: boolean): Promise<void> {
    if (this.saving) return;
    // 输入了 Key 但尚未检测/启用模型时，点击保存先自动拉取一次模型目录。
    const typedKey = (this.container.querySelector<HTMLInputElement>('#psApiKey')?.value ?? '').trim();
    if (typedKey !== '' && this.availableModels.length === 0) {
      await this.discoverModels(true);
    } else if (this.discoverPromise !== null) {
      await this.discoverPromise;
    }
    const form = this.readForm();
    if (form === null) return;
    if (setActive) {
      form.update.activeProvider = form.providerId;
      const model = this.container.querySelector<HTMLSelectElement>('#psModel')?.value.trim() ?? '';
      if (model) form.update.activeModel = model;
    }
    this.saving = true;
    this.render();
    const res = await apiHarnessSaveConfig(form.update);
    this.saving = false;
    if (!res.ok || res.data === undefined) {
      this.render();
      this.opts.toast(res.error ?? '保存模型配置失败');
      return;
    }
    this.catalog = res.data.config;
    this.selectedId = form.providerId;
    this.account = null;
    this.discoverMessage = '';
    this.discoverTone = '';
    this.render();
    this.opts.onChange?.(this.catalog);
    this.opts.toast(setActive ? '已保存并设为当前' : '已保存');
    await this.loadAccount();
  }

  private async clearKey(): Promise<void> {
    if (this.saving || !this.selectedId || this.selectedId === '__new__') return;
    this.saving = true;
    this.render();
    const res = await apiHarnessSaveConfig({ credential: { providerId: this.selectedId, clear: true } });
    this.saving = false;
    if (!res.ok || res.data === undefined) {
      this.render();
      this.opts.toast(res.error ?? '清除 Key 失败');
      return;
    }
    this.catalog = res.data.config;
    this.render();
    this.opts.onChange?.(this.catalog);
    this.opts.toast('已清除本地保存的 Key');
    await this.loadAccount();
  }
}
