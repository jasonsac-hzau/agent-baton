/**
 * 查找匹配：纯函数，不碰 DOM。
 *
 * 匹配结果一律是**模型坐标** `{ line, ch, len }`——不用浏览器原生 find：
 * 原生 find 依赖 DOM 文本，窗口外的行根本不存在，7000 行文件里「全部高亮」
 * 必然是错的（EDITOR-CORE §9）。
 *
 * 限制（有意为之）：
 * - 不跨行匹配。模型是 `string[]`，跨行要找就得把全文拼起来再映射回来，
 *   代价远大于收益；VSCode 的多行搜索也很少用。
 * - `wholeWord` 用 `\b`，对中文不生效（`\b` 只认同 `\w`）。
 */

import type { FindOptions, Match, Pos } from './types.js';

const REGEX_SPECIALS = /[.*+?^${}()|[\]\\]/g;

/**
 * 构造匹配器。查询为空或正则非法时返回 null（面板据此显示 0/0，不崩）
 */
export function buildMatcher(query: string, options: FindOptions = {}): RegExp | null {
  if (typeof query !== 'string' || query === '') return null;
  const { caseSensitive = false, wholeWord = false, regex = false } = options;
  const flags = caseSensitive ? 'g' : 'gi';
  let source = regex ? query : query.replace(REGEX_SPECIALS, '\\$&');
  if (wholeWord) source = `\\b${source}\\b`;
  try {
    return new RegExp(source, flags);
  } catch {
    return null;
  }
}

/**
 * 全文扫描。空匹配（如正则 `a*`）必须手动前移 lastIndex，否则死循环。
 * limit 防止病态正则产出百万结果把页面卡死。
 */
export function findMatches(lines: string[], matcher: RegExp | null, limit = 5000): Match[] {
  if (matcher === null) return [];
  const out: Match[] = [];
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i] ?? '';
    matcher.lastIndex = 0;
    let found = matcher.exec(line);
    while (found !== null) {
      if (found[0].length === 0) {
        matcher.lastIndex += 1;
      } else {
        out.push({ line: i, ch: found.index, len: found[0].length });
        if (out.length >= limit) return out;
      }
      found = matcher.exec(line);
    }
  }
  return out;
}

/** 找出「当前光标之后」的第一个匹配，用于 Ctrl+F 落在光标附近而不是文件头 */
export function firstMatchAfter(matches: Match[], caret: Pos): number {
  if (matches.length === 0) return -1;
  for (let i = 0; i < matches.length; i += 1) {
    const m = matches[i];
    if (m.line > caret.line || (m.line === caret.line && m.ch >= caret.ch)) return i;
  }
  return 0;
}

/**
 * 全部替换。直接交给 `String.replace` 是为了让 `$1` / `$&` 这类捕获组引用
 * 正常工作——手写展开容易漏掉边界情况。
 */
export function replaceAllMatches(
  lines: string[],
  matcher: RegExp | null,
  replacement: string,
): { lines: string[]; count: number } {
  if (matcher === null) return { lines, count: 0 };
  let count = 0;
  const out = lines.map((line) => {
    matcher.lastIndex = 0;
    const hits = line.match(matcher);
    if (hits === null) return line;
    count += hits.length;
    matcher.lastIndex = 0;
    return line.replace(matcher, replacement);
  });
  return { lines: out, count };
}

/** 单处替换：按模型坐标换掉，返回新行 */
export function replaceOneMatch(line: string, replacement: string, ch: number, len: number): string {
  return line.slice(0, ch) + replacement + line.slice(ch + len);
}
