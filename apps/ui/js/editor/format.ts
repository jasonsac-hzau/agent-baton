/**
 * 格式化：去尾空格 + 末行换行。纯函数，不碰 DOM，可直接在 Node 里断言。
 *
 * 为什么不做「重排缩进」：本编辑器没有语法树，重排只能靠缩进启发式猜，
 * 一猜错就是整篇 diff。而真正的风险在字符串——模板字面量跨行时，行尾的
 * 空格是**内容的一部分**，删掉就是改数据。所以这里只做两件能证明安全的事：
 *
 *   1. 去掉行尾空格/制表符（跳过落在字符串、正则、字符、属性值里的那些）
 *   2. 保证文件以恰好一个换行结尾（EOL 由调用方按原文件的 eol 拼回）
 *
 * `tokens` 是 Prism 解析出的「每行一组 { text, cls }」，来自 code-editor 的
 * 行缓存。纯文本文件传 null，全部行都按普通文本处理。
 */

/**
 * 哪些 token 类别的行尾空白属于内容。
 * Prism 的类名是 `template-string` 这种带连字符的，所以按「段」匹配而不是全等：
 * string / template-string / regex / char / attr-value / url 都算内容。
 */
import type { TokenLine } from './types.js';

const PROTECTED_TOKEN = /(?:^|-)(?:string|regex|char|template|attr-value|url)$/;

/** trimTrailingWhitespace 的返回值 */
export interface TrimResult {
  lines: string[];
  changed: boolean;
  trimmed: number;
  skipped: number[];
}

/** normalizeFinalNewline 的返回值 */
export interface NewlineResult {
  lines: string[];
  changed: boolean;
  removedBlankLines: number;
  added: boolean;
}

/** formatLines 的报告 */
export interface FormatReport {
  trimmedLines: number;
  skippedLines: number[];
  finalNewlineAdded: boolean;
  removedBlankLines: number;
}

/** formatLines 的选项 */
export interface FormatOptions {
  trimTrailing?: boolean;
  finalNewline?: boolean;
  tokens?: TokenLine[] | null;
}

/** 行尾空白的起点；没有行尾空白时返回 -1 */
export function trailingWhitespaceStart(line: string): number {
  let i = line.length;
  while (i > 0) {
    const ch = line[i - 1];
    if (ch !== ' ' && ch !== '\t') break;
    i -= 1;
  }
  return i === line.length ? -1 : i;
}

/**
 * 从 `from` 开始的行尾空白是否落在受保护的 token 里。
 * 判定用「token 覆盖 from 这个位置」：只要空白的第一格属于字符串，整段都不动。
 */
export function isTrailingProtected(lineTokens: TokenLine | null | undefined, from: number): boolean {
  if (!Array.isArray(lineTokens)) return false;
  let ch = 0;
  for (const token of lineTokens) {
    const text = typeof token?.text === 'string' ? token.text : '';
    const start = ch;
    ch += text.length;
    if (ch <= from) continue;
    if (start > from) break; // token 起点已在空白之后，不可能覆盖它
    if (PROTECTED_TOKEN.test(String(token?.cls ?? ''))) return true;
  }
  return false;
}

/**
 * 去尾空白。跳过受保护的行，跳过的行号放进 `skipped` 供状态栏提示。
 */
export function trimTrailingWhitespace(lines: string[], tokens: TokenLine[] | null = null): TrimResult {
  const out: string[] = [];
  let trimmed = 0;
  const skipped: number[] = [];
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i] ?? '';
    const from = trailingWhitespaceStart(line);
    if (from < 0) {
      out.push(line);
      continue;
    }
    if (isTrailingProtected(tokens?.[i], from)) {
      out.push(line);
      skipped.push(i);
      continue;
    }
    out.push(line.slice(0, from));
    trimmed += 1;
  }
  return { lines: out, changed: trimmed > 0, trimmed, skipped };
}

/**
 * 末行换行：文件以恰好一个换行结尾，且不留多余尾部空行。
 * 空文件保持空（不凭空写一个换行进去，那会让 0 字节文件变成 1 字节）。
 */
export function normalizeFinalNewline(lines: string[]): NewlineResult {
  if (lines.length === 1 && (lines[0] ?? '') === '') {
    return { lines, changed: false, removedBlankLines: 0, added: false };
  }
  const out = [...lines];
  let removedBlankLines = 0;
  while (out.length > 1 && (out[out.length - 1] ?? '') === '' && (out[out.length - 2] ?? '') === '') {
    out.pop();
    removedBlankLines += 1;
  }
  const added = (out[out.length - 1] ?? '') !== '';
  if (added) out.push('');
  return { lines: out, changed: added || removedBlankLines > 0, removedBlankLines, added };
}

/**
 * 一次格式化：两步串行，返回新数组与人类可读的报告。
 * `options.tokens` 必须与 `lines` 等长（有折叠时也按文档行给，不是视觉行）。
 */
export function formatLines(
  lines: string[],
  options: FormatOptions = {},
): { lines: string[]; changed: boolean; report: FormatReport } {
  const { trimTrailing = true, finalNewline = true, tokens = null } = options;
  let current = lines;
  const report: FormatReport = {
    trimmedLines: 0,
    skippedLines: [],
    finalNewlineAdded: false,
    removedBlankLines: 0,
  };

  if (trimTrailing) {
    const result = trimTrailingWhitespace(current, tokens);
    current = result.lines;
    report.trimmedLines = result.trimmed;
    report.skippedLines = result.skipped;
  }

  if (finalNewline) {
    const result = normalizeFinalNewline(current);
    current = result.lines;
    report.finalNewlineAdded = result.added;
    report.removedBlankLines = result.removedBlankLines;
  }

  return {
    lines: current,
    changed: report.trimmedLines > 0 || report.finalNewlineAdded || report.removedBlankLines > 0,
    report,
  };
}
