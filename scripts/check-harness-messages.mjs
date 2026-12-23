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

check('普通工具消息仍渲染为折叠工具卡片', () => {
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
  assert.ok(result.html.includes('README.md'));
  assert.ok(!result.html.includes('ask-msg'));
});

console.log(`harness-messages checks passed: ${passed}`);
