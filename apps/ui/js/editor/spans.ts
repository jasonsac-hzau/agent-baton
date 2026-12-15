/**
 * 把「token 分段」与「装饰区间」合成为一组带两类 class 的文本片段。
 *
 * 为什么需要它：Prism 的 token 是**按语法**切的，装饰（括号匹配、查找命中）
 * 是**按字符位置**切的，两套边界互不对齐。要让 `(` 变红而不破坏字符串里的
 * 引号着色，就必须按两套边界的并集把文本切开。
 *
 * 输入约定：decorations 已按 ch 升序、互不重叠（调用方负责，这里只做防御排序）。
 */

import type { Decoration, Span, Token, TokenLine } from './types.js';

/** 装饰区间规范化：丢弃非法项，排序，合并重叠（后者覆盖前者） */
function normalizeDecorations(list: readonly Decoration[] | null | undefined): Decoration[] {
  const valid: Decoration[] = [];
  for (const d of list ?? []) {
    if (d === null || d === undefined) continue;
    const ch = Number(d.ch);
    const len = Number(d.len);
    if (!Number.isFinite(ch) || !Number.isFinite(len) || len <= 0 || ch < 0) continue;
    valid.push({ ch, len, cls: String(d.cls ?? '') });
  }
  valid.sort((a, b) => a.ch - b.ch);
  const merged: Decoration[] = [];
  for (const d of valid) {
    const last = merged[merged.length - 1];
    if (last !== undefined && d.ch < last.ch + last.len) {
      // 重叠：先注册的装饰占位，后来者整段丢弃。
      // 不做「并集」——那会把颜色染到原本不该染的字符上（例如括号高亮盖住
      // 查找命中的邻接区间，看起来像两个字都被高亮了）。
      continue;
    }
    merged.push(d);
  }
  return merged;
}

export function composeSpans(tokens: Token[], decorations: Decoration[]): Span[] {
  const decos = normalizeDecorations(decorations);
  const out: Span[] = [];
  let pos = 0;
  let di = 0;

  for (const token of tokens) {
    const text = token.text;
    let i = 0;
    while (i < text.length) {
      const abs = pos + i;
      // 跳过已经过去的装饰
      while (di < decos.length && decos[di].ch + decos[di].len <= abs) di += 1;
      const deco = decos[di];
      const inDeco = deco !== undefined && deco.ch <= abs && abs < deco.ch + deco.len;

      if (inDeco) {
        const end = Math.min(deco.ch + deco.len, pos + text.length);
        out.push({ text: text.slice(i, end - pos), cls: token.cls, deco: deco.cls });
        i = end - pos;
        continue;
      }

      // 不在装饰里：切到「下一个装饰起点」或本 token 结尾，先小者
      const next = deco === undefined ? text.length : Math.min(deco.ch - pos, text.length);
      const stop = next > i ? next : text.length; // next <= i 说明装饰在本 token 之前，兜底走到底
      out.push({ text: text.slice(i, stop), cls: token.cls, deco: null });
      i = stop;
    }
    pos += text.length;
  }

  return out;
}

/** 纯文本行（无 token）也走同一条路径：包一层单一 token */
export function tokensFromPlain(line: string): TokenLine {
  return line === '' ? [] : [{ text: line, cls: null }];
}
