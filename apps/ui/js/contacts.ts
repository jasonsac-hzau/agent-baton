/**
 * 好友列表：一个 agent 就是一位「好友」，群聊置顶。
 *
 * 每个条目只依赖四个字段：预览、时间、未读、是否在跑。
 * 未读由调用方按「上次查看时间」算好传入——这里不做存储。
 */
import type { ContactItem } from './types.js';

export function renderContacts(container: HTMLElement, items: ContactItem[]): void {
  container.innerHTML = items
    .map((item) => {
      const badge = item.unread > 0
        ? `<span class="badge">${item.unread > 99 ? '99+' : item.unread}</span>`
        : '';
      const dot = item.running ? '<span class="live"></span>' : '';
      const avatar = item.kind === 'group'
        ? '<span class="avatar group">群</span>'
        : `<span class="avatar" data-agent="${escapeHtml(item.key)}">${escapeHtml(item.title.slice(0, 1))}</span>`;
      return `
        <button class="contact ${item.active ? 'on' : ''}" data-key="${escapeHtml(item.key)}" type="button">
          ${avatar}
          <span class="contact-main">
            <span class="contact-top">
              <span class="contact-name">${escapeHtml(item.title)}</span>
              <span class="contact-time">${escapeHtml(item.time || '')}</span>
            </span>
            <span class="contact-sub">${escapeHtml(item.subtitle || '')}</span>
          </span>
          ${dot}${badge}
        </button>`;
    })
    .join('');
}

const ESCAPES: Record<string, string> = {
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
};

export function escapeHtml(value: unknown): string {
  return String(value).replace(/[&<>"']/g, (c) => ESCAPES[c] ?? c);
}
