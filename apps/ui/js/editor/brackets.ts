/**
 * 括号配对：找出光标处括号的另一半，供高亮用。纯函数，不碰 DOM。
 *
 * 为什么不只看字符：字符串和注释里的括号不参与配对（`"("` 不该和代码里的 `)` 配）。
 * 我们手上没有语法树，但有 Prism 的 token —— token 的 class 里带 string/comment
 * 就说明这段字符不该算数。
 *
 * 扫描有预算（默认 20000 字符，约 500 行）：配不上的括号很常见（比如整个文件
 * 才有一个 `{`），没有预算就是每次光标移动都全文件扫一遍。
 */

import type { Pos, TokenLine } from './types.js';

const OPEN: Record<string, string> = { '(': ')', '[': ']', '{': '}' };
const CLOSE: Record<string, string> = { ')': '(', ']': '[', '}': '{' };

type Range = { start: number; end: number };

const IGNORE_CLS = /string|comment|regex|char|template|attr-value|doctype/;

/** 一行里被字符串/注释覆盖的字符区间 */
function ignoredRanges(lineTokens: TokenLine | null | undefined): Range[] {
  if (lineTokens === null || lineTokens === undefined || lineTokens.length === 0) return [];
  const ranges: Range[] = [];
  let pos = 0;
  for (const token of lineTokens) {
    const len = token.text.length;
    if (token.cls !== null && token.cls !== undefined && IGNORE_CLS.test(token.cls)) {
      ranges.push({ start: pos, end: pos + len });
    }
    pos += len;
  }
  return ranges;
}

function insideRanges(ranges: Range[], ch: number): boolean {
  for (const r of ranges) {
    if (ch >= r.start && ch < r.end) return true;
  }
  return false;
}

/**
 * 从 from 出发按 dir 扫描，找配对的另一半。
 * openCh 是「本侧括号」，closeCh 是「要找的括号」——两个方向都靠 depth 累加判断。
 */
function scan(
  lines: string[],
  tokens: TokenLine[] | null,
  from: Pos,
  dir: number,
  openCh: string,
  closeCh: string,
  limit: number,
): Pos | null {
  let line = from.line;
  let ch = from.ch;
  let depth = 0;
  let budget = limit;
  let cachedLine = -1;
  let cachedRanges: Range[] = [];

  for (;;) {
    if (budget <= 0) return null;
    budget -= 1;

    ch += dir;
    if (ch < 0) {
      line -= 1;
      if (line < 0) return null;
      ch = (lines[line] ?? '').length - 1;
    } else if (ch >= (lines[line] ?? '').length) {
      line += 1;
      if (line >= lines.length) return null;
      ch = 0;
    }

    const text = lines[line] ?? '';
    const c = text[ch];
    if (c === undefined) continue; // 空行

    if (line !== cachedLine) {
      cachedLine = line;
      cachedRanges = ignoredRanges(tokens?.[line]);
    }
    if (insideRanges(cachedRanges, ch)) continue;

    if (c === openCh) {
      depth += 1;
      continue;
    }
    if (c === closeCh) {
      if (depth === 0) return { line, ch };
      depth -= 1;
    }
  }
}

/** 取某位置的字符；落在字符串/注释里则视为不存在 */
function charAt(lines: string[], tokens: TokenLine[] | null, pos: Pos): string | null {
  const text = lines[pos.line] ?? '';
  if (pos.ch < 0 || pos.ch >= text.length) return null;
  if (insideRanges(ignoredRanges(tokens?.[pos.line]), pos.ch)) return null;
  return text[pos.ch];
}

export function findBracketPair(
  lines: string[],
  tokens: TokenLine[] | null,
  caret: Pos,
  limit = 20000,
): { open: Pos; close: Pos } | null {
  // 先看光标左侧（VSCode 顺序：靠左的括号优先），再看右侧
  const candidates = [
    { line: caret.line, ch: caret.ch - 1 },
    { line: caret.line, ch: caret.ch },
  ];
  for (const pos of candidates) {
    const c = charAt(lines, tokens, pos);
    if (c === null) continue;
    if (OPEN[c] !== undefined) {
      const match = scan(lines, tokens, pos, 1, c, OPEN[c], limit);
      if (match !== null) return { open: pos, close: match };
    } else if (CLOSE[c] !== undefined) {
      // 反向扫描：当前字符是「累加侧」，要找的是它的开括号
      // （写反了会导致 f(a) 从 ')' 往左扫时把更外层的 '(' 当成嵌套，一路走到文件头）
      const match = scan(lines, tokens, pos, -1, c, CLOSE[c], limit);
      if (match !== null) return { open: match, close: pos };
    }
  }
  return null;
}
