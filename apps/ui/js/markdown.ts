import { escapeHtml as esc } from './contacts.js';

/**
 * 极简 Markdown 渲染器（零依赖，运行时不需要第三方包）。
 *
 * 安全前提：**所有文本先 escape 再加标记**。顺序不能反，否则 `<img onerror>`
 * 这类内容会直接进 DOM。行内代码用占位符暂存，避免其中的 `*` `_` 被二次解析。
 *
 * 支持：标题、段落、无序/有序列表、引用、围栏代码块（带语言）、表格、
 * 分割线、粗体、斜体、删除线、行内代码、链接。
 */

const SAFE_URL = /^(https?:\/\/|mailto:)/iu;
const FENCE = /^\s*```([\w+-]*)\s*$/u;
const FENCE_END = /^\s*```\s*$/u;
const HEADING = /^(#{1,6})\s+(.*)$/u;
const QUOTE = /^\s*>\s?/u;
const UL = /^\s*[-*+]\s+/u;
const OL = /^\s*\d+[.)]\s+/u;
const HR = /^\s*([-*_])\s*(\1\s*){2,}$/u;
const TABLE_SEP = /^\s*\|?\s*:?-{2,}[-\s:|]*$/u;
const PLACEHOLDER = /\u0000(\d+)\u0000/gu;

/** 行内标记。入参必须是已转义文本。 */
function inline(text: string): string {
  const codes: string[] = [];
  let out = text.replace(/`([^`\n]+)`/gu, (_match: string, code: string) => {
    codes.push(code);
    return `\u0000${codes.length - 1}\u0000`;
  });

  out = out.replace(/\*\*([^*\n]+)\*\*/gu, '<strong>$1</strong>');
  // 斜体：两侧不能紧邻 * 或字母数字，避免把 a*b*c 误判
  out = out.replace(/(^|[^*\w])\*([^*\n]+)\*(?!\*)/gu, '$1<em>$2</em>');
  out = out.replace(/~~([^~\n]+)~~/gu, '<del>$1</del>');
  out = out.replace(/\[([^\]\n]+)\]\(([^)\s]+)\)/gu, (match: string, label: string, url: string) => {
    if (!SAFE_URL.test(url)) return match;
    return `<a href="${url}" target="_blank" rel="noopener noreferrer">${label}</a>`;
  });

  return out.replace(PLACEHOLDER, (_match: string, index: string) => `<code>${codes[Number(index)]}</code>`);
}

function isBlockStart(line: string): boolean {
  return (
    FENCE.test(line) ||
    HEADING.test(line) ||
    QUOTE.test(line) ||
    UL.test(line) ||
    OL.test(line) ||
    HR.test(line)
  );
}

function parseRow(line: string): string[] {
  return line
    .trim()
    .replace(/^\||\|$/gu, '')
    .split('|')
    .map((cell: string) => cell.trim());
}

export function renderMarkdown(source: string | null | undefined): string {
  const text = String(source ?? '').replace(/\u0000/gu, '');
  const lines = text.split('\n');
  const blocks: string[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // 围栏代码块：内容原样输出，只做转义
    const fence = FENCE.exec(line);
    if (fence !== null) {
      const lang = fence[1];
      const buffer: string[] = [];
      i += 1;
      while (i < lines.length && !FENCE_END.test(lines[i])) {
        buffer.push(lines[i]);
        i += 1;
      }
      i += 1;
      const attr = lang.length > 0 ? ` data-lang="${esc(lang)}"` : '';
      blocks.push(`<pre class="code"${attr}><code>${esc(buffer.join('\n'))}</code></pre>`);
      continue;
    }

    if (HR.test(line)) {
      blocks.push('<hr>');
      i += 1;
      continue;
    }

    const heading = HEADING.exec(line);
    if (heading !== null) {
      const level = heading[1].length;
      blocks.push(`<h${level}>${inline(esc(heading[2].trim()))}</h${level}>`);
      i += 1;
      continue;
    }

    if (QUOTE.test(line)) {
      const buffer: string[] = [];
      while (i < lines.length && QUOTE.test(lines[i])) {
        buffer.push(lines[i].replace(QUOTE, ''));
        i += 1;
      }
      blocks.push(`<blockquote>${renderMarkdown(buffer.join('\n'))}</blockquote>`);
      continue;
    }

    // 表格：当前行含 |，下一行是分隔行
    if (line.includes('|') && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
      const head = parseRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].includes('|') && lines[i].trim() !== '') {
        rows.push(parseRow(lines[i]));
        i += 1;
      }
      const th = head.map((cell) => `<th>${inline(esc(cell))}</th>`).join('');
      const body = rows
        .map((row) => `<tr>${row.map((cell) => `<td>${inline(esc(cell))}</td>`).join('')}</tr>`)
        .join('');
      blocks.push(
        `<div class="table-wrap"><table><thead><tr>${th}</tr></thead><tbody>${body}</tbody></table></div>`,
      );
      continue;
    }

    if (UL.test(line)) {
      const items: string[] = [];
      while (i < lines.length && UL.test(lines[i])) {
        items.push(lines[i].replace(UL, ''));
        i += 1;
      }
      blocks.push(`<ul>${items.map((item) => `<li>${inline(esc(item))}</li>`).join('')}</ul>`);
      continue;
    }

    if (OL.test(line)) {
      const items: string[] = [];
      while (i < lines.length && OL.test(lines[i])) {
        items.push(lines[i].replace(OL, ''));
        i += 1;
      }
      blocks.push(`<ol>${items.map((item) => `<li>${inline(esc(item))}</li>`).join('')}</ol>`);
      continue;
    }

    if (line.trim() === '') {
      i += 1;
      continue;
    }

    // 段落：合并连续非空、非块起始行；段内换行用 <br> 保留
    const paragraph = [line];
    i += 1;
    while (i < lines.length && lines[i].trim() !== '' && !isBlockStart(lines[i])) {
      paragraph.push(lines[i]);
      i += 1;
    }
    const body = paragraph.map((row) => inline(esc(row))).join('<br>');
    blocks.push(`<p>${body}</p>`);
  }

  return blocks.join('');
}
