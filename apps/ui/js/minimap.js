import { escapeHtml as esc } from './contacts.js';

/**
 * 右侧定位轨：一个点 = 一条用户消息。
 *
 * 只标用户消息，不标工具事件——真实会话里 172 次文件写入会变成一串无意义的点。
 * 超过 60 条时按等距抽样，但首尾必留，保证「最早」和「最新」都能点到。
 */

const DOT_SLOT = 12;

function sample(list, max) {
  if (list.length <= max) return list;
  const step = (list.length - 1) / (max - 1);
  const picked = [];
  for (let i = 0; i < max; i += 1) picked.push(list[Math.round(i * step)]);
  return picked;
}

export function renderMinimap(container, messages) {
  const users = messages
    .map((message, index) => ({ message, index }))
    .filter((item) => item.message.role === 'user');

  if (users.length === 0) {
    container.innerHTML = '';
    return;
  }

  const slot = Math.max(14, Math.min(40, Math.floor((container.clientHeight - 20) / DOT_SLOT)));
  container.innerHTML = sample(users, slot)
    .map((item) => {
      const label = item.message.text.replace(/\s+/gu, ' ').slice(0, 50);
      return `<button class="dot" type="button" data-jump="m-${item.index}" title="${esc(label)}"></button>`;
    })
    .join('');
}

export function highlightDot(container, targetId) {
  for (const dot of container.querySelectorAll('.dot')) {
    dot.classList.toggle('on', dot.dataset.jump === targetId);
  }
}
