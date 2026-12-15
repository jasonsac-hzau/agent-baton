import { escapeHtml as esc } from './contacts.js';
import { renderMarkdown } from './markdown.js';
import type { Conflict, Message, SystemLine, ToolEntry } from './types.js';

/**
 * 消息流：提问右对齐、回复左对齐、工具调用折叠成卡片。
 *
 * 冲突横幅按时间插进消息流，而不是堆在顶部——「哪个位置撞的车」比「撞了几次」有用。
 */

const KIND_LABEL: Record<string, string> = { mod: '修改', cmd: '命令', read: '读取' };

function clock(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function day(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return `${d.getMonth() + 1} 月 ${d.getDate()} 日`;
}

function toolCard(message: Message): string {
  const groups = new Map<string, ToolEntry[]>();
  for (const tool of message.tools) {
    const list = groups.get(tool.kind) || [];
    list.push(tool);
    groups.set(tool.kind, list);
  }

  const rows: string[] = [];
  for (const [kind, list] of groups) {
    const targets = list.slice(0, 2).map((t) => t.target).filter(Boolean).join('、');
    const failed = list.filter((t) => t.failed).length;
    const more = list.length > 2 ? ` 等 ${list.length} 项` : '';
    const fail = failed > 0 ? `<span class="fail">${failed} 失败</span>` : '';
    rows.push(`<li><span class="tk">${KIND_LABEL[kind] || kind}</span><span class="tv">${esc(targets)}${more}</span>${fail}</li>`);
  }

  return `
    <div class="tool-card">
      <div class="tool-title">${message.tools.length} 次工具调用</div>
      <ul class="tool-list">${rows.join('')}</ul>
    </div>`;
}

function messageNode(message: Message, index: number, previous: Message | null): string {
  const id = `m-${index}`;
  if (message.role === 'tool') {
    return `<div class="row" id="${id}" data-msg="${index}">
      <span class="gutter"></span><div class="col">${toolCard(message)}</div></div>`;
  }

  if (message.role === 'user') {
    return `<div class="row me" id="${id}" data-msg="${index}">
      <div class="col"><div class="bubble me">${renderMarkdown(message.text)}</div>
      <div class="stamp">${clock(message.ts)}</div></div></div>`;
  }

  const sameAuthor = previous !== null && previous.role !== 'user' && previous.agent === message.agent;
  const head = sameAuthor
    ? ''
    : `<div class="author"><span class="avatar small" data-agent="${esc(message.agent)}">${esc(message.agent.slice(0, 1))}</span>${esc(message.agent)}<span class="stamp">${clock(message.ts)}</span></div>`;
  return `<div class="row" id="${id}" data-msg="${index}">
    <div class="col" data-agent="${esc(message.agent)}">${head}<div class="bubble">${renderMarkdown(message.text)}</div></div></div>`;
}

/** 流里的一个块：消息 / 冲突横幅 / 系统提示，按 ts 排序后渲染 */
type StreamBlock =
  | { ts: string; kind: 'message'; message: Message; index: number }
  | { ts: string; kind: 'conflict'; note: Conflict }
  | { ts: string; kind: 'system'; note: SystemLine };

/** 把消息、系统提示、冲突横幅按时间排成一条流 */
function buildBlocks(messages: Message[], conflicts: Conflict[], system: SystemLine[]): StreamBlock[] {
  const blocks: StreamBlock[] = messages.map((message, index) => ({
    ts: message.ts,
    kind: 'message',
    message,
    index,
  }));

  for (const note of conflicts) {
    blocks.push({
      ts: note.lastAt || '',
      kind: 'conflict',
      note,
    });
  }

  for (const note of system) {
    blocks.push({ ts: note.ts, kind: 'system', note });
  }

  blocks.sort((a, b) => (a.ts === b.ts ? 0 : a.ts.localeCompare(b.ts)));
  return blocks;
}

/** renderStream 需要的状态子集（app 的 AppState 可直接传入） */
export interface StreamState {
  messages: Message[];
  conflicts: Conflict[];
  system: SystemLine[];
}

export function renderStream(container: HTMLElement, state: StreamState): void {
  const { messages, conflicts, system } = state;
  if (messages.length === 0 && system.length === 0) {
    container.innerHTML = '<p class="empty">该会话暂无消息</p>';
    return;
  }

  const blocks = buildBlocks(messages, conflicts, system);
  let lastDay = '';
  let lastMessage: Message | null = null;
  const html: string[] = [];

  for (const block of blocks) {
    const stamp = day(block.ts);
    if (stamp && stamp !== lastDay) {
      lastDay = stamp;
      html.push(`<div class="day">${stamp}</div>`);
    }

    if (block.kind === 'message') {
      html.push(messageNode(block.message, block.index, lastMessage));
      lastMessage = block.message;
      continue;
    }
    if (block.kind === 'conflict') {
      const note = block.note;
      html.push(`<div class="conflict">并发修改 ${esc(note.target)}
        <span>${esc((note.agents || []).join(' / '))} · ${clock(note.firstAt)}–${clock(note.lastAt)}</span></div>`);
      continue;
    }
    html.push(`<div class="notice">${esc(block.note.text)}</div>`);
  }

  const nearBottom =
    container.dataset.ready !== '1' ||
    container.scrollHeight - container.scrollTop - container.clientHeight < 90;
  container.innerHTML = html.join('');
  container.dataset.ready = '1';
  if (nearBottom) container.scrollTop = container.scrollHeight;
}
