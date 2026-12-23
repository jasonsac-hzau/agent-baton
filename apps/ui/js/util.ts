/** 通用的小工具：转义、时间格式化、轻量 Markdown、提示条。 */

const ESCAPES: Record<string, string> = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
  '"': '&quot;',
  "'": '&#39;',
};

export function esc(value: unknown): string {
  return String(value).replace(/[&<>"']/g, (c) => ESCAPES[c] ?? c);
}

export function hhmm(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return '';
  return `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`;
}

/** 行内 Markdown 子集：行内代码 + 粗体（先转义再加标记） */
export function mdInline(text: string): string {
  let value = esc(text);
  value = value.replace(/`([^`]+)`/g, '<code>$1</code>');
  value = value.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  return value;
}

export function renderRich(text: string): string {
  return String(text)
    .split(/\n{2,}/)
    .map((block) => `<p>${mdInline(block).replace(/\n/g, '<br>')}</p>`)
    .join('');
}

export function collapseSpace(text: string): string {
  return String(text).replace(/\s+/gu, ' ').trim();
}

let toastTimer: number | undefined;

export function toast(text: string): void {
  const el = document.getElementById('toast');
  if (el === null) return;
  el.textContent = text;
  el.classList.add('show');
  window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => el.classList.remove('show'), 3400);
}

export function autoGrow(el: HTMLTextAreaElement): void {
  el.style.height = 'auto';
  el.style.height = `${Math.min(el.scrollHeight, 140)}px`;
}
