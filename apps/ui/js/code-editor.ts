/**
 * 代码编辑器内核：contenteditable + 虚拟化 + Prism 行缓存。零依赖。
 *
 * ── DOM 结构（参考 CodeMirror 的三层分离） ──
 *   .ce-wrap   ← 滚动容器（overflow:auto）。它的尺寸永不因内容变化而变
 *     .ce-sizer ← 只负责撑出「总行数 × 行高」的高度，让滚动条稳定
 *     .ce-lines ← absolute + translateY，只放可视行；contenteditable 在它上面
 *
 * ── 为什么不用 padding 撑高度 ──
 * 改 padding 会改变滚动内容的几何尺寸，导致 scrollTop 语义漂移、滚动条反复
 * 重算尺寸（表现为抖动/闪烁）。sizer + transform 不触发 reflow，也不动滚动条。
 *
 * ── 输入策略 ──
 * 打字时不调 Prism 全文解析（7000 行要 100ms+，每键一次必卡）。当前行先用上
 * 一版 token 渲染，150ms 空闲后只重解析可视窗口 ±50 行。
 *
 * ── 行号语义 ──
 * `first/last` 是**视觉行**（滚动与渲染单位），DOM 上的 `data-i` 是**文档行**。
 * 折叠未启用时两者恒等，但必须分开：加折叠后只换 linemap 的实现，其余不动。
 */

import { normalizeSelection, joinLines, sliceSelection, splitText } from './editor/model.js';
import { createLineMap } from './editor/linemap.js';
import { readSelection, writeSelection } from './editor/selection.js';
import { createCommands } from './editor/commands.js';
import { createHistory } from './editor/history.js';
import {
  copyLinesDown, copyLinesUp, deleteLines, diffRange, indentForEnter, indentLines, insertLinesAt,
  leftPartForEnter, moveLinesDown, moveLinesUp, outdentLines, PAIRS, shouldCloseQuote,
} from './editor/textops.js';
import { buildMatcher, findMatches, firstMatchAfter, replaceAllMatches, replaceOneMatch } from './editor/search.js';
import { createFindBar } from './editor/find.js';
import { createPalette } from './editor/palette.js';
import { formatLines } from './editor/format.js';
import { composeSpans, tokensFromPlain } from './editor/spans.js';
import type { Caret, Decoration, Match, Pos, Selection, Token, TokenLine, Tx } from './editor/types.js';
import type { FormatReport } from './editor/format.js';
import { findBracketPair } from './editor/brackets.js';
import { specFor, toggleLineComments } from './editor/comments.js';

const OVERSCAN = 30;
const REPARSE_DELAY = 150;

function esc(text) {
  return text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
}

/** Prism 解析 → 扁平 token 流（跨行结构在这一步已经解析完，是唯一正确的入口） */
function parseFlat(text: string, lang: string | null): Token[] | null {
  const prism = window.Prism;
  if (prism === undefined || lang === null || lang === undefined) return null;
  const grammar = prism.languages[lang];
  if (grammar === undefined) return null;

  let tree;
  try {
    tree = prism.tokenize(text, grammar);
  } catch {
    return null;
  }

  const flat: Token[] = [];
  function walk(nodes: unknown[], cls: string | null): void {
    for (const node of nodes) {
      if (typeof node === 'string') {
        flat.push({ text: node, cls });
        continue;
      }
      const piece = node as { content?: unknown; type?: string };
      if (Array.isArray(piece.content)) walk(piece.content, piece.type ?? null);
      else flat.push({ text: String(piece.content), cls: piece.type ?? null });
    }
  }
  walk(tree, null);
  return flat;
}

/** 扁平 token 流 → 按行切分 */
function splitLines(flat: Token[]): TokenLine[] {
  const out: TokenLine[] = [[]];
  for (const piece of flat) {
    const parts = piece.text.split('\n');
    for (let i = 0; i < parts.length; i += 1) {
      if (i > 0) out.push([]);
      const part = parts[i];
      if (part !== undefined && part !== '') out[out.length - 1].push({ text: part, cls: piece.cls });
    }
  }
  return out;
}

/** 全文解析（打开文件时一次） */
function parseTokens(text: string, lang: string | null): TokenLine[] | null {
  const flat = parseFlat(text, lang);
  return flat === null ? null : splitLines(flat);
}

export interface CodeEditorOptions {
  text: string;
  /** null 表示纯文本（不高亮） */
  lang: string | null;
  onChange: (text: string) => void;
  /** 一次性状态提示（格式化结果等） */
  onStatus?: (text: string) => void;
}

export function createCodeEditor(options: CodeEditorOptions) {
  const { lang, onChange, onStatus } = options;
  // 模型里绝不能留 \r：渲染后 \r 被浏览器吃掉，输入时 textContent 变 \n，
  // 与模型不等 → 误触发「拆行」兜底 → 每敲一键多一个空行。
  // eol 由 setText 重算（409 覆盖可能换成另一种换行），所以是 let。
  let { eol, lines } = splitText(options.text);
  const map = createLineMap(lines.length);
  let tokens: TokenLine[] | null = null;
  let composing = false;
  let lineH = 20;
  // 视口高度缓存：滚动时每帧读 clientHeight 会强制布局，改为 resize 时更新
  let viewH = 0;
  let first = -1;
  let last = -1;
  let reparseTimer = 0;
  // 输入只改模型，通知由防抖统一发出——每键都 join 全文（7000 行 142KB）
  // 会造成 GC 压力累积，按住键十几个字符后开始卡
  let pendingChange = false;

  const history = createHistory();
  const lenOf = (index) => (lines[index] ?? '').length;
  /** 待重绘的行（输入后只重绘这些，避免整窗重建打断输入） */
  const dirtyLines = new Set<number>();
  /**
   * 用「旧 token」渲染过的行。token 是按行号索引的，splice 之后（撤销、删行、
   * 回车、粘贴）索引整体错位，而重解析要等 150ms 防抖；这段窗口里必须记下来，
   * 否则那几行会一直显示旧内容直到下次滚动。
   */
  const staleLines = new Set<number>();

  /**
   * Tab 宽度读 CSS 变量——设置面板改的就是它，与渲染用的 tab-size 同源。
   * 只在操作时读一次（不是每帧），getComputedStyle 的开销可以接受。
   */
  function currentTabSize() {
    const raw = getComputedStyle(wrap).getPropertyValue('--tab-size').trim();
    const size = Number.parseInt(raw, 10);
    return Number.isFinite(size) && size > 0 ? size : 2;
  }

  /**
   * 选区模型。虚拟化下 DOM 只有 44 行，「全选」「跨 5000 行」在 DOM 里根本
   * 表达不了，所以真相必须存在这里；DOM 只承载可见的那一段。
   * 只在用户操作结束时更新（mouseup / keyup / 程序化设置），不在 render 里更新——
   * 否则重建后读到的 collapsed 光标会把跨窗选区覆盖掉。
   */
  let selModel: Selection | null = null;

  // ── 查找状态 ──
  let findQuery = '';
  let findMatcher: RegExp | null = null;
  let findResults: Match[] = [];
  let findIndex = -1;
  /** 命中的文档行，render 时给行加背景（当前匹配另有选区高亮） */
  const findLines = new Set<number>();

  // ── 折叠状态 ──
  /** 折叠起始行（render 时给这些行加折叠标记） */
  let foldHeads = new Set<number>();

  // ── 括号高亮 / 当前行 ──
  /** 光标处括号的配对结果；null 表示光标不在括号旁或配不上 */
  let bracketPair: { open: Pos; close: Pos } | null = null;
  /** 光标所在文档行（-1 表示没有光标），render 时用来加当前行背景 */
  let caretLine = -1;

  const wrap = document.createElement('div');
  wrap.className = 'ce-wrap';

  const sizer = document.createElement('div');
  sizer.className = 'ce-sizer';

  const linesEl = document.createElement('div');
  linesEl.className = 'ce-lines';
  linesEl.contentEditable = 'true';
  linesEl.spellcheck = false;
  linesEl.setAttribute('role', 'textbox');
  linesEl.setAttribute('aria-multiline', 'true');

  wrap.append(sizer, linesEl);

  /**
   * 改行的唯一入口。lines 与 tokens 必须同步增删，
   * 否则 lineHtml(i) 会取到别的行的 token（表现为颜色串行）。
   */
  /**
   * 行数或折叠变化后统一同步：sizer 高度按**视觉**行数算，折叠标记跟着重建。
   * 三处调用（spliceLines / syncFromDom / 整篇替换）都走这里，避免只改一处
   * 导致「sizer 用旧高度」或「折叠标记指向不存在的行」。
   */
  function applyDocSize() {
    sizer.style.height = `${map.visualCount * lineH}px`;
    foldHeads = new Set(map.getFolds().map((f) => f.start));
  }

  function spliceLines(start, deleteCount, insert) {
    lines.splice(start, deleteCount, ...insert);
    if (tokens !== null) {
      tokens.splice(start, deleteCount, ...insert.map(() => []));
    }
    map.resize(lines.length);
    applyDocSize();
  }

  function measure() {
    const v = Number.parseFloat(getComputedStyle(wrap).lineHeight);
    if (Number.isFinite(v) && v > 0) lineH = v;
    if (!Number.isFinite(lineH) || lineH <= 0) lineH = 20;
    viewH = wrap.clientHeight;
  }

  function reparse() {
    tokens = parseTokens(lines.join('\n'), lang);
  }

  /**
   * 只重解析可视窗口 ± 50 行。
   * 输入时全文重解析 7000 行要 100ms+（中文输入尤其明显），而实际只有当前
   * 行附近可能变。往前取 50 行是为了覆盖多行注释/模板字符串的起点。
   */
  function reparseWindow() {
    if (tokens === null) {
      reparse();
      return;
    }
    if (first < 0 || last <= first) return;
    // first/last 是视觉行，解析必须换回文档行
    const docFirst = map.toDoc(first);
    const docLast = map.toDoc(last);
    const from = Math.max(0, docFirst - 50);
    const to = Math.min(lines.length, docLast + 50);
    if (to <= from) return;
    const flat = parseFlat(lines.slice(from, to).join('\n'), lang);
    if (flat === null) return;
    const parts = splitLines(flat);
    for (let i = from; i < to; i += 1) tokens[i] = parts[i - from] ?? [];
  }

  /**
   * 防抖：空闲后再重解析，避免每键一次。
   *
   * 注意这里**不能整窗重建**：`render(true)` 会 replaceChildren 掉所有行，
   * 打断浏览器的输入队列；用户连续输入时（尤其点击行中间、行内有多个
   * token span）会出现「吞首字符 + 行被复制成两行」。所以只重绘内容真的
   * 变过的那几行，其它行的 DOM 一律不动。
   */
  function scheduleReparse() {
    window.clearTimeout(reparseTimer);
    reparseTimer = window.setTimeout(() => {
      reparseWindow();
      // 之前拿旧 token 渲染过的行：现在 token 是新的，补一次重绘把文字与颜色都修正
      if (staleLines.size > 0) {
        for (const line of staleLines) repaintLine(line);
        staleLines.clear();
      }
      if (dirtyLines.size > 0) {
        for (const line of dirtyLines) repaintLine(line);
        dirtyLines.clear();
      }
      if (pendingChange) {
        pendingChange = false;
        onChange(lines.join(eol));
      }
      // 输入期间跳过了括号刷新（怕打断输入队列），停手后在这里补算一次，
      // 否则刚敲的左括号要等到下一次移动光标才高亮
      scheduleCaretRefresh();
    }, REPARSE_DELAY);
  }

  /**
   * 文档行 → HTML。
   * `decorations` 是按字符位置的装饰（括号高亮等），与 token 的分段边界不对齐，
   * 所以要走 composeSpans 按两套边界的并集切开；没有装饰时走快路径，不产生多余 span。
   */
  /**
   * token 覆盖的字符数是否与该行内容等长。
   * 不等就意味着 tokens 是 splice 之后的旧值（行号错位或整组为空），不能用来渲染。
   */
  function tokensCover(toks: TokenLine | undefined | null, raw: string): boolean {
    if (!Array.isArray(toks)) return false;
    let covered = 0;
    for (const token of toks) covered += typeof token?.text === 'string' ? token.text.length : 0;
    return covered === raw.length;
  }

  function lineHtml(index: number, decorations: Decoration[] = []): string {
    const raw = lines[index] ?? '';
    const toks = tokens?.[index];
    // 必须校验 token 与内容等长：splice 之后（回车合并、删行、撤销）索引会整体错位，
    // 而重解析要等 150ms 防抖。拿旧 token 渲染会出现「模型对、屏幕少半行」——
    // 实测：回车后在下一行行首按 Backspace 合并，屏幕只剩前一段内容（P9 抓到）
    const fresh = tokens === null ? false : tokensCover(toks, raw);
    if (tokens !== null && !fresh) staleLines.add(index);
    const base: TokenLine = tokens === null || !fresh ? tokensFromPlain(raw) : (toks ?? []);
    if (base.length === 0) return '&nbsp;';

    const spans = decorations.length === 0
      ? base.map((t) => ({ text: t.text, cls: t.cls, deco: null }))
      : composeSpans(base, decorations);
    if (spans.length === 0) return '&nbsp;';

    let out = '';
    for (const span of spans) {
      const classes: string[] = [];
      if (span.cls !== null && span.cls !== undefined) classes.push(`token ${span.cls}`);
      if (span.deco !== null && span.deco !== undefined) classes.push(span.deco);
      out += classes.length === 0
        ? esc(span.text)
        : `<span class="${classes.join(' ')}">${esc(span.text)}</span>`;
    }
    return out;
  }

  /** 某行要用的装饰：光标处括号配对（两端可能不同行） */
  function decorationsFor(index: number): Decoration[] {
    if (bracketPair === null) return [];
    const out: Decoration[] = [];
    if (bracketPair.open.line === index) out.push({ ch: bracketPair.open.ch, len: 1, cls: 'bracket-match' });
    if (bracketPair.close.line === index) out.push({ ch: bracketPair.close.ch, len: 1, cls: 'bracket-match' });
    return out;
  }

  function makeLine(index) {
    const div = document.createElement('div');
    div.className = 'ce-line';
    div.dataset.i = String(index);
    div.dataset.n = String(index + 1);
    div.innerHTML = lineHtml(index, decorationsFor(index));
    if (index === caretLine) div.classList.add('caret-line');
    return div;
  }

  /** 可视行窗口，保证至少 1 行：容器高度为 0 时也不会算出空窗口 */
  function windowOf() {
    const total = map.visualCount;
    const height = viewH || lineH * 30;
    const perScreen = Math.max(1, Math.ceil(height / lineH));
    const f = Math.max(0, Math.floor(wrap.scrollTop / lineH) - OVERSCAN);
    const l = Math.min(total, f + perScreen + OVERSCAN * 2);
    return { first: f, last: Math.max(f + 1, l) };
  }

  /** 重渲染可视区。窗口没变直接返回，滚动时不产生任何 DOM 操作 */
  function render(force = false) {
    sizer.style.height = `${map.visualCount * lineH}px`;

    const w = windowOf();
    if (!force && w.first === first && w.last === last) return;

    // replaceChildren 会销毁所有文本节点，Selection 随之失效并复位到容器开头。
    // 必须在重建之前读取光标，重建之后再放回去。
    const caret = getCaret();
    const hadFocus = document.activeElement === linesEl;

    first = w.first;
    last = w.last;
    // first/last 是视觉行；DOM 行的 data-i 必须写文档行，否则行号与光标全错
    linesEl.style.transform = `translateY(${first * lineH}px)`;
    // 可见文档行区间：判断「光标是否还在视口内」必须用文档行，不能用视觉行。
    // 这两个变量原先只在 reparseWindow 里定义过，render 直接引用会抛
    // ReferenceError（P9 实测抓到）——渲染中途抛出，调用方 commit 的
    // scheduleReparse 与 setCaret 全被跳过，表现是「光标跳回开头 + 不重解析」
    const docFirst = map.toDoc(first);
    const docLast = map.toDoc(Math.max(first, last - 1)) + 1;

    const frag = document.createDocumentFragment();
    for (let i = first; i < last; i += 1) {
      const docLine = map.toDoc(i);
      const div = makeLine(docLine);
      // 查找命中的整行加背景；当前匹配另由选区高亮标出
      if (findLines.has(docLine)) div.classList.add('find-hit');
      if (foldHeads.has(docLine)) div.classList.add('fold-head');
      frag.append(div);
    }
    linesEl.replaceChildren(frag);

    // 光标只在视口内才恢复：滚动到远处时不能把它拽回来
    if (caret !== null && caret.line >= docFirst && caret.line < docLast) {
      if (hadFocus) linesEl.focus({ preventScroll: true });
      setCaret(caret.line, caret.offset);
    }
  }

  /** 只重绘一行（输入时用），保留光标 */
  function repaintLine(index) {
    const target = linesEl.querySelector(`.ce-line[data-i="${index}"]`);
    if (target === null) return;
    // 存在非折叠选区时不能重建该行：innerHTML 会摧毁选区锚点
    const sel = window.getSelection();
    if (sel !== null && !sel.isCollapsed) return;
    const caret = getCaret();
    const hadFocus = document.activeElement === linesEl;
    target.innerHTML = lineHtml(index, decorationsFor(index));
    if (hadFocus) linesEl.focus({ preventScroll: true });
    if (caret !== null && caret.line === index) setCaret(index, caret.offset);
  }

  function getCaret(): Caret | null {
    const sel = window.getSelection();
    if (sel === null || sel.rangeCount === 0) return null;
    const range = sel.getRangeAt(0);
    // startContainer 可能是文本节点本身，也可能是元素；统一收窄成 Element 才能 closest/dataset
    const start = range.startContainer;
    const node: Element | null = start.nodeType === Node.TEXT_NODE ? start.parentElement : (start as Element);
    if (node === null) return null;
    const lineEl = node.closest('.ce-line') as HTMLElement | null;
    if (lineEl === null) return null;
    const index = Number(lineEl.dataset.i);
    if (!Number.isFinite(index)) return null;

    const probe = document.createRange();
    probe.selectNodeContents(lineEl);
    probe.setEnd(range.startContainer, range.startOffset);
    return { line: index, offset: probe.toString().length };
  }

  function setCaret(line: number, offset: number): void {
    const lineEl = linesEl.querySelector(`.ce-line[data-i="${line}"]`);
    if (lineEl === null) return;
    const max = (lines[line] ?? '').length;
    const want = Math.max(0, Math.min(offset, max));

    const walker = document.createTreeWalker(lineEl, NodeFilter.SHOW_TEXT);
    let acc = 0;
    let node: Node | null = walker.nextNode();
    while (node !== null) {
      // walker 只走 SHOW_TEXT，但 nextNode() 的静态返回类型是宽 Node，取 length 前必须收窄
      const text = node as Text;
      const len = text.length;
      if (acc + len >= want) {
        const range = document.createRange();
        range.setStart(text, Math.min(want - acc, len));
        range.collapse(true);
        const sel = window.getSelection();
        if (sel !== null) {
          sel.removeAllRanges();
          sel.addRange(range);
        }
        return;
      }
      acc += len;
      node = walker.nextNode();
    }

    // 行内无可落点（空行只有 &nbsp;）：落到行尾
    const range = document.createRange();
    range.selectNodeContents(lineEl);
    range.collapse(false);
    const sel = window.getSelection();
    if (sel !== null) {
      sel.removeAllRanges();
      sel.addRange(range);
    }
  }

  /**
   * 把 DOM 文本读回模型，并给出可入撤销栈的行级变更。
   * 不做窗口过滤：data-i 就是真实行号，DOM 里只有可视行，遍历它们即可。
   */
  function syncFromDom(): { edits: Array<{ from: number; removed: string[]; inserted: string[] }> } {
    const edits: Array<{ from: number; removed: string[]; inserted: string[] }> = [];
    for (const node of linesEl.querySelectorAll('.ce-line')) {
      const lineEl = node as HTMLElement;
      const index = Number(lineEl.dataset.i);
      if (!Number.isFinite(index) || index < 0 || index >= lines.length) continue;
      // &nbsp; 只是空行占位，必须从内容里剔除，否则会混进模型和文件
      const text = node.textContent.replaceAll('\u00a0', '');
      const before = lines[index] ?? '';
      if (before === text) continue;
      // 兜底：浏览器可能插了 <br>，出现换行说明行结构被破坏
      if (text.includes('\n')) {
        const inserted = text.split('\n');
        spliceLines(index, 1, inserted);
        edits.push({ from: index, removed: [before], inserted });
        render(true);
        return { edits };
      }
      lines[index] = text;
      edits.push({ from: index, removed: [before], inserted: [text] });
    }
    if (edits.length > 0) {
      map.resize(lines.length);
      applyDocSize();
    }
    return { edits };
  }

  /**
   * 输入后：只同步模型，不碰 DOM。
   * 在 input 事件里重建 innerHTML 会打断浏览器的输入队列 / IME 状态，
   * 快速输入时表现为「漏掉字符」。颜色由 150ms 后的 reparse + render 统一刷新。
   */
  function afterInput() {
    const { edits } = syncFromDom();
    if (edits.length > 0) {
      const after = getCaret();
      for (const edit of edits) {
        // 用长度差推回编辑前光标：插入则减，删除则加（普通输入每次只 1 行）
        const delta = (edit.inserted[0] ?? '').length - (edit.removed[0] ?? '').length;
        // getCaret 返回的是 { line, offset }：原 JS 版误写 after.ch（恒 undefined → NaN），
        // 导致输入后撤销的光标落点丢失；迁 TS 时随之改正为 after.offset
        const caretBefore =
          after === null
            ? { line: edit.from, ch: 0 }
            : { line: after.line, ch: Math.max(0, after.offset - delta) };
        history.push({
          from: edit.from,
          removed: edit.removed,
          inserted: edit.inserted,
          caretBefore,
          caretAfter: after === null ? { line: edit.from, ch: 0 } : { line: after.line, ch: after.offset },
          kind: 'type',
          time: Date.now(),
        });
      }
      pendingChange = true;
      // 内容变了，旧选区作废；下次 mouseup/keyup 会重新采集
      selModel = null;
      // 只让改过的行参与重绘：整窗重建会在用户还没停手时打断输入
      for (const edit of edits) {
        for (let i = 0; i < edit.inserted.length; i += 1) dirtyLines.add(edit.from + i);
      }
    }
    scheduleReparse();
  }

  linesEl.addEventListener('compositionstart', () => {
    composing = true;
  });

  linesEl.addEventListener('compositionend', () => {
    composing = false;
    afterInput();
  });

  linesEl.addEventListener('input', () => {
    if (composing) return;
    afterInput();
  });

  // 粘贴：只取纯文本并自己插入，避免浏览器带进 <div>/<span>/样式
  linesEl.addEventListener('paste', (event) => {
    const text = event.clipboardData?.getData('text/plain');
    if (typeof text !== 'string' || text === '') return;
    event.preventDefault();
    const caret = getCaret();
    if (caret === null) return;
    const row = lines[caret.line] ?? '';
    const parts = text.split('\n');
    if (parts.length === 1) {
      const nextRow = row.slice(0, caret.offset) + parts[0] + row.slice(caret.offset);
      lines[caret.line] = nextRow;
      history.push({
        from: caret.line,
        removed: [row],
        inserted: [nextRow],
        caretBefore: caret,
        caretAfter: { line: caret.line, ch: caret.offset + parts[0].length },
        kind: 'paste',
        time: Date.now(),
      });
      commit(false);
      selModel = null;
      repaintLine(caret.line);
      setCaret(caret.line, caret.offset + parts[0].length);
      return;
    }
    const head = row.slice(0, caret.offset) + parts[0];
    const tail = parts[parts.length - 1] + row.slice(caret.offset);
    const inserted = [head, ...parts.slice(1, -1), tail];
    spliceLines(caret.line, 1, inserted);
    history.push({
      from: caret.line,
      removed: [row],
      inserted,
      caretBefore: caret,
      caretAfter: { line: caret.line + parts.length - 1, ch: parts[parts.length - 1].length },
      kind: 'paste',
      time: Date.now(),
    });
    commit(true);
    selModel = null;
    setCaret(caret.line + parts.length - 1, parts[parts.length - 1].length);
  });

  // 滚动：只换窗口，零解析。横向滚动还要写补偿量，否则行号会被内容推走
  wrap.addEventListener('scroll', () => {
    wrap.style.setProperty('--gutter-x', `${wrap.scrollLeft}px`);
    render();
  });

  /** 把某文档行滚进视口（方向键跨窗、程序化定位用） */
  function scrollToLine(docLine) {
    const top = map.toVisual(docLine) * lineH;
    const view = viewH || wrap.clientHeight;
    if (wrap.scrollTop > top) wrap.scrollTop = Math.max(0, top - lineH * 2);
    else if (wrap.scrollTop + view < top + lineH) wrap.scrollTop = top - view + lineH * 3;
    render();
  }

  /** 该文档行当前是否已渲染在 DOM 里（跨窗选区判断用） */
  function isLineInWindow(docLine) {
    const visual = map.toVisual(docLine);
    return visual >= first && visual < last;
  }

  /** 变更后统一走：通知 + 重渲染 + 延迟重解析 */
  function commit(forceFull) {
    pendingChange = false;
    onChange(lines.join(eol));
    if (forceFull) {
      // 整窗重建后 DOM 已是最新，脏行标记没有意义，留着只会在 150ms 后重绘一遍
      dirtyLines.clear();
      render(true);
    }
    scheduleReparse();
  }

  /** 在光标处插入一对括号，光标落在中间 */
  function insertPair(caret, open, close) {
    const row = lines[caret.line] ?? '';
    const nextRow = row.slice(0, caret.offset) + open + close + row.slice(caret.offset);
    lines[caret.line] = nextRow;
    history.push({
      from: caret.line,
      removed: [row],
      inserted: [nextRow],
      caretBefore: caret,
      caretAfter: { line: caret.line, ch: caret.offset + 1 },
      kind: 'type',
      time: Date.now(),
    });
    commit(false);
    selModel = null;
    repaintLine(caret.line);
    setCaret(caret.line, caret.offset + 1);
  }

  /** 用一对符号包裹选区；单行与跨行都支持（跨行改首末两行，行数不变） */
  function wrapSelection(sel: Selection, open: string, close: string): void {
    const n = normalizeSelection(sel);
    const from = n.anchor.line;
    const to = n.head.line;
    const removed = lines.slice(from, to + 1);
    const next = [...removed];
    if (from === to) {
      const row = removed[0];
      next[0] =
        row.slice(0, n.anchor.ch) + open + row.slice(n.anchor.ch, n.head.ch) + close + row.slice(n.head.ch);
    } else {
      next[0] = removed[0].slice(0, n.anchor.ch) + open + removed[0].slice(n.anchor.ch);
      const last = removed.length - 1;
      next[last] = removed[last].slice(0, n.head.ch) + close + removed[last].slice(n.head.ch);
    }
    spliceLines(from, removed.length, next);
    // 包裹后选区仍圈住原内容：左端内移 1，右端（跨行时）不动
    const caretAfter =
      from === to
        ? { anchor: { line: from, ch: n.anchor.ch + 1 }, head: { line: to, ch: n.head.ch + 1 } }
        : { anchor: { line: from, ch: n.anchor.ch + 1 }, head: { line: to, ch: n.head.ch } };
    history.push({ from, removed, inserted: next, caretBefore: n, caretAfter, kind: 'wrap', time: Date.now() });
    commit(true);
    selModel = caretAfter;
    writeSelection(linesEl, caretAfter, lenOf);
  }

  // ── 撤销 / 重做 / 全选 / 剪贴板 ─────────────────────

  /** 应用事务：撤销写回 removed，重做写回 inserted */
  function applyTx(tx: Tx, direction: 'undo' | 'redo'): void {
    const back = direction === 'undo' ? tx.removed : tx.inserted;
    const take = direction === 'undo' ? tx.inserted.length : tx.removed.length;
    spliceLines(tx.from, take, back);
    // 撤销/重做跨多行，tokens 的索引已经全变，局部 splice 修不了；
    // 不在这里重解析的话，还原出来的行拿到的是一组空 token（颜色全丢，
    // 且 lineHtml 要靠兜底才不至于渲染成空白）。行操作路径同理（applyLineOp）。
    reparse();
    // 三种历史形状里只有 Pos（带 ch）能落到具体列；其余形状按原行为不落位
    const raw = direction === 'undo' ? tx.caretBefore : tx.caretAfter;
    const caret = raw !== null && raw !== undefined && 'ch' in raw ? (raw as Pos) : null;
    commit(true);
    selModel = null;
    if (caret !== null) {
      if (!isLineInWindow(caret.line)) scrollToLine(caret.line);
      setCaret(caret.line, Math.min(caret.ch, lenOf(caret.line)));
    }
  }

  function undo() {
    const tx = history.undo();
    if (tx !== null) applyTx(tx, 'undo');
  }

  function redo() {
    const tx = history.redo();
    if (tx !== null) applyTx(tx, 'redo');
  }

  /**
   * 当前选区：**模型优先**。
   * 虚拟化下 DOM 只承载可见的那一段，Ctrl+A 全选 44 行时 DOM 里只有二十来行；
   * 若 DOM 优先，Ctrl+/ 只会注释看得见的那些。selModel 在 mouseup/keyup/程序化
   * 设置时更新，且内容一变就置空，所以它不会过期。
   */
  function currentSelection() {
    return selModel ?? readSelection(linesEl, lenOf);
  }

  /**
   * 行操作统一入口：算差异区间 → 一个事务 → 全文重解析 → 重建 → 恢复选区。
   *
   * 行操作会改变行数与顺序，tokens 无法局部 splice（索引全变），只能 reparse。
   * 这类操作频率低（一次按键一次），重解析成本可接受。
   */
  function applyLineOp(result, kind) {
    if (result.lines === lines) return; // 边界不动：首行上移、末行下移
    const diff = diffRange(lines, result.lines);
    if (diff.removedCount === 0 && diff.insertedCount === 0) return;

    const sel = currentSelection();
    const removed = lines.slice(diff.start, diff.start + diff.removedCount);
    const inserted = result.lines.slice(diff.start, diff.start + diff.insertedCount);
    lines = result.lines;
    map.resize(lines.length);
    applyDocSize();
    reparse();

    // 移动/复制后行内容不变，列号可沿用；删除/插入后要 clamp
    const after = {
      anchor: { line: result.from, ch: Math.min(sel?.anchor.ch ?? 0, lenOf(result.from)) },
      head: { line: result.to, ch: Math.min(sel?.head.ch ?? 0, lenOf(result.to)) },
    };
    history.push({
      from: diff.start,
      removed,
      inserted,
      caretBefore: sel ?? { anchor: { line: diff.start, ch: 0 }, head: { line: diff.start, ch: 0 } },
      caretAfter: after,
      kind,
      time: Date.now(),
    });
    commit(true);
    selModel = null;
    // 多行块移动后两端可能不在同一视窗，writeSelection 会失败并退化成光标，
    // 下一次 Alt+↓ 就只动一行了。先把两端滚进视口再落选区。
    if (!isLineInWindow(after.anchor.line)) scrollToLine(after.anchor.line);
    if (!isLineInWindow(after.head.line)) scrollToLine(after.head.line);
    if (!writeSelection(linesEl, after, lenOf)) {
      setCaret(after.anchor.line, after.anchor.ch);
    }
  }

  function runLineOp(fn, kind) {
    const sel = currentSelection();
    if (sel === null) return;
    const n = normalizeSelection(sel);
    applyLineOp(fn(lines, n.anchor.line, n.head.line), kind);
  }

  /** direction > 0：在下方插入；< 0：在上方插入 */
  function insertLine(direction) {
    const sel = currentSelection();
    if (sel === null) return;
    const n = normalizeSelection(sel);
    const at = direction > 0 ? n.head.line + 1 : n.anchor.line;
    applyLineOp(insertLinesAt(lines, at, 1), 'insert');
  }

  /**
   * Ctrl+/ 注释切换。只有行注释的语言支持（css/html/markdown 无操作），
   * 详见 editor/comments.js 顶部说明。
   */
  function toggleComment() {
    const spec = specFor(lang);
    if (spec === null) return;
    const sel = currentSelection();
    if (sel === null) return;
    const n = normalizeSelection(sel);
    const result = toggleLineComments(lines, n.anchor.line, n.head.line, spec.line);
    if (result === null) return;
    applyLineOp(result, 'comment');
  }

  /** Ctrl+G：跳转到行号（面板输入，不用 window.prompt——原生对话框会卡住 WebView） */
  function doGoto(raw) {
    const n = Number.parseInt(String(raw).trim(), 10);
    if (!Number.isFinite(n)) return;
    findBar.close();
    const line = Math.max(0, Math.min(n - 1, lines.length - 1));
    scrollToLine(line);
    setCaret(line, 0);
    selModel = null;
    linesEl.focus();
  }

  /** 只重绘括号所在的两行（配对变化时比整窗重建便宜得多） */
  function repaintBracketLines(previous) {
    const touched = [previous?.open, previous?.close, bracketPair?.open, bracketPair?.close];
    for (const pos of touched) {
      if (pos === null || pos === undefined) continue;
      if (linesEl.querySelector(`.ce-line[data-i="${pos.line}"]`) !== null) repaintLine(pos.line);
    }
  }

  /** 光标行背景：只切 class，不重建行 */
  function paintCaretLine(next) {
    if (next === caretLine) return;
    const oldEl = caretLine >= 0 ? linesEl.querySelector(`.ce-line[data-i="${caretLine}"]`) : null;
    if (oldEl !== null) oldEl.classList.remove('caret-line');
    caretLine = next;
    const newEl = next >= 0 ? linesEl.querySelector(`.ce-line[data-i="${next}"]`) : null;
    if (newEl !== null) newEl.classList.add('caret-line');
  }

  /**
   * 光标移动后刷新括号高亮与当前行。
   * - selectionchange 在 render 重建时会连续触发，用 rAF 合并
   * - **输入中（dirtyLines 非空）跳过括号重绘**：repaintLine 会重建行 DOM，
   *   在用户还在打字时打断输入队列——那正是 P2 修过的吞字问题
   */
  let caretTick = 0;
  function scheduleCaretRefresh() {
    if (caretTick !== 0) return;
    caretTick = requestAnimationFrame(() => {
      // 复位必须放在 try 外面：回调里任何异常都会让 caretTick 停在非 0，
      // 之后所有 selctionchange 都被这里直接 return 掉，括号高亮静默永久失效
      caretTick = 0;
      try {
        const caret = getCaret();
        paintCaretLine(caret === null ? -1 : caret.line);
        const focused = caret !== null && linesEl.contains(document.activeElement);
        if (!focused || dirtyLines.size > 0) {
          if (!focused && bracketPair !== null) {
            const prev = bracketPair;
            bracketPair = null;
            repaintBracketLines(prev);
          }
          return;
        }
        const next = findBracketPair(lines, tokens, { line: caret.line, ch: caret.offset });
        const same =
          (next === null && bracketPair === null)
          || (next !== null
            && bracketPair !== null
            && next.open.line === bracketPair.open.line
            && next.open.ch === bracketPair.open.ch
            && next.close.line === bracketPair.close.line
            && next.close.ch === bracketPair.close.ch);
        if (same) return;
        const prev = bracketPair;
        bracketPair = next;
        repaintBracketLines(prev);
      } catch (error) {
        console.warn('[baton] 光标刷新失败', error);
      }
    });
  }

  document.addEventListener('selectionchange', scheduleCaretRefresh);

  // ── 折叠 ──────────────────────────────────────────────

  /**
   * 折叠变化后统一收尾。折叠会让被隐藏的行从 DOM 里消失，
   * 光标若停在其中必须移到可见行，否则 setCaret 找不到节点、光标乱跳。
   */
  function afterFoldChange(anchorDoc) {
    foldHeads = new Set(map.getFolds().map((f) => f.start));
    sizer.style.height = `${map.visualCount * lineH}px`;
    first = -1;
    last = -1;
    render(true);
    const doc = Math.max(0, Math.min(anchorDoc, lines.length - 1));
    scrollToLine(doc);
    setCaret(doc, lenOf(doc));
    selModel = null;
  }

  /** 折叠选区（至少跨 2 行）；起始行可见，其余隐藏 */
  function foldSelection() {
    const sel = currentSelection();
    if (sel === null) return;
    const n = normalizeSelection(sel);
    if (n.head.line <= n.anchor.line) return;
    const next = map.getFolds();
    next.push({ start: n.anchor.line, end: n.head.line });
    map.setFolds(next);
    afterFoldChange(n.anchor.line);
  }

  /** 展开光标所在的那个折叠 */
  function unfoldAtCaret() {
    const caret = getCaret();
    if (caret === null) return;
    const folds = map.getFolds();
    const target = folds.find((f) => caret.line >= f.start && caret.line <= f.end);
    if (target === undefined) return;
    map.setFolds(folds.filter((f) => f.start !== target.start));
    afterFoldChange(target.start);
  }

  /** 全部展开 */
  function unfoldAll() {
    if (map.getFolds().length === 0) return;
    map.setFolds([]);
    afterFoldChange(0);
  }

  /**
   * 若目标行藏在某个折叠里，先展开它。
   * 查找命中折叠内的行时必须这么做——否则那行不在 DOM，选区落不进去、
   * 看起来像「跳过去了但光标没动」。
   */
  function ensureVisible(docLine) {
    const folds = map.getFolds();
    const target = folds.find((f) => docLine > f.start && docLine <= f.end);
    if (target === undefined) return;
    map.setFolds(folds.filter((f) => f.start !== target.start));
    afterFoldChange(docLine);
  }

  /** 全选必须走模型：DOM 只有可视行，浏览器原生全选只能选到看得见的那部分 */
  function selectAll() {
    const end = Math.max(0, lines.length - 1);
    const sel = { anchor: { line: 0, ch: 0 }, head: { line: end, ch: lenOf(end) } };
    selModel = sel;
    writeSelection(linesEl, sel, lenOf); // 只落地可见部分，跨窗部分存在模型里
  }

  function selectedText() {
    const sel = selModel ?? readSelection(linesEl, lenOf);
    return sel === null ? '' : sliceSelection(lines, sel);
  }

  // ── 查找 / 替换 ──────────────────────────────────────

  /** 跳到第 index 个匹配（循环），并把选区落到它上面 */
  function gotoMatch(index, scroll = true) {
    const total = findResults.length;
    if (total === 0) {
      findIndex = -1;
      findBar.setCount(0, 0);
      return;
    }
    findIndex = ((index % total) + total) % total;
    const m = findResults[findIndex];
    const sel = { anchor: { line: m.line, ch: m.ch }, head: { line: m.line, ch: m.ch + m.len } };
    selModel = sel;
    // 跨窗或被折叠的命中必须先让它可见，否则 DOM 里没有那一行，writeSelection 会失败
    if (scroll) {
      ensureVisible(m.line);
      if (!isLineInWindow(m.line)) scrollToLine(m.line);
    }
    writeSelection(linesEl, sel, lenOf);
    findBar.setCount(findIndex + 1, total);
  }

  function runFind(query, options) {
    findQuery = query;
    findLines.clear();
    if (query === '') {
      findMatcher = null;
      findResults = [];
      findIndex = -1;
      findBar.setCount(0, 0);
      render(true);
      return;
    }
    findMatcher = buildMatcher(query, options);
    if (findMatcher === null) {
      findResults = [];
      findIndex = -1;
      findBar.warn('正则表达式不合法');
      findBar.setCount(0, 0);
      render(true);
      return;
    }
    findResults = findMatches(lines, findMatcher);
    for (const m of findResults) findLines.add(m.line);
    const caret = getCaret();
    findIndex = firstMatchAfter(findResults, caret === null ? { line: 0, ch: 0 } : { line: caret.line, ch: caret.offset });
    render(true); // 重绘以给命中行加背景
    gotoMatch(findIndex);
    findBar.setCount(findIndex < 0 ? 0 : findIndex + 1, findResults.length);
  }

  function stepMatch(direction) {
    if (findResults.length === 0) return;
    gotoMatch(findIndex + direction);
  }

  function openFind(mode) {
    findBar.open(mode);
    if (findQuery !== '') runFind(findQuery, findBar.options());
  }

  function closeFind() {
    findBar.close();
    findQuery = '';
    findMatcher = null;
    findResults = [];
    findIndex = -1;
    findLines.clear();
    render(true);
    linesEl.focus();
  }

  function replaceCurrent(text) {
    const m = findResults[findIndex];
    if (m === undefined) return;
    const row = lines[m.line] ?? '';
    const nextRow = replaceOneMatch(row, text, m.ch, m.len);
    lines[m.line] = nextRow;
    history.push({
      from: m.line,
      removed: [row],
      inserted: [nextRow],
      caretBefore: { line: m.line, ch: m.ch },
      caretAfter: { line: m.line, ch: m.ch + text.length },
      kind: 'replace',
      time: Date.now(),
    });
    commit(true);
    // 内容变了，命中位置全部失效：重扫一遍再停回原序号（相当于「替换并找下一个」）
    const keep = findIndex;
    runFind(findQuery, findBar.options());
    if (findResults.length > 0) gotoMatch(keep);
  }

  function replaceAll(text) {
    if (findMatcher === null) return;
    const before = lines.slice();
    const result = replaceAllMatches(lines, findMatcher, text);
    if (result.count === 0) return;

    // 只把「变动区间」入栈，不存全文快照
    let firstChanged = -1;
    let lastChanged = -1;
    for (let i = 0; i < before.length; i += 1) {
      if (before[i] !== result.lines[i]) {
        if (firstChanged < 0) firstChanged = i;
        lastChanged = i;
      }
    }
    lines = result.lines;
    map.resize(lines.length);
    applyDocSize();
    reparse();
    history.push({
      from: firstChanged,
      removed: before.slice(firstChanged, lastChanged + 1),
      inserted: result.lines.slice(firstChanged, lastChanged + 1),
      caretBefore: { line: firstChanged, ch: 0 },
      caretAfter: { line: firstChanged, ch: 0 },
      kind: 'replaceAll',
      time: Date.now(),
    });
    commit(true);
    runFind(findQuery, findBar.options());
  }

  // ── 格式化（P9）与命令面板（P10）────────────────────

  /**
   * 格式化：去尾空格 + 末行换行。安全边界在 editor/format.js 顶部说明。
   *
   * 先 `reparse()` 再取 tokens：输入后 150ms 才重解析，这段时间里的 tokens
   * 是旧的；用旧 token 判断「这行的行尾空格是否在字符串里」会漏判，
   * 一旦删错就是改数据。格式化是显式动作，一次全文解析（7000 行约 100ms）值得。
   */
  function formatDocument(formatOptions: { trimTrailing?: boolean; finalNewline?: boolean } = {}): { changed: boolean; report: FormatReport } {
    if (tokens !== null) reparse();
    const result = formatLines(lines, { tokens, ...formatOptions });
    if (!result.changed) {
      onStatus?.('格式：无需改动');
      return { changed: false, report: result.report };
    }

    const sel = currentSelection();
    const n = sel === null
      ? { anchor: { line: 0, ch: 0 }, head: { line: 0, ch: 0 } }
      : normalizeSelection(sel);
    // 走 applyLineOp：差异区间 + 一个撤销事务 + 区间重解析，与行操作同一条路
    applyLineOp({ lines: result.lines, from: n.anchor.line, to: n.head.line }, 'format');

    const parts: string[] = [];
    if (result.report.trimmedLines > 0) parts.push(`去尾空格 ${result.report.trimmedLines} 行`);
    if (result.report.removedBlankLines > 0) parts.push(`去尾部空行 ${result.report.removedBlankLines} 行`);
    if (result.report.finalNewlineAdded) parts.push('补末行换行');
    if (result.report.skippedLines.length > 0) {
      parts.push(`字符串内跳过 ${result.report.skippedLines.length} 行`);
    }
    onStatus?.(`格式：${parts.join('，')}`);
    return { changed: true, report: result.report };
  }

  /**
   * 命令面板。数据源是命令表本身，所以新注册的命令自动出现在面板里，
   * 不需要维护第二份清单。
   */
  const palette = createPalette({
    onRun: (id) => commands.execute(id),
    // 关掉面板一律把焦点还给编辑器：Esc 之后总得能继续打字
    onClose: () => linesEl.focus(),
  });

  function openPalette() {
    palette.open(commands.list({ when: 'editor' }));
  }

  const findBar = createFindBar({
    onQuery: (query, options) => runFind(query, options),
    onStep: (direction) => stepMatch(direction),
    onReplace: (text) => replaceCurrent(text),
    onReplaceAll: (text) => replaceAll(text),
    onGoto: (raw) => doGoto(raw),
    onClose: () => closeFind(),
  });

  const commands = createCommands()
    .register('undo', { title: '撤销', run: undo, when: 'editor' })
    .register('redo', { title: '重做', run: redo, when: 'editor' })
    .register('selectAll', { title: '全选', run: selectAll, when: 'editor' })
    .register('find', { title: '查找', run: () => openFind('find'), when: 'editor' })
    .register('replace', { title: '查找与替换', run: () => openFind('replace'), when: 'editor' })
    .register('nextMatch', { title: '下一个匹配', run: () => stepMatch(1), when: 'editor' })
    .register('prevMatch', { title: '上一个匹配', run: () => stepMatch(-1), when: 'editor' })
    .register('moveLineUp', { title: '上移行', run: () => runLineOp(moveLinesUp, 'move'), when: 'editor' })
    .register('moveLineDown', { title: '下移行', run: () => runLineOp(moveLinesDown, 'move'), when: 'editor' })
    .register('copyLineUp', { title: '向上复制行', run: () => runLineOp(copyLinesUp, 'copy'), when: 'editor' })
    .register('copyLineDown', { title: '向下复制行', run: () => runLineOp(copyLinesDown, 'copy'), when: 'editor' })
    .register('deleteLine', { title: '删除行', run: () => runLineOp(deleteLines, 'delete'), when: 'editor' })
    .register('insertLineBelow', { title: '在下方插入行', run: () => insertLine(1), when: 'editor' })
    .register('insertLineAbove', { title: '在上方插入行', run: () => insertLine(-1), when: 'editor' })
    .register('gotoLine', { title: '跳转到行号', run: () => findBar.open('goto'), when: 'editor' })
    .register('fold', { title: '折叠选区', run: foldSelection, when: 'editor' })
    .register('unfold', { title: '展开折叠', run: unfoldAtCaret, when: 'editor' })
    .register('unfoldAll', { title: '展开全部', run: unfoldAll, when: 'editor' })
    .register('toggleComment', { title: '切换行注释', run: toggleComment, when: 'editor' })
    .register('formatDocument', { title: '格式化文档（去尾空格 / 末行换行）', run: () => formatDocument(), when: 'editor' })
    // 面板自己不进面板：点了也只是再开一次，没有意义
    .register('palette', { title: '命令面板', run: openPalette, when: 'editor', hidden: true })
    .bind('Ctrl+Z', 'undo')
    .bind('Ctrl+Shift+Z', 'redo')
    .bind('Ctrl+Y', 'redo')
    .bind('Ctrl+A', 'selectAll')
    .bind('Ctrl+F', 'find')
    .bind('Ctrl+H', 'replace')
    .bind('F3', 'nextMatch')
    .bind('Shift+F3', 'prevMatch')
    .bind('Alt+ArrowUp', 'moveLineUp')
    .bind('Alt+ArrowDown', 'moveLineDown')
    .bind('Shift+Alt+ArrowUp', 'copyLineUp')
    .bind('Shift+Alt+ArrowDown', 'copyLineDown')
    .bind('Ctrl+Shift+K', 'deleteLine')
    .bind('Ctrl+Enter', 'insertLineBelow')
    .bind('Ctrl+Shift+Enter', 'insertLineAbove')
    .bind('Ctrl+G', 'gotoLine')
    // Ctrl+Shift+[ 的 event.key 实际是 '{'（Shift 改变了字符），所以绑 '{'
    .bind('Ctrl+Shift+{', 'fold')
    .bind('Ctrl+Shift+}', 'unfold')
    .bind('Ctrl+Shift+E', 'unfoldAll')
    .bind('Ctrl+/', 'toggleComment')
    .bind('Shift+Alt+F', 'formatDocument')
    .bind('Ctrl+Shift+P', 'palette');

  // 复制/剪切自己写剪贴板：跨窗时 DOM 选区只有一半内容，直接让浏览器复制会缺行
  linesEl.addEventListener('copy', (event) => {
    const text = selectedText();
    if (text === '') return;
    event.preventDefault();
    event.clipboardData?.setData('text/plain', text);
  });

  linesEl.addEventListener('cut', (event) => {
    const raw = selModel ?? readSelection(linesEl, lenOf);
    if (raw === null) return;
    const text = sliceSelection(lines, raw);
    if (text === '') return;
    event.preventDefault();
    event.clipboardData?.setData('text/plain', text);

    const sel = normalizeSelection(raw);
    const head = lines[sel.anchor.line] ?? '';
    const tail = lines[sel.head.line] ?? '';
    const merged = head.slice(0, sel.anchor.ch) + tail.slice(sel.head.ch);
    const removed = lines.slice(sel.anchor.line, sel.head.line + 1);
    spliceLines(sel.anchor.line, sel.head.line - sel.anchor.line + 1, [merged]);
    history.push({
      from: sel.anchor.line,
      removed,
      inserted: [merged],
      caretBefore: sel.anchor,
      caretAfter: sel.anchor,
      kind: 'cut',
      time: Date.now(),
    });
    commit(true);
    selModel = null;
    setCaret(sel.anchor.line, sel.anchor.ch);
  });

  // 选区快照只在用户操作结束时采集：render 重建后 DOM 只剩光标，
  // 在那里采集会把跨窗选区覆盖成 collapsed
  linesEl.addEventListener('mouseup', () => {
    const sel = readSelection(linesEl, lenOf);
    if (sel !== null) selModel = sel;
  });

  linesEl.addEventListener('keyup', () => {
    const sel = readSelection(linesEl, lenOf);
    if (sel !== null) selModel = sel;
  });

  linesEl.addEventListener('keydown', (event) => {
    if (event.isComposing) return;

    // 命令表优先：Ctrl+Z / Ctrl+A 等必须拦在浏览器默认行为之前
    if (commands.handle(event, { when: 'editor' })) {
      event.preventDefault();
      return;
    }

    // 括号/引号自动配对。只处理单字符输入，且不含 Ctrl/Alt 组合（避免抢快捷键）
    const close = PAIRS[event.key];
    if (close !== undefined && !event.ctrlKey && !event.altKey && !event.metaKey) {
      const sel = currentSelection();
      if (sel !== null && (sel.anchor.line !== sel.head.line || sel.anchor.ch !== sel.head.ch)) {
        event.preventDefault();
        wrapSelection(sel, event.key, close);
        return;
      }
      const caret = getCaret();
      if (caret === null) return;
      const row = lines[caret.line] ?? '';
      const nextChar = row[caret.offset];
      const isQuote = event.key === '"' || event.key === "'" || event.key === '`';
      // 引号后面紧跟词字符时不补（don't 里不该再多一个引号）
      if (isQuote && !shouldCloseQuote(nextChar)) return;
      event.preventDefault();
      if (nextChar === close) {
        // 下一个字符已经是闭合符：跳过它，不重复插入
        setCaret(caret.line, caret.offset + 1);
        return;
      }
      insertPair(caret, event.key, close);
      return;
    }

    // Enter：自己拆行。让浏览器处理会插入 <br>/<div>，破坏「一 div = 一行」的前提
    if (event.key === 'Enter') {
      event.preventDefault();
      const caret = getCaret();
      if (caret === null) return;
      const row = lines[caret.line] ?? '';
      const size = currentTabSize();
      // 行首回车时新行缩进取整行前导空白、原行保留空白——见 textops 里的注释
      const indent = indentForEnter(row, caret.offset, size);
      const leftRow = leftPartForEnter(row, caret.offset);
      const tail = row.slice(caret.offset);
      const nextLine = tail === '' ? indent : indent + tail;
      lines[caret.line] = leftRow;
      spliceLines(caret.line + 1, 0, [nextLine]);
      history.push({
        from: caret.line,
        removed: [row],
        inserted: [leftRow, nextLine],
        caretBefore: caret,
        caretAfter: { line: caret.line + 1, ch: indent.length },
        kind: 'split',
        time: Date.now(),
      });
      commit(true);
      selModel = null;
      setCaret(caret.line + 1, indent.length);
      return;
    }

    // Backspace 在行首：合并到上一行（浏览器会留下空 div，行号就错位了）
    if (event.key === 'Backspace') {
      const caret = getCaret();
      if (caret === null || caret.offset !== 0 || caret.line === 0) return;
      event.preventDefault();
      const prev = lines[caret.line - 1] ?? '';
      const cur = lines[caret.line] ?? '';
      lines[caret.line - 1] = prev + cur;
      spliceLines(caret.line, 1, []);
      history.push({
        from: caret.line - 1,
        removed: [prev, cur],
        inserted: [prev + cur],
        caretBefore: caret,
        caretAfter: { line: caret.line - 1, ch: prev.length },
        kind: 'merge',
        time: Date.now(),
      });
      commit(true);
      selModel = null;
      setCaret(caret.line - 1, prev.length);
      return;
    }

    // Delete 在行尾：与下一行合并
    if (event.key === 'Delete') {
      const caret = getCaret();
      if (caret === null) return;
      const row = lines[caret.line] ?? '';
      if (caret.offset !== row.length || caret.line >= lines.length - 1) return;
      event.preventDefault();
      const next = lines[caret.line + 1] ?? '';
      lines[caret.line] = row + next;
      spliceLines(caret.line + 1, 1, []);
      history.push({
        from: caret.line,
        removed: [row, next],
        inserted: [row + next],
        caretBefore: caret,
        caretAfter: { line: caret.line, ch: row.length },
        kind: 'merge',
        time: Date.now(),
      });
      commit(true);
      selModel = null;
      setCaret(caret.line, row.length);
      return;
    }

    // Tab / Shift+Tab：整块缩进与反缩进。Shift+Tab 必须自己接管，
    // 否则浏览器会把它当成「焦点移走」，光标直接跑出编辑器。
    if (event.key === 'Tab') {
      event.preventDefault();
      const sel = currentSelection();
      if (sel === null) return;
      const n = normalizeSelection(sel);
      const size = currentTabSize();
      const from = n.anchor.line;
      const to = n.head.line;

      const next = event.shiftKey
        ? outdentLines(lines, from, to, size)
        : indentLines(lines, from, to, size);
      let changed = false;
      for (let i = from; i <= to; i += 1) {
        if (next[i] !== lines[i]) {
          changed = true;
          break;
        }
      }
      if (!changed) return;

      const removed = lines.slice(from, to + 1);
      const inserted = next.slice(from, to + 1);
      spliceLines(from, inserted.length, inserted);
      // 选区跟着平移：首末行各按自己的增减量调整列号
      const anchorDelta = inserted[0].length - removed[0].length;
      const lastIndex = removed.length - 1;
      const headDelta = inserted[lastIndex].length - removed[lastIndex].length;
      const caretAfter = {
        anchor: { line: from, ch: Math.max(0, n.anchor.ch + anchorDelta) },
        head: { line: to, ch: Math.max(0, n.head.ch + headDelta) },
      };
      history.push({
        from,
        removed,
        inserted,
        caretBefore: n,
        caretAfter,
        kind: 'indent',
        time: Date.now(),
      });
      commit(true);
      if (!writeSelection(linesEl, caretAfter, lenOf)) {
        setCaret(caretAfter.anchor.line, caretAfter.anchor.ch);
      }
      selModel = null;
      return;
    }

    // 虚拟化只渲染可视行，方向键必须自己接管，否则跨不出视口。
    // 但 Shift+方向键是「扩展选区」，必须交回浏览器，否则选区会被吃掉。
    if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
    const step = event.key === 'ArrowUp' ? -1 : event.key === 'ArrowDown' ? 1 : 0;
    if (step === 0) return;
    const caret = getCaret();
    if (caret === null) return;
    const target = caret.line + step;
    if (target < 0 || target >= lines.length) return;
    event.preventDefault();
    const visual = map.toVisual(target);
    if (visual < first || visual >= last) scrollToLine(target);
    setCaret(target, Math.min(caret.offset, (lines[target] ?? '').length));
  });

  reparse();
  measure();
  render(true);

  // 窗口/侧栏尺寸变化时重新测量并重建（比监听 window.resize 更准）
  const observer = new ResizeObserver(() => {
    measure();
    render(true);
  });
  observer.observe(wrap);

  // 首次渲染发生在挂到 DOM 之前（读不到 CSS 变量），挂上后再测一次
  requestAnimationFrame(() => {
    measure();
    render(true);
  });

  return {
    el: wrap,
    /** 查找面板。必须由调用方挂到 wrap 的**父节点**上——放进滚动容器里会随内容滚走 */
    bar: findBar.el,
    /** 命令面板。挂载约束同 bar */
    palette: palette.el,
    openPalette,
    openFind,
    closeFind,
    getText: () => joinLines(lines, eol),
    setText: (next) => {
      // splitText 会把 \r 一并处理掉；留 \r 会触发「拆行」兜底，每键插空行
      const parsed = splitText(next);
      eol = parsed.eol;
      lines = parsed.lines;
      // 换文档必须清掉旧折叠：否则上一个文件的折叠区间会套到新文件上，
      // 表现是部分行莫名被隐藏、行号对不上
      map.setFolds([]);
      map.resize(lines.length);
      applyDocSize();
      pendingChange = false;
      // 换了文档，旧撤销栈全部失效（否则 Ctrl+Z 会把上一个文件的内容写进这个）
      history.clear();
      selModel = null;
      // 必须把待重绘行与定时器一起清掉：残留的 150ms 回调会在新文档上
      // repaintLine(旧行号) 并 onChange —— 新文件一打开就被标成「已修改」
      window.clearTimeout(reparseTimer);
      dirtyLines.clear();
      staleLines.clear();
      first = -1;
      last = -1;
      reparse();
      render(true);
    },
    focus: () => linesEl.focus(),

    // ── 选区（模型层真相）───────────────────────────────
    // 跨窗时 DOM 只承载可见部分，完整范围存在 selModel
    getSelection: () => selModel ?? readSelection(linesEl, lenOf),
    getSelectedText: selectedText,
    /** 程序化设置选区。跨窗时先滚到端点，再写 DOM；返回是否成功落地。 */
    setSelection: (sel) => {
      selModel = sel;
      if (!isLineInWindow(sel.anchor.line)) scrollToLine(sel.anchor.line);
      if (!isLineInWindow(sel.head.line)) scrollToLine(sel.head.line);
      return writeSelection(linesEl, sel, lenOf);
    },

    // ── 撤销 / 重做 / 全选（命令面板与测试用）──────────
    undo,
    redo,
    selectAll,
    canUndo: () => history.canUndo(),
    canRedo: () => history.canRedo(),
    /** 格式化（与 Shift+Alt+F 同一个入口），返回 { changed, report } */
    format: formatDocument,
    /** 面板里那一份命令清单，工具栏按钮与自检用 */
    listCommands: () => commands.list({ when: 'editor' }),
    runCommand: (id) => commands.execute(id),
    destroy: () => {
      window.clearTimeout(reparseTimer);
      window.cancelAnimationFrame(caretTick);
      document.removeEventListener('selectionchange', scheduleCaretRefresh);
      observer.disconnect();
      wrap.remove();
    },
    flush: () => {
      const { edits } = syncFromDom();
      if (edits.length > 0) onChange(lines.join(eol));
    },
  };
}
