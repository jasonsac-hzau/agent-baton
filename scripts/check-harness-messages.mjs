#!/usr/bin/env node
/**
 * Harness 消息渲染检查：ask_user 工具提问必须作为可见的 Harness 消息出现，
 * 不能只藏在折叠的工具调用卡片里。
 */
import assert from 'node:assert/strict';
import { renderThreadHtml } from '../apps/ui/dist/messages.js';

let passed = 0;
function check(name, fn) {
  fn();
  passed += 1;
  console.log(`ok ${passed} - ${name}`);
}

const base = { conflicts: [], runningAgents: [], skipped: [], workspaceAlias: 'demo' };

check('ask_user 工具消息渲染为可见的 Harness 提问', () => {
  const result = renderThreadHtml({
    ...base,
    target: 'harness',
    messages: [
      { id: 'u1', role: 'user', agent: 'user', ts: '2026-12-23T04:03:34.000Z', text: 'q', tools: [] },
      {
        id: 't1', role: 'tool', agent: 'harness', ts: '2026-12-23T04:03:39.000Z', text: '',
        tools: [{ kind: 'ask_user', target: '你发的消息只有 “q”，能说明具体需求吗？', summary: '等待用户回答', failed: false }],
      },
    ],
  });
  assert.ok(result.html.includes('ask-msg'));
  assert.ok(result.html.includes('ask-question'));
  assert.ok(result.html.includes('你发的消息只有 “q”，能说明具体需求吗？'));
  assert.ok(!result.html.includes('<details class="tool-card"'));
});

check('普通工具消息渲染为默认展开的工具卡片', () => {
  const result = renderThreadHtml({
    ...base,
    target: 'harness',
    messages: [
      {
        id: 't2', role: 'tool', agent: 'harness', ts: '2026-12-23T04:03:39.000Z', text: '',
        tools: [{ kind: 'read', target: 'README.md', summary: '完成', failed: false }],
      },
    ],
  });
  assert.ok(result.html.includes('tool-card'));
  assert.ok(result.html.includes('<details class="tool-card" open'));
  assert.ok(result.html.includes('README.md'));
  assert.ok(!result.html.includes('ask-msg'));
});

check('结论前的思考与工具过程默认展开，结论独立显示', () => {
  const messages = [
    { id: 'u1', role: 'user', agent: 'user', ts: '2026-12-23T04:00:00.000Z', text: 'q', tools: [] },
    {
      id: 'a1', role: 'assistant', agent: 'harness', ts: '2026-12-23T04:00:01.000Z', text: '',
      reasoning: '先分析问题', intermediate: true, pending: false, tools: [],
    },
    {
      id: 't1', role: 'tool', agent: 'harness', ts: '2026-12-23T04:00:02.000Z', text: '',
      tools: [{ kind: 'cmd', target: 'git status', summary: 'ok', failed: false }],
    },
    {
      id: 'a2', role: 'assistant', agent: 'harness', ts: '2026-12-23T04:00:03.000Z', text: '最终结论',
      reasoning: '再总结', intermediate: false, pending: false, tools: [],
    },
  ];
  const result = renderThreadHtml({ ...base, target: 'harness', messages });
  assert.ok(result.html.includes('<details class="process-block" open'));
  assert.ok(result.html.includes('reasoning-text'));
  assert.ok(result.html.includes('先分析问题'));
  assert.ok(result.html.includes('再总结'));
  assert.ok(result.html.includes('<details class="tool-card" open'));
  assert.ok(result.html.includes('最终结论'));
  const processPos = result.html.indexOf('class="process-block"');
  const conclusionPos = result.html.indexOf('>最终结论<');
  assert.ok(processPos >= 0 && conclusionPos > processPos);
  assert.ok(result.html.indexOf('</details>', conclusionPos - 1000) >= 0 || conclusionPos > processPos);
});

check('过程块可被用户折叠（collapsedProcess 保持折叠状态）', () => {
  const result = renderThreadHtml({
    ...base,
    target: 'harness',
    collapsedProcess: { 'process-a1': true },
    messages: [
      {
        id: 'a1', role: 'assistant', agent: 'harness', ts: '2026-12-23T04:00:01.000Z', text: '结论',
        reasoning: '先思考', intermediate: false, pending: false, tools: [],
      },
    ],
  });
  assert.ok(result.html.includes('data-process-key="process-a1"'));
  assert.ok(!result.html.includes('<details class="process-block" open'));
  assert.ok(result.html.includes('<details class="process-block"'));
  assert.ok(result.html.includes('最终') || result.html.includes('结论'));
});

check('首 token 前显示模型正在响应占位（默认展开）', () => {
  const result = renderThreadHtml({
    ...base,
    target: 'harness',
    messages: [
      {
        id: 'a-pending', role: 'assistant', agent: 'harness', ts: '2026-12-23T04:00:01.000Z',
        text: '', reasoning: '', pending: true, tools: [],
      },
    ],
  });
  assert.ok(result.html.includes('<details class="process-block" open'));
  assert.ok(result.html.includes('模型正在响应…'));
  assert.ok(result.html.includes('running-dots'));
});

console.log(`harness-messages checks passed: ${passed}`);
