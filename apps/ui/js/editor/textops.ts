/**
 * 文本操作：缩进、反缩进、自动缩进、括号配对。纯函数，可 Node 断言。
 *
 * 缩进一律用**空格**（不用 \t）：渲染层 `tab-size` 只影响已有 \t 的显示，
 * 而按 Tab 键插入的是 N 个空格——这样行宽与光标列号一一对应，反缩进的
 * 「删到上一个 tab 停位」才好算。
 */

/** 前导空白（空格或 \t） */
export function leadingWhitespace(line) {
  const match = /^[ \t]*/.exec(line);
  return match === null ? '' : match[0];
}

/** 整块缩进：每行前加 N 个空格；空行跳过（不留尾随空白） */
export function indentLines(lines, from, to, size) {
  const pad = ' '.repeat(size);
  const out = [...lines];
  for (let i = from; i <= to; i += 1) {
    const row = lines[i] ?? '';
    if (row.trim() === '') continue;
    out[i] = pad + row;
  }
  return out;
}

/**
 * 整块反缩进：每行删到「上一个 tab 停位」，最多删 size 个。
 * 例：size=2，前导 3 空格 → 删 1 剩 2（落在停位）；前导 4 → 删 2 剩 2。
 * 只删一个 \t 字符时按 1 个处理，避免把制表符切成空格。
 */
export function outdentLines(lines, from, to, size) {
  const out = [...lines];
  for (let i = from; i <= to; i += 1) {
    const row = lines[i] ?? '';
    if (row.trim() === '') continue;
    const lead = leadingWhitespace(row);
    if (lead === '') continue;
    let remove;
    if (lead.startsWith('\t')) remove = 1;
    else if (lead.length % size === 0) remove = Math.min(size, lead.length);
    else remove = lead.length % size;
    out[i] = row.slice(remove);
  }
  return out;
}

/**
 * 回车后新行该有的缩进：沿用上一行前导空白；若该行以开括号或冒号结尾，
 * 再加一层。`beforeCaret` 传光标左侧的内容，避免把右侧的 `)` 当成结尾。
 */
export function autoIndentFor(beforeCaret, size) {
  const lead = leadingWhitespace(beforeCaret);
  const body = beforeCaret.slice(lead.length).trimEnd();
  if (body === '') return lead;
  return /[{[(:]$/.test(body) ? lead + ' '.repeat(size) : lead;
}

/**
 * 回车后新行的缩进。
 * 光标在行首时不能用「光标左侧内容」判断（那是空串，会让新行丢缩进），
 * 要取整行的前导空白——这是 VSCode 的行为，也是实测踩到的坑。
 */
export function indentForEnter(line, offset, size) {
  if (offset === 0) return leadingWhitespace(line);
  return autoIndentFor(line.slice(0, offset), size);
}

/**
 * 回车后原行保留的内容。
 * 光标在行首（head 全空白）时不能把原行清成空串，要留下前导空白，
 * 否则 `  if (x)` 行首回车会把缩进吃掉。
 */
export function leftPartForEnter(line, offset) {
  const head = line.slice(0, offset);
  return head.trim() === '' ? leadingWhitespace(line) : head;
}

/**
 * 两个行数组的差异区间。所有行操作（移动/复制/删除/替换全部）都靠它生成
 * 撤销事务——统一用「一段连续区间」表示，applyTx 才能用同一个 splice 还原。
 */
export function diffRange(before, after) {
  const min = Math.min(before.length, after.length);
  let start = 0;
  while (start < min && before[start] === after[start]) start += 1;
  if (start === min && before.length === after.length) {
    return { start, removedCount: 0, insertedCount: 0 };
  }
  let endBefore = before.length - 1;
  let endAfter = after.length - 1;
  while (endBefore >= start && endAfter >= start && before[endBefore] === after[endAfter]) {
    endBefore -= 1;
    endAfter -= 1;
  }
  return {
    start,
    removedCount: Math.max(0, endBefore - start + 1),
    insertedCount: Math.max(0, endAfter - start + 1),
  };
}

/**
 * 行块上移一行。首行不动。
 * @returns {{lines: string[], from: number, to: number}} from/to 是移动后的选区
 */
export function moveLinesUp(lines, from, to) {
  if (from <= 0) return { lines, from, to };
  const out = [...lines];
  const block = out.splice(from, to - from + 1);
  out.splice(from - 1, 0, ...block);
  return { lines: out, from: from - 1, to: to - 1 };
}

/** 行块下移一行。末行不动。 */
export function moveLinesDown(lines, from, to) {
  if (to >= lines.length - 1) return { lines, from, to };
  const out = [...lines];
  const block = out.splice(from, to - from + 1);
  out.splice(from + 1, 0, ...block);
  return { lines: out, from: from + 1, to: to + 1 };
}

/** 复制行块到上方，选区落在**副本**上（VSCode 行为：光标跟着新复制的那份） */
export function copyLinesUp(lines, from, to) {
  const block = lines.slice(from, to + 1);
  const out = [...lines.slice(0, from), ...block, ...lines.slice(from)];
  return { lines: out, from, to: from + block.length - 1 };
}

/** 复制行块到下方，选区落在副本上 */
export function copyLinesDown(lines, from, to) {
  const block = lines.slice(from, to + 1);
  const out = [...lines.slice(0, to + 1), ...block, ...lines.slice(to + 1)];
  return { lines: out, from: to + 1, to: to + block.length };
}

/** 删除行块；全删光时留一个空行（否则模型里没有任何行，光标无处可落） */
export function deleteLines(lines, from, to) {
  const out = [...lines];
  out.splice(from, to - from + 1);
  if (out.length === 0) out.push('');
  const caret = Math.min(from, out.length - 1);
  return { lines: out, from: caret, to: caret };
}

/** 在 index 处插入若干空行，返回插入后的光标行 */
export function insertLinesAt(lines, index, count = 1) {
  const out = [...lines];
  out.splice(index, 0, ...Array.from({ length: count }, () => ''));
  return { lines: out, from: index, to: index };
}

/** 配对表：只对括号与引号做自动闭合（引号另有「下一个不是词字符」的限制） */export const PAIRS = Object.freeze({
  '(': ')',
  '[': ']',
  '{': '}',
  '"': '"',
  "'": "'",
  '`': '`',
});

/** 引号是否该自动闭合：后面紧跟词字符时不补（避免在 `don't` 里插第二个引号） */
export function shouldCloseQuote(nextChar) {
  return nextChar === undefined || nextChar === '' || !/[\w]/.test(nextChar);
}
