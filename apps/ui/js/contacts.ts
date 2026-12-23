/**
 * 消息传递好友列表（侧栏折叠模块）。
 *
 * 每个外部工具一个「好友」，群聊置顶；未读按上次查看时间由调用方算好传入。
 * 同时导出 escapeHtml 供 markdown.ts 复用（历史依赖）。
 */

const ESCAPES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

export function escapeHtml(value: unknown): string {
  return String(value).replace(/[&<>"']/g, (c) => ESCAPES[c] ?? c);
}

export interface FriendItem {
  key: string;
  title: string;
  preview: string;
  time: string;
  unread: number;
  running: boolean;
  skipped?: string;
  active: boolean;
}

function avatarText(key: string): string {
  if (key === 'group') return '群';
  if (key === 'workbuddy') return 'W';
  if (key === 'dsh') return 'd';
  if (key === 'datalens') return 'L';
  return key.slice(0, 1).toUpperCase();
}

export function renderFriendList(container: HTMLElement, items: FriendItem[]): void {
  container.innerHTML = items.map((item) => {
    const badge = item.unread > 0
      ? `<span class="chat-badge">${item.unread > 99 ? '99+' : item.unread}</span>`
      : '';
    const dot = item.running ? '<span class="chat-dot" title="正在运行"></span>' : '';
    return `
      <button class="chat-item${item.active ? ' active' : ''}" data-chat="${escapeHtml(item.key)}" type="button" title="${escapeHtml(`打开 ${item.title} 的消息页`)}">
        <span class="chat-avatar" data-agent="${escapeHtml(item.key)}">${escapeHtml(avatarText(item.key))}</span>
        <span class="chat-main">
          <span class="chat-top">
            <span class="chat-name">${escapeHtml(item.title)}</span>
            ${dot}
            <span class="chat-time">${escapeHtml(item.time)}</span>
          </span>
          <span class="chat-top-sub">
            <span class="chat-sub">${escapeHtml(item.preview)}</span>
            ${badge}
          </span>
        </span>
      </button>`;
  }).join('');
}
