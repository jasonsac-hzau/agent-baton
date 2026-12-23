#!/usr/bin/env node
/**
 * Harness 输入区 ZCode 风格控件（模型选择器 / 上下文圆环面板 / 账户信息）的纯逻辑检查。
 * 驱动编译后的 apps/ui/dist/harness-chrome.js，不依赖 DOM。
 */
import assert from 'node:assert/strict';
import {
  CONTEXT_RING_CIRCUMFERENCE, accountSummaryView, contextRingDashOffset, contextUsage,
  draftGreeting, formatContextPercent, harnessHasModels, modelSelectionAvailable, modelTriggerView,
  modelUsageKey, normalizeModelUsage, preferredModelSelection, renderContextPanelHtml,
  renderModelList, renderModelProviderList, renderWorkspacePickerList, resolveModelMenuProvider,
} from '../apps/ui/dist/harness-chrome.js';

let passed = 0;
function check(name, fn) {
  fn();
  passed += 1;
  console.log(`ok ${passed} - ${name}`);
}

function status(extra = {}) {
  return {
    u: 0, level: 'ok', epoch: 0, estimatedInputTokens: 0, usableTokens: 0, contextWindow: 0, layers: [],
    inputTokens: 0, outputTokens: 0, cachedInputTokens: 0, totalTokens: 0, compactions: 0, savedTokens: 0,
    tokensPerSecond: 0, durationMs: 0, planType: '', nextResetAt: '', notice: '', error: '', ...extra,
  };
}

const catalog = {
  activeProvider: 'deepseek', activeModel: 'deepseek-chat',
  providers: [
    {
      id: 'deepseek', label: 'DeepSeek', kind: 'openai-compatible', baseUrl: 'https://api.deepseek.com/v1',
      models: ['deepseek-chat', 'deepseek-reasoner'], selectedModel: 'deepseek-chat',
      keyConfigured: true, keySource: 'env:DEEPSEEK_API_KEY', isCustom: false, active: true,
    },
    {
      id: 'openai', label: 'OpenAI', kind: 'openai-compatible', baseUrl: 'https://api.openai.com/v1',
      models: ['gpt-5', 'gpt-5-mini'], selectedModel: 'gpt-5',
      keyConfigured: false, keySource: 'none', isCustom: false, active: false,
    },
    {
      id: 'empty', label: 'Empty', kind: 'openai-compatible', baseUrl: 'https://example.test/v1',
      models: [], selectedModel: '', keyConfigured: false, keySource: 'none', isCustom: true, active: false,
    },
  ],
};

check('模型触发器只显示模型名，完整供应商信息放 title', () => {
  const view = modelTriggerView(catalog, 'deepseek', 'deepseek-reasoner');
  assert.equal(view.label, 'deepseek-reasoner');
  assert.equal(view.title, 'DeepSeek · deepseek-reasoner');
  assert.equal(view.available, true);
  assert.equal(modelTriggerView(catalog, 'deepseek', '').label, 'deepseek-chat');
});

check('无模型目录时模型触发器进入选择/设置入口', () => {
  const view = modelTriggerView({ activeProvider: '', activeModel: '', providers: [] }, '', '');
  assert.equal(view.label, '选择模型');
  assert.equal(view.available, false);
  assert.equal(harnessHasModels(catalog), true);
  assert.equal(harnessHasModels({ activeProvider: '', activeModel: '', providers: [] }), false);
});

check('提供商列表只展示已配置提供商，无多余文案', () => {
  const html = renderModelProviderList(catalog, 'deepseek', 'openai');
  assert.ok(html.includes('DeepSeek'));
  assert.ok(!html.includes('OpenAI'));
  assert.ok(!html.includes('Empty'));
  assert.ok(!html.includes('未配置'));
  assert.ok(html.includes('mp-provider focused'));
  assert.equal(resolveModelMenuProvider(catalog, 'deepseek', ''), 'deepseek');
  assert.equal(resolveModelMenuProvider(catalog, 'deepseek', 'openai'), 'deepseek');
});

check('模型列表支持搜索、当前勾选且不包含未配置提供商', () => {
  const html = renderModelList(catalog, 'deepseek', 'deepseek', '', 'deepseek-reasoner');
  assert.ok(html.includes('data-mp-model="deepseek-chat"'));
  assert.ok(html.includes('data-mp-model="deepseek-reasoner"'));
  assert.ok(html.includes('mp-model active'));
  assert.ok(html.includes('mp-check'));
  assert.ok(!html.includes('未配置'));

  const filtered = renderModelList(catalog, 'deepseek', 'deepseek', 'reason', 'deepseek-reasoner');
  assert.ok(filtered.includes('deepseek-reasoner'));
  assert.ok(!filtered.includes('deepseek-chat'));
  assert.equal(renderModelList(catalog, 'deepseek', 'deepseek', 'nope', ''), '<div class="mp-empty">—</div>');
});

check('上下文用量计算与百分比/等级', () => {
  const usage = contextUsage(status({ u: 0.35, estimatedInputTokens: 120, usableTokens: 340 }));
  assert.equal(usage.ratio, 0.35);
  assert.equal(usage.used, 120);
  assert.equal(usage.total, 340);
  assert.equal(usage.percent, '35%');
  assert.equal(usage.level, 'ok');
  assert.equal(usage.hasUsage, true);

  const fallback = contextUsage(status({ u: 0, estimatedInputTokens: 50, contextWindow: 200 }));
  assert.equal(fallback.ratio, 0.25);
  assert.equal(fallback.percent, '25%');
  assert.equal(contextUsage(status({ u: 0.82 })).level, 'critical');
  assert.equal(contextUsage(status({ u: 0.93 })).level, 'emergency');
  assert.equal(formatContextPercent(0.055), '5.5%');
  assert.equal(formatContextPercent(0), '0%');
  assert.equal(contextUsage(undefined).hasUsage, false);
});

check('上下文圆环 dashoffset 与 circumference 对应', () => {
  assert.equal(CONTEXT_RING_CIRCUMFERENCE.toFixed(2), '62.83');
  assert.equal(contextRingDashOffset(0), CONTEXT_RING_CIRCUMFERENCE);
  assert.equal(contextRingDashOffset(0.25).toFixed(2), (CONTEXT_RING_CIRCUMFERENCE * 0.75).toFixed(2));
  assert.equal(contextRingDashOffset(2), 0);
});

check('上下文面板：标题/用量/进度条/会话速率与压缩信息', () => {
  const html = renderContextPanelHtml({
    status: status({
      u: 0.35, estimatedInputTokens: 120, usableTokens: 340, contextWindow: 400,
      inputTokens: 130, outputTokens: 18, cachedInputTokens: 40, tokensPerSecond: 50,
      compactions: 1, savedTokens: 400,
    }),
    account: null,
    accountLoading: false,
    providerId: '',
    fmtTime: (iso) => iso ?? '',
  });
  assert.ok(html.includes('上下文容量'));
  assert.ok(html.includes('120/340 (35%)'));
  assert.ok(html.includes('ctx-progress-fill ok'));
  assert.ok(html.includes('输入'));
  assert.ok(html.includes('130'));
  assert.ok(html.includes('缓存'));
  assert.ok(html.includes('50.0 tok/s'));
  assert.ok(html.includes('压缩'));
  assert.ok(!html.includes('上下文 35%'));
  assert.ok(!html.includes('正常'));
});

check('账户面板：余额与订阅下次刷新，不显示订阅余量或冗余状态文案', () => {
  const balanceHtml = renderContextPanelHtml({
    status: status({ u: 0.2, estimatedInputTokens: 20, usableTokens: 100 }),
    account: {
      providerId: 'deepseek', providerLabel: 'DeepSeek', kind: 'api-key',
      balance: { display: 'CNY 12.34', amount: 12.34, currency: 'CNY' },
      note: '按量计费',
    },
    accountLoading: false,
    providerId: 'deepseek',
    fmtTime: (iso) => iso ?? '',
  });
  assert.ok(balanceHtml.includes('余额'));
  assert.ok(balanceHtml.includes('CNY 12.34'));
  assert.ok(!balanceHtml.includes('>按量计费<'));

  const subscriptionHtml = renderContextPanelHtml({
    status: status({ u: 0.42, estimatedInputTokens: 420, usableTokens: 1000 }),
    account: {
      providerId: 'openai', providerLabel: 'OpenAI', kind: 'subscription',
      subscription: { planType: 'plus', nextResetAt: '2026-12-22T12:34:00.000Z', note: '订阅说明' },
    },
    accountLoading: false,
    providerId: 'openai',
    fmtTime: () => '12-22 20:34',
  });
  assert.ok(subscriptionHtml.includes('订阅'));
  assert.ok(subscriptionHtml.includes('plus'));
  assert.ok(subscriptionHtml.includes('下次刷新'));
  assert.ok(subscriptionHtml.includes('12-22 20:34'));
  assert.ok(!subscriptionHtml.includes('余量'));
  assert.ok(!subscriptionHtml.includes('remaining'));
});

check('账户面板：加载中只有骨架，不可用显示短横线', () => {
  const loading = renderContextPanelHtml({
    status: status(),
    account: null,
    accountLoading: true,
    providerId: 'deepseek',
    fmtTime: () => '',
  });
  assert.ok(loading.includes('ctx-skeleton'));
  assert.ok(!loading.includes('查询中'));
  assert.ok(!loading.includes('加载中'));

  const unavailable = renderContextPanelHtml({
    status: status(),
    account: { providerId: 'deepseek', providerLabel: 'DeepSeek', kind: 'unknown', error: '无余额接口' },
    accountLoading: false,
    providerId: 'deepseek',
    fmtTime: () => '',
  });
  assert.ok(unavailable.includes('余额'));
  assert.ok(unavailable.includes('>—<'));
  assert.ok(!unavailable.includes('不可用'));
  assert.ok(!unavailable.includes('>无余额接口<'));
});

check('订阅额度窗口：面板显示各窗口余量，工具栏摘要取每月/首个窗口', () => {
  const account = {
    providerId: 'opencode-go', providerLabel: 'OpenCode Go', kind: 'subscription',
    subscription: {
      planType: 'OpenCode Go',
      quotas: [
        { id: 'rolling', label: '5 小时', usedPercent: 4, remainingPercent: 96, resetsAt: '2026-12-22T11:19:12.000Z' },
        { id: 'weekly', label: '每周', usedPercent: 17, remainingPercent: 83, resetsAt: '2026-12-28T00:00:00.000Z' },
        { id: 'monthly', label: '每月', usedPercent: 94, remainingPercent: 6, resetsAt: '2026-12-24T02:30:42.000Z' },
      ],
    },
  };
  const html = renderContextPanelHtml({
    status: status(), account, accountLoading: false, providerId: 'opencode-go',
    fmtTime: (iso) => iso ?? '',
  });
  assert.ok(html.includes('OpenCode Go'));
  assert.ok(html.includes('5 小时'));
  assert.ok(html.includes('>4%<'));
  assert.ok(html.includes('>94%<'));
  assert.ok(html.includes('ctx-quota-bar'));
  assert.ok(html.includes('danger'));
  const summary = accountSummaryView(account, false);
  assert.equal(summary.text, '每月 94%');
  assert.equal(summary.tone, 'danger');
  assert.ok(summary.title.includes('每月'));
  assert.equal(accountSummaryView(null, true), null);
  const balanceSummary = accountSummaryView({ providerId: 'x', providerLabel: 'x', kind: 'api-key', balance: { display: 'CNY 8.00' } }, false);
  assert.equal(balanceSummary.text, 'CNY 8.00');
  assert.equal(balanceSummary.tone, 'ok');
});

check('常用模型：默认选使用次数最多的已启用模型，支持回退与校验', () => {
  assert.deepEqual(preferredModelSelection(catalog, {}), { provider: 'deepseek', model: 'deepseek-chat' });
  const usage = normalizeModelUsage({
    [modelUsageKey('deepseek', 'deepseek-reasoner')]: 7,
    [modelUsageKey('openai', 'gpt-5')]: 99,
    'bad': -1,
  });
  assert.equal(usage[modelUsageKey('deepseek', 'deepseek-reasoner')], 7);
  assert.equal(usage[modelUsageKey('openai', 'gpt-5')], 99);
  // openai 未配置 key，不参与默认模型选择
  assert.deepEqual(preferredModelSelection(catalog, usage), { provider: 'deepseek', model: 'deepseek-reasoner' });
  assert.equal(modelSelectionAvailable(catalog, 'deepseek', 'deepseek-reasoner'), true);
  assert.equal(modelSelectionAvailable(catalog, 'openai', 'gpt-5'), false);
  assert.equal(preferredModelSelection({ activeProvider: '', activeModel: '', providers: [] }, usage), null);

  const html = renderModelList(catalog, 'deepseek', 'deepseek', '', 'deepseek-chat', usage);
  assert.ok(html.indexOf('deepseek-reasoner') < html.indexOf('deepseek-chat'));
  assert.ok(html.includes('mp-model-tag">常用</span>'));
});

check('新会话页工作区选择列表：搜索、当前勾选与转义', () => {
  const options = [
    { path: 'C:/work/agent-baton', alias: 'agent-baton' },
    { path: 'C:/work/sac', alias: 'sheep' },
  ];
  const html = renderWorkspacePickerList(options, 'C:\\work\\agent-baton\\', '');
  assert.ok(html.includes('ws-picker-item active'));
  assert.ok(html.includes('data-draft-workspace="C:/work/agent-baton"'));
  assert.ok(html.includes('ws-picker-check'));
  assert.ok(html.includes('sheep'));
  const filtered = renderWorkspacePickerList(options, 'C:/work/sac', 'SHEEP');
  assert.ok(filtered.includes('sheep'));
  assert.ok(!filtered.includes('agent-baton'));
  assert.ok(renderWorkspacePickerList(options, '', 'nothing').includes('没有匹配的工作区'));
});

check('新会话页问候语按时间段变化', () => {
  assert.equal(draftGreeting(7), '早上好，今天想做点什么？');
  assert.equal(draftGreeting(10), '上午好，今天想做点什么？');
  assert.equal(draftGreeting(15), '下午好，今天想做点什么？');
  assert.equal(draftGreeting(21), '晚上好，今天想做点什么？');
  assert.equal(draftGreeting(2), '夜深了，想做点什么？');
});

console.log(`harness-chrome checks passed: ${passed}`);
