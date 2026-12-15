/**
 * 文档模型：位置换算与选区切片。纯函数，不碰 DOM，可直接在 Node 里断言。
 *
 * 为什么单独一层：编辑器的一切功能（撤销、查找、折叠、行操作）都以
 * 「行号 + 行内偏移」表达位置。若这层混进 DOM 访问，就只能靠点界面验证。
 *
 * 位置统一用 `{ line, ch }`：line 是 0 起文档行号，ch 是 UTF-16 码元偏移
 * （与 String.prototype.slice 一致，中文/emoji 不会错位）。
 */

/**
 * 文本 → 模型。必须按 \r?\n 切：留 \r 会让渲染后的 textContent 与模型不等，
 * 误触发「拆行」兜底，表现为每敲一键多一个空行。
 */
export function splitText(text) {
  const eol = text.includes('\r\n') ? '\r\n' : '\n';
  return { eol, lines: text.split(/\r?\n/) };
}

/** 模型 → 文本。必须按记忆的 eol 拼回，否则保存会把 CRLF 改成 LF（git 全量 diff）。 */
export function joinLines(lines, eol) {
  return lines.join(eol);
}

export function comparePos(a, b) {
  if (a.line !== b.line) return a.line < b.line ? -1 : 1;
  if (a.ch !== b.ch) return a.ch < b.ch ? -1 : 1;
  return 0;
}

/** 折叠选区时 anchor 可能在后（反向选择），切片前必须归一化。 */
export function normalizeSelection(sel) {
  return comparePos(sel.anchor, sel.head) <= 0
    ? { anchor: sel.anchor, head: sel.head }
    : { anchor: sel.head, head: sel.anchor };
}

export function isCollapsed(sel) {
  return comparePos(sel.anchor, sel.head) === 0;
}

export function clampPos(lines, pos) {
  const lastLine = Math.max(0, lines.length - 1);
  const line = Math.max(0, Math.min(pos.line, lastLine));
  const ch = Math.max(0, Math.min(pos.ch, (lines[line] ?? '').length));
  return { line, ch };
}

/** 位置 → 全文偏移（行间按 1 个 \n 计）。查找、滚动定位、diff 都用它做线性比较。 */
export function offsetOf(lines, pos) {
  const p = clampPos(lines, pos);
  let offset = 0;
  for (let i = 0; i < p.line; i += 1) offset += (lines[i] ?? '').length + 1;
  return offset + p.ch;
}

/** 全文偏移 → 位置。与 offsetOf 互为逆运算，用于剪贴板与查找结果回映射。 */
export function posOf(lines, offset) {
  let rest = Math.max(0, offset);
  for (let i = 0; i < lines.length; i += 1) {
    const len = (lines[i] ?? '').length;
    if (rest <= len) return { line: i, ch: rest };
    rest -= len + 1;
  }
  const last = Math.max(0, lines.length - 1);
  return { line: last, ch: (lines[last] ?? '').length };
}

/**
 * 取选区内文本。跨行用 \n 连接（模型内不含 \r；粘贴时由目标应用决定换行）。
 * 这是「虚拟化下复制」的唯一正确来源：DOM 里只有可视行，直接读 DOM 会拿到半截。
 */
export function sliceSelection(lines, sel) {
  const n = normalizeSelection(sel);
  const first = lines[n.anchor.line] ?? '';
  if (n.anchor.line === n.head.line) return first.slice(n.anchor.ch, n.head.ch);
  const out = [first.slice(n.anchor.ch)];
  for (let i = n.anchor.line + 1; i < n.head.line; i += 1) out.push(lines[i] ?? '');
  out.push((lines[n.head.line] ?? '').slice(0, n.head.ch));
  return out.join('\n');
}

/** 删选区：返回新的行数组与删除后的光标位置。纯函数，撤销栈直接存 removed。 */
export function removeSelection(lines, sel) {
  const n = normalizeSelection(sel);
  const head = lines[n.anchor.line] ?? '';
  const tail = lines[n.head.line] ?? '';
  const merged = head.slice(0, n.anchor.ch) + tail.slice(n.head.ch);
  const next = [...lines];
  next.splice(n.anchor.line, n.head.line - n.anchor.line + 1, merged);
  return { lines: next, caret: { line: n.anchor.line, ch: n.anchor.ch }, removed: sliceSelection(lines, sel) };
}
