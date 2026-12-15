import { escapeHtml as esc } from './contacts.js';
import type { Message } from './types.js';

/**
 * 右侧定位轨：收起时是一个点 = 一条用户消息；悬停时展开成可读的消息列表。
 *
 * 只收录**用户真实输入**。dsh 这类 CLI 的会话里，user 轮次混着大量系统注入内容
 * （<system-reminder>、<workspace_context>、截图占位、工具通知），它们不是人打的字，
 * 列出来只会把导航条变成噪音清单。
 *
 * 收起态的点做等距采样（上限 40），但展开列表给全部——采样是为了点的疏密，
 * 列表是为了能翻到每一条。
 */

const DOT_SLOT = 12;
const MAX_DOTS = 40;
const PREVIEW_CHARS = 70;

/** 系统注入/工具产物的开头特征，命中即视为非用户输入 */
const NOISE = [
  '<system-reminder',
  '<workspace_context',
  '<task_todos',
  '<time_context',
  '[浏览器截图',
  'Use the TaskOutput',
  'Summary of the conversation',
];

function isUserInput(message: Message): boolean {
  if (message.role !== 'user') return false;
  const text = String(message.text ?? '').trim();
  if (text.length === 0) return false;
  return !NOISE.some((prefix) => text.startsWith(prefix));
}

function sample<T>(list: T[], max: number): T[] {
  if (list.length <= max) return list;
  const step = (list.length - 1) / (max - 1);
  const picked: T[] = [];
  for (let i = 0; i < max; i += 1) picked.push(list[Math.round(i * step)]);
  return picked;
}

function clock(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function summary(text: string): string {
  const flat = String(text ?? '').replace(/\s+/gu, ' ').trim();
  return flat.length > PREVIEW_CHARS ? `${flat.slice(0, PREVIEW_CHARS)}…` : flat;
}

export function renderMinimap(container: HTMLElement, messages: Message[]): void {
  const users = messages
    .map((message, index) => ({ message, index }))
    .filter((item) => isUserInput(item.message));

  if (users.length === 0) {
    container.innerHTML = '';
    return;
  }

  const slot = Math.max(14, Math.min(MAX_DOTS, Math.floor((container.clientHeight - 20) / DOT_SLOT)));
  const rail = sample(users, slot)
    .map((item) => `<button class="dot" type="button" data-jump="m-${item.index}" aria-label="跳到 ${clock(item.message.ts)}"></button>`)
    .join('');

  const list = users
    .map(
      (item) => `<button class="mm-item" type="button" data-jump="m-${item.index}">
        <span class="mm-time">${clock(item.message.ts)}</span>
        <span class="mm-text">${esc(summary(item.message.text))}</span>
      </button>`,
    )
    .join('');

  container.innerHTML = `<div class="mm-rail">${rail}</div><div class="mm-list">${list}</div>`;
}

/** 当前阅读位置：收起态高亮点，展开态高亮列表项 */
export function highlightDot(container: HTMLElement, targetId: string): void {
  for (const dot of container.querySelectorAll<HTMLElement>('.dot')) {
    dot.classList.toggle('on', dot.dataset.jump === targetId);
  }
  for (const item of container.querySelectorAll<HTMLElement>('.mm-item')) {
    item.classList.toggle('on', item.dataset.jump === targetId);
  }
}
