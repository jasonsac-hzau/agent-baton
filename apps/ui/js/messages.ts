/**
 * 消息流渲染：本软件 Harness 会话 / 外部工具（群聊、单聊）。
 *
 * 输入均为真实 /api/v1/messages、/api/v1/harness/sessions/messages 与 /api/v1/route 的响应。
 */

import type { ChatTarget, Conflict, Message, MessageTool, RouteResponse, Skipped } from './types.js';
import { esc, hhmm, renderRich } from './util.js';
import { icon } from './icons.js';

const KIND_LABEL: Record<string, string> = { mod: '修改', cmd: '命令', read: '读取', dec: '决策' };
const AGENT_INITIAL: Record<string, string> = { harness: 'H', workbuddy: 'W', dsh: 'd', datalens: 'L' };
const AGENT_DISPLAY: Record<string, string> = { harness: 'Harness', workbuddy: 'workbuddy', dsh: 'dsh', datalens: 'datalens' };

export interface ThreadOptions {
  target: ChatTarget;
  messages: Message[];
  conflicts: Conflict[];
  runningAgents: string[];
  skipped?: Skipped[];
  routeCards?: RouteResponse[];
  workspaceAlias?: string;
}

export interface ThreadResult {
  html: string;
  dots: { id: string; title: string }[];
  empty: boolean;
}

function dayLabel(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  return `${date.getMonth() + 1} 月 ${date.getDate()} 日`;
}

export function renderToolCard(tools: MessageTool[], open = false): string {
  const kinds = [...new Set(tools.map((t) => KIND_LABEL[t.kind] ?? t.kind))].join(' · ');
  return `
    <details class="tool-card"${open ? ' open' : ''}>
      <summary>
        ${icon('terminal', 15)}
        <span>${tools.length} 次工具调用</span>
        <span class="tc-kind">${esc(kinds)}</span>
        ${icon('chevron-down', 15, 'tc-chev')}
      </summary>
      <div class="tool-rows">
        ${tools.map((t) => `
          <div class="tool-row">
            <span class="tk">${esc(KIND_LABEL[t.kind] ?? t.kind)}</span>
            <code>${esc(t.target)}</code>
            ${t.summary ? `<span class="tv${t.failed ? ' fail' : ''}">${esc(t.summary)}</span>` : ''}
          </div>`).join('')}
      </div>
    </details>`;
}

function renderUser(message: Message, id: string): string {
  return `<article class="msg user" id="${id}"><div class="bubble">${esc(message.text)}</div><div class="stamp">${hhmm(message.ts)}</div></article>`;
}

function renderAssistant(message: Message): string {
  const agentKey = message.agent || 'workbuddy';
  const initial = AGENT_INITIAL[agentKey] ?? agentKey.slice(0, 1).toUpperCase();
  const name = AGENT_DISPLAY[agentKey] ?? agentKey;
  return `
    <article class="msg assistant">
      <span class="avatar" data-agent="${esc(agentKey)}">${esc(initial)}</span>
      <div class="msg-main">
        <div class="msg-head">
          <span class="msg-name">${esc(name)}</span>
          <span class="msg-time">${hhmm(message.ts)}</span>
        </div>
        <div class="msg-body">${renderRich(message.text)}</div>
      </div>
    </article>`;
}

function renderAskMessage(tool: MessageTool, message: Message): string {
  const agentKey = message.agent || 'harness';
  const initial = AGENT_INITIAL[agentKey] ?? agentKey.slice(0, 1).toUpperCase();
  const name = AGENT_DISPLAY[agentKey] ?? agentKey;
  const text = tool.target || tool.summary;
  return `
    <article class="msg assistant ask-msg">
      <span class="avatar" data-agent="${esc(agentKey)}">${esc(initial)}</span>
      <div class="msg-main">
        <div class="msg-head">
          <span class="msg-name">${esc(name)}</span>
          <span class="msg-time">${hhmm(message.ts)}</span>
        </div>
        <div class="msg-body ask-question">${renderRich(text)}</div>
      </div>
    </article>`;
}

function renderToolMessage(message: Message): string {
  const tools = Array.isArray(message.tools) ? message.tools : [];
  if (tools.length === 0) return '';
  const asks = tools.filter((tool) => tool.kind === 'ask_user');
  const others = tools.filter((tool) => tool.kind !== 'ask_user');
  let html = asks.map((tool) => renderAskMessage(tool, message)).join('');
  if (others.length > 0) {
    html += `<article class="msg tool-msg"><div class="msg-main">${renderToolCard(others, false)}</div></article>`;
  }
  return html;
}

function renderConflict(conflict: Conflict): string {
  const agents = Array.isArray(conflict.agents) ? conflict.agents.join(' / ') : '';
  return `
    <div class="conflict-banner">
      ${icon('alert', 14)}
      <div><b>并发修改</b> <code>${esc(conflict.target)}</code><span class="cf-meta">${esc(agents)} · ${hhmm(conflict.firstAt)}–${hhmm(conflict.lastAt)}</span></div>
    </div>`;
}

export function renderRouteInline(result: RouteResponse): string {
  const top = result.recommendation ? `推荐 ${esc(result.recommendation)}` : '数据不足';
  const scores = (result.scores ?? [])
    .map((score) => `<span>${esc(score.agent)} ${Math.round(score.score * 100)}</span>`)
    .join('<span style="color:#555">·</span>');
  const skipped = (result.skipped ?? []).length
    ? `<div class="muted small" style="margin-top:6px">跳过：${result.skipped.map((item) => `${esc(item.agent)}（${esc(item.reason)}）`).join('、')}</div>`
    : '';
  return `
    <div class="route-inline">
      <h4>${icon('route', 14)} 路由推荐 <span class="pill soft-pill">${top}</span></h4>
      <div class="ri-score">${scores}</div>
      ${skipped}
    </div>`;
}

function runningRow(agent: string): string {
  const initial = AGENT_INITIAL[agent] ?? agent.slice(0, 1).toUpperCase();
  const name = AGENT_DISPLAY[agent] ?? agent;
  return `
    <div class="running-row">
      <span class="avatar" data-agent="${esc(agent)}" style="width:22px;height:22px;font-size:10.5px;margin-top:0">${esc(initial)}</span>
      <span class="running-dots"><i></i><i></i><i></i></span>
      <span>${esc(name)} 正在运行…</span>
    </div>`;
}

function emptyStateHtml(options: ThreadOptions): string {
  const skipped = (options.skipped ?? []).find((item) => item.agent === options.target);
  if (options.target === 'harness') {
    return `
      <div class="empty-state harness-empty">
        <div class="empty-ico">${icon('message', 26)}</div>
        <h2>开始新的 Harness 会话</h2>
        <p>当前工作区 ${esc(options.workspaceAlias ?? '未选择')}。发送消息后会在本地会话中记录；模型执行暂未接入。</p>
      </div>`;
  }
  if (options.target === 'datalens') {
    return `
      <div class="empty-state">
        <div class="empty-ico">${icon('folder', 26)}</div>
        <h2>datalens 未接入</h2>
        <p>${esc(skipped?.reason ?? '当前工作区下没有找到 CaDt-DataLens 的会话文件。Baton 不会伪造数据。')}</p>
        <button class="btn-soft" type="button" data-action="back-group">回到群聊</button>
      </div>`;
  }
  const label = options.target === 'group' ? '群聊' : options.target;
  return `
    <div class="empty-state">
      <div class="empty-ico">${icon('message', 26)}</div>
      <h2>${esc(label)} 暂无消息</h2>
      <p>${esc(skipped?.reason ?? '该工具在当前工作区还没有产生会话产物，或会话里没有可投影的消息。')}</p>
    </div>`;
}

interface StreamBlock {
  ts: string;
  kind: 'message' | 'conflict';
  message?: Message;
  conflict?: Conflict;
}

/** 渲染消息流；返回 HTML、定位轨点与是否为空态 */
export function renderThreadHtml(options: ThreadOptions): ThreadResult {
  const messages = options.messages ?? [];
  const conflicts = options.target === 'group' ? (options.conflicts ?? []) : [];
  const routeCards = options.routeCards ?? [];

  if (messages.length === 0 && conflicts.length === 0 && routeCards.length === 0) {
    return { html: emptyStateHtml(options), dots: [], empty: true };
  }

  const blocks: StreamBlock[] = [];
  for (const message of messages) {
    blocks.push({ ts: message.ts, kind: 'message', message });
  }
  for (const conflict of conflicts) {
    blocks.push({ ts: conflict.lastAt || conflict.firstAt || '', kind: 'conflict', conflict });
  }
  blocks.sort((a, b) => (a.ts === b.ts ? 0 : a.ts.localeCompare(b.ts)));

  let html = '';
  let lastDay = '';
  let userIndex = 0;
  const dots: { id: string; title: string }[] = [];

  for (const block of blocks) {
    const stamp = dayLabel(block.ts);
    if (stamp && stamp !== lastDay) {
      lastDay = stamp;
      html += `<div class="day"><span>${esc(stamp)}</span></div>`;
    }
    if (block.kind === 'conflict' && block.conflict) {
      html += renderConflict(block.conflict);
      continue;
    }
    const message = block.message;
    if (!message) continue;
    if (message.role === 'user') {
      const id = `u-${userIndex}`;
      dots.push({ id, title: String(message.text).replace(/\s+/gu, ' ').slice(0, 26) });
      html += renderUser(message, id);
      userIndex += 1;
    } else if (message.role === 'tool') {
      html += renderToolMessage(message);
    } else {
      html += renderAssistant(message);
    }
  }

  for (const card of routeCards) html += renderRouteInline(card);
  for (const agent of options.runningAgents ?? []) html += runningRow(agent);
  return { html, dots, empty: false };
}
