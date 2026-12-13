/**
 * 选区桥：DOM Selection ↔ 模型双端选区。
 *
 * 两个世界的差别必须在这里吸收掉：
 *
 * 1. **方向**：DOM Range 只有已排序的 start/end，方向藏在 `selection.anchorNode`
 *    里。模型的 `{anchor, head}` 必须保留方向——反向选区的复制/删除结果一样，
 *    但「扩展选区」与「选中词高亮」依赖 anchor 不动。
 * 2. **可见性**：虚拟化下 DOM 只有约 44 行。跨 5000 行的选区**无法**在 DOM 里
 *    表达，只能存在模型里；`write` 时若两端不在窗口内，返回 false，由调用方
 *    先滚动定位再写。
 * 3. **空行占位符**：空行渲染成 `&nbsp;`（\u00a0），直接按 textContent 长度
 *    会算出 ch = 1。必须剔除占位符再 clamp 到真实行长度。
 */

const NBSP = '\u00a0';

/** 行元素里的字符偏移 → DOM 文本节点落点。偏到行尾时退回最后一个文本节点。 */
function domPointOf(lineEl, ch) {
  const walker = document.createTreeWalker(lineEl, NodeFilter.SHOW_TEXT);
  let acc = 0;
  /** @type {Node | null} */
  let node = walker.nextNode();
  while (node !== null) {
    // walker 只走 SHOW_TEXT，但 TS 的 nextNode() 返回宽类型 Node，这里收窄到 Text 才能取 length
    const text = /** @type {Text} */ (node);
    const len = text.length;
    if (acc + len >= ch) return { node: text, offset: Math.max(0, Math.min(ch - acc, len)) };
    acc += len;
    node = walker.nextNode();
  }
  // 空行只有一个 \u00a0 文本节点；ch 已被 clamp 到 0，落到该节点起点
  const fallback = lineEl.firstChild;
  if (fallback !== null && fallback.nodeType === Node.TEXT_NODE) {
    return { node: fallback, offset: 0 };
  }
  return { node: lineEl, offset: 0 };
}

/** DOM 落点 → 行内 ch。用 Range 文本长度度量，不用几何量（几何量受换行/缩放影响）。 */
function chOf(node, offset) {
  const el = node.nodeType === Node.TEXT_NODE ? node.parentElement : node;
  if (el === null || el === undefined) return null;

  // 跨行选区（如 Shift+↓ 或 Ctrl+A）的容器可能是 .ce-lines 本身，
  // 此时 offset 是「子节点索引」而不是字符偏移，必须单独换算。
  // 不处理这里的话，Tab 整块缩进会拿到 null 选区而什么都不做。
  if (el.classList?.contains('ce-lines') === true) {
    const kids = el.children;
    if (kids.length === 0) return null;
    if (offset >= kids.length) {
      const lastEl = kids[kids.length - 1];
      return { line: Number(lastEl.dataset.i), ch: lastEl.textContent.replaceAll(NBSP, '').length };
    }
    const child = kids[offset];
    if (child.classList?.contains('ce-line') !== true) return null;
    return { line: Number(child.dataset.i), ch: 0 };
  }

  const lineEl = el.closest?.('.ce-line');
  if (lineEl === null || lineEl === undefined) return null;
  const index = Number(lineEl.dataset.i);
  if (!Number.isFinite(index)) return null;
  const probe = document.createRange();
  probe.selectNodeContents(lineEl);
  try {
    probe.setEnd(node, offset);
  } catch {
    return { line: index, ch: 0 };
  }
  // 剔除空行占位符，否则空行的 ch 恒为 1
  return { line: index, ch: probe.toString().replaceAll(NBSP, '').length };
}

/**
 * 读当前 DOM 选区。
 * @param {HTMLElement} root  contenteditable 容器（.ce-lines）
 * @param {(line:number)=>number} lengthOf  该文档行的真实长度，用于 clamp
 */
export function readSelection(root, lengthOf) {
  void root;
  const sel = window.getSelection();
  if (sel === null || sel.rangeCount === 0) return null;
  const range = sel.getRangeAt(0);
  const start = chOf(range.startContainer, range.startOffset);
  const end = chOf(range.endContainer, range.endOffset);
  if (start === null || end === null) return null;

  // 方向判定：anchor 与 range.start 重合即正向
  const forward =
    sel.anchorNode === range.startContainer && sel.anchorOffset === range.startOffset;
  const clamp = (p) => ({ line: p.line, ch: Math.min(p.ch, lengthOf(p.line)) });
  const a = clamp(start);
  const b = clamp(end);
  return forward ? { anchor: a, head: b } : { anchor: b, head: a };
}

/**
 * 把模型选区写到 DOM。
 * @returns {boolean} 两端都在窗口内才可能为 true；跨窗返回 false，由调用方先滚动
 */
export function writeSelection(root, sel, lengthOf) {
  const anchorEl = root.querySelector(`.ce-line[data-i="${sel.anchor.line}"]`);
  const headEl = root.querySelector(`.ce-line[data-i="${sel.head.line}"]`);
  if (anchorEl === null || headEl === null) return false;

  const a = domPointOf(anchorEl, Math.min(sel.anchor.ch, lengthOf(sel.anchor.line)));
  const b = domPointOf(headEl, Math.min(sel.head.ch, lengthOf(sel.head.line)));
  const selection = window.getSelection();
  if (selection === null) return false;
  // setBaseAndExtent 保留方向，removeAllRanges + addRange 会把反向选区翻转
  selection.setBaseAndExtent(a.node, a.offset, b.node, b.offset);
  return true;
}

/** 该行是否已渲染在 DOM 里（判断跨窗用） */
export function isLineRendered(root, line) {
  return root.querySelector(`.ce-line[data-i="${line}"]`) !== null;
}
