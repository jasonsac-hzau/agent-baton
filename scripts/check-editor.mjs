#!/usr/bin/env node
/**
 * 编辑器纯逻辑检查。只测不碰 DOM 的层：model.js 与 linemap.js。
 *
 * 为什么放在 scripts 而不是 test：tsconfig 只 include src/test 的 .ts，
 * 前端是原生 ESM .js，与 TypeScript 测试链分开跑。这里用 node:assert 兜底。
 */
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  comparePos, joinLines, normalizeSelection, offsetOf, posOf,
  removeSelection, sliceSelection, splitText,
} from '../apps/ui/dist/editor/model.js';
import { createLineMap } from '../apps/ui/dist/editor/linemap.js';
import { createHistory } from '../apps/ui/dist/editor/history.js';
import { createCommands } from '../apps/ui/dist/editor/commands.js';
import {
  autoIndentFor, copyLinesDown, copyLinesUp, deleteLines, diffRange, indentForEnter,
  indentLines, insertLinesAt, leadingWhitespace, leftPartForEnter, moveLinesDown, moveLinesUp,
  outdentLines, PAIRS, shouldCloseQuote,
} from '../apps/ui/dist/editor/textops.js';
import {
  buildMatcher, findMatches, firstMatchAfter, replaceAllMatches, replaceOneMatch,
} from '../apps/ui/dist/editor/search.js';
import { composeSpans, tokensFromPlain } from '../apps/ui/dist/editor/spans.js';
import { findBracketPair } from '../apps/ui/dist/editor/brackets.js';
import { specFor, toggleLineComments, UNSUPPORTED } from '../apps/ui/dist/editor/comments.js';
import {
  formatLines, isTrailingProtected, normalizeFinalNewline, trailingWhitespaceStart, trimTrailingWhitespace,
} from '../apps/ui/dist/editor/format.js';
import { displayCombo } from '../apps/ui/dist/editor/commands.js';
import { filterCommands } from '../apps/ui/dist/editor/palette.js';
import { langOf } from '../apps/ui/dist/highlight.js';

let passed = 0;
let total = 0;
function check(name, fn) {
  total += 1;
  try {
    fn();
    passed += 1;
  } catch (error) {
    console.error(`✗ ${name}\n  ${error.message}`);
    process.exitCode = 1;
  }
}

// ── splitText / joinLines ─────────────────────────────
check('CRLF：模型不含 \\r 且字节还原', () => {
  const src = 'const a = 1;\r\nconst b = 2;\r\n';
  const { eol, lines } = splitText(src);
  assert.equal(eol, '\r\n');
  assert.equal(lines.some((l) => l.includes('\r')), false);
  assert.equal(joinLines(lines, eol), src);
});

check('LF：不引入 \\r', () => {
  const src = 'a\nb\n';
  const { eol, lines } = splitText(src);
  assert.equal(eol, '\n');
  assert.equal(joinLines(lines, eol), src);
});

check('空文件 → 单行空串', () => {
  const { lines } = splitText('');
  assert.deepEqual(lines, ['']);
});

// ── 位置比较与方向 ────────────────────────────────────
check('comparePos 跨行优先', () => {
  assert.equal(comparePos({ line: 1, ch: 9 }, { line: 2, ch: 0 }), -1);
  assert.equal(comparePos({ line: 2, ch: 0 }, { line: 2, ch: 1 }), -1);
  assert.equal(comparePos({ line: 2, ch: 1 }, { line: 2, ch: 1 }), 0);
  assert.equal(comparePos({ line: 3, ch: 0 }, { line: 2, ch: 99 }), 1);
});

check('normalizeSelection 保留方向信息', () => {
  const reversed = { anchor: { line: 5, ch: 3 }, head: { line: 1, ch: 2 } };
  const n = normalizeSelection(reversed);
  assert.deepEqual(n.anchor, { line: 1, ch: 2 });
  assert.deepEqual(n.head, { line: 5, ch: 3 });
  // 原始对象不被改写
  assert.equal(reversed.anchor.line, 5);
});

// ── 偏移互逆 ──────────────────────────────────────────
check('offsetOf / posOf 互逆', () => {
  const { lines } = splitText('abc\nde\nfghij');
  const positions = [
    { line: 0, ch: 0 }, { line: 0, ch: 3 }, { line: 1, ch: 0 },
    { line: 1, ch: 2 }, { line: 2, ch: 5 },
  ];
  for (const p of positions) {
    assert.deepEqual(posOf(lines, offsetOf(lines, p)), p);
  }
});

check('posOf 越界落到末尾', () => {
  const { lines } = splitText('ab\ncd');
  assert.deepEqual(posOf(lines, 9999), { line: 1, ch: 2 });
  assert.deepEqual(posOf(lines, 0), { line: 0, ch: 0 });
});

// ── 选区切片 ──────────────────────────────────────────
check('跨行切片含中间整行', () => {
  const { lines } = splitText('aaa\nbbb\nccc\nddd');
  const sel = { anchor: { line: 0, ch: 1 }, head: { line: 2, ch: 2 } };
  assert.equal(sliceSelection(lines, sel), 'aa\nbbb\ncc');
});

check('反向选区切片与正向一致', () => {
  const { lines } = splitText('aaa\nbbb');
  const forward = { anchor: { line: 0, ch: 1 }, head: { line: 1, ch: 1 } };
  const backward = { anchor: { line: 1, ch: 1 }, head: { line: 0, ch: 1 } };
  assert.equal(sliceSelection(lines, backward), sliceSelection(lines, forward));
});

check('同行切片', () => {
  const { lines } = splitText('hello');
  assert.equal(sliceSelection(lines, { anchor: { line: 0, ch: 1 }, head: { line: 0, ch: 3 } }), 'el');
});

// ── 删选区 ────────────────────────────────────────────
check('removeSelection 合并首尾行', () => {
  const { lines } = splitText('aaa\nbbb\nccc');
  const sel = { anchor: { line: 0, ch: 1 }, head: { line: 2, ch: 1 } };
  const r = removeSelection(lines, sel);
  // 首行留 'a'，末行留 'cc'，中间行整行删除 → 'acc'
  assert.deepEqual(r.lines, ['acc']);
  assert.deepEqual(r.caret, { line: 0, ch: 1 });
  assert.equal(r.removed, 'aa\nbbb\nc');
});

check('removeSelection 不改动原数组', () => {
  const { lines } = splitText('abc\ndef');
  const before = [...lines];
  removeSelection(lines, { anchor: { line: 0, ch: 0 }, head: { line: 1, ch: 0 } });
  assert.deepEqual(lines, before);
});

// ── 行映射 ────────────────────────────────────────────
check('linemap 恒等映射', () => {
  const map = createLineMap(5);
  assert.equal(map.visualCount, 5);
  for (let i = 0; i < 5; i += 1) {
    assert.equal(map.toVisual(i), i);
    assert.equal(map.toDoc(i), i);
  }
  assert.equal(map.isIdentity(), true);
  map.resize(3);
  assert.equal(map.visualCount, 3);
});

// ── 撤销栈 ────────────────────────────────────────────
function tx(kind, from, before, after, time) {
  return {
    from, removed: [before], inserted: [after], kind, time,
    caretBefore: { line: from, ch: 0 }, caretAfter: { line: from, ch: after.length },
  };
}

check('push 后 undo 返回该事务，再 undo 返回 null', () => {
  const h = createHistory();
  h.push(tx('type', 0, 'a', 'ab', 1000));
  assert.equal(h.canUndo(), true);
  assert.equal(h.undo().inserted[0], 'ab');
  assert.equal(h.canUndo(), false);
  assert.equal(h.undo(), null);
});

check('同 kind 同 from 且间隔 < 400ms → 合并为一步', () => {
  const h = createHistory();
  let text = '';
  // 模拟逐字输入 10 次，每次间隔 50ms
  for (let i = 0; i < 10; i += 1) {
    const before = text;
    text += 'x';
    h.push(tx('type', 3, before, text, 1000 + i * 50));
  }
  assert.equal(h.depth(), 1, '应合并成 1 步');
  const one = h.undo();
  assert.equal(one.removed[0], '', '撤销应回到最初的空串');
  assert.equal(one.inserted[0], 'xxxxxxxxxx');
});

check('间隔超过 mergeWindow → 不合并', () => {
  const h = createHistory();
  h.push(tx('type', 0, '', 'a', 1000));
  h.push(tx('type', 0, 'a', 'ab', 1500)); // 500ms > 400ms
  assert.equal(h.depth(), 2);
});

check('不同 kind 不合并', () => {
  const h = createHistory();
  h.push(tx('type', 0, '', 'a', 1000));
  h.push(tx('indent', 0, 'a', '  a', 1050));
  assert.equal(h.depth(), 2);
});

check('不同行不合并', () => {
  const h = createHistory();
  h.push(tx('type', 0, '', 'a', 1000));
  h.push(tx('type', 1, '', 'b', 1050));
  assert.equal(h.depth(), 2);
});

check('undo 后 push 新编辑 → redo 失效', () => {
  const h = createHistory();
  h.push(tx('type', 0, '', 'a', 1000));
  h.undo();
  h.push(tx('type', 0, '', 'b', 2000));
  assert.equal(h.canRedo(), false);
  assert.equal(h.redo(), null);
});

check('redo 重放被撤销的事务', () => {
  const h = createHistory();
  h.push(tx('type', 0, 'a', 'ab', 1000));
  h.undo();
  const again = h.redo();
  assert.equal(again.inserted[0], 'ab');
});

check('超过上限丢弃最旧事务', () => {
  const h = createHistory({ limit: 200 });
  for (let i = 0; i < 205; i += 1) {
    // kind 用不同值避免被合并
    h.push(tx(`k${i}`, 0, `old${i}`, `new${i}`, 1000 + i * 1000));
  }
  assert.equal(h.depth(), 200);
});

check('多行事务结构正确', () => {
  const h = createHistory();
  h.push({
    from: 2, removed: ['row2'], inserted: ['head', 'tail'],
    caretBefore: { line: 2, ch: 3 }, caretAfter: { line: 3, ch: 0 },
    kind: 'split', time: 1000,
  });
  assert.deepEqual(h.undo().removed, ['row2']);
});

// ── 命令表 ────────────────────────────────────────────
function key(k, { ctrl = false, shift = false, alt = false } = {}) {
  return { key: k, ctrlKey: ctrl, shiftKey: shift, altKey: alt, metaKey: false };
}

check('Ctrl+Z 命中并执行', () => {
  let hit = 0;
  const c = createCommands().register('undo', { run: () => { hit += 1; }, when: 'editor' });
  c.bind('Ctrl+Z', 'undo');
  assert.equal(c.handle(key('z', { ctrl: true }), { when: 'editor' }), true);
  assert.equal(hit, 1);
});

check('缺 Ctrl 不命中（普通 z 要留给输入）', () => {
  let hit = 0;
  const c = createCommands().register('undo', { run: () => { hit += 1; } });
  c.bind('Ctrl+Z', 'undo');
  assert.equal(c.handle(key('z'), { when: 'editor' }), false);
  assert.equal(hit, 0);
});

check('多一个 Shift 不命中（Ctrl+Z 与 Ctrl+Shift+Z 不许串）', () => {
  const c = createCommands()
    .register('undo', { run: () => {} })
    .register('redo', { run: () => {} })
    .bind('Ctrl+Z', 'undo')
    .bind('Ctrl+Shift+Z', 'redo');
  let ran = '';
  c.register('undo', { run: () => { ran = 'undo'; } });
  c.register('redo', { run: () => { ran = 'redo'; } });
  assert.equal(c.handle(key('z', { ctrl: true, shift: true }), { when: 'editor' }), true);
  assert.equal(ran, 'redo');
});

check('when 不匹配时不执行', () => {
  let hit = 0;
  const c = createCommands().register('undo', { run: () => { hit += 1; }, when: 'editor' });
  c.bind('Ctrl+Z', 'undo');
  assert.equal(c.handle(key('z', { ctrl: true }), { when: 'findOpen' }), false);
  assert.equal(hit, 0);
});

// ── 缩进与配对 ────────────────────────────────────────
check('leadingWhitespace 只取前导空格/tab', () => {
  assert.equal(leadingWhitespace('    foo'), '    ');
  assert.equal(leadingWhitespace('\t\tbar'), '\t\t');
  assert.equal(leadingWhitespace('no-indent'), '');
  assert.equal(leadingWhitespace(''), '');
});

check('indentLines 每行加 N 空格，空行跳过', () => {
  const lines = ['foo', '', '  bar'];
  const out = indentLines(lines, 0, 2, 2);
  assert.deepEqual(out, ['  foo', '', '    bar']);
  // 空行不加尾随空白，否则保存后 git diff 脏
  assert.equal(out[1], '');
});

check('indentLines 不改原数组', () => {
  const lines = ['foo'];
  indentLines(lines, 0, 0, 2);
  assert.deepEqual(lines, ['foo']);
});

check('outdentLines 删到上一个 tab 停位', () => {
  const lines = ['    a', '   b', '  c', ' d', 'e'];
  const out = outdentLines(lines, 0, 4, 2);
  // 4→2；3→2（删 1）；2→0（删 2）；1→0（删 1）；0 不变
  assert.deepEqual(out, ['  a', '  b', 'c', 'd', 'e']);
});

check('outdentLines 遇到 \\t 只删一个字符', () => {
  const out = outdentLines(['\tfoo'], 0, 0, 2);
  assert.deepEqual(out, ['foo']);
});

check('outdentLines 空行不动', () => {
  const out = outdentLines(['   ', '  x'], 0, 1, 2);
  assert.deepEqual(out, ['   ', 'x']);
});

check('autoIndentFor 沿用前导空白', () => {
  assert.equal(autoIndentFor('  const a = 1;', 2), '  ');
  assert.equal(autoIndentFor('', 2), '');
});

check('autoIndentFor 开括号/冒号后加一层', () => {
  assert.equal(autoIndentFor('  if (x) {', 2), '    ');
  assert.equal(autoIndentFor('  arr = [', 2), '    ');
  assert.equal(autoIndentFor('  key:', 2), '    ');
});

check('autoIndentFor 闭合符不加层', () => {
  assert.equal(autoIndentFor('  }', 2), '  ');
  assert.equal(autoIndentFor('  );', 2), '  ');
});

check('autoIndentFor 只看到光标左侧内容', () => {
  // 光标在 `(` 之后、`)` 之前，不应因右侧的 `)` 判为闭合
  assert.equal(autoIndentFor('  fn(', 2), '    ');
});

check('indentForEnter 行首回车用整行缩进（不是空串）', () => {
  // 实测踩过：光标在行首按 Enter，新行丢了缩进、原行还被清空
  assert.equal(indentForEnter('  if (x) {', 0, 2), '  ');
  assert.equal(indentForEnter('    const a = 1;', 0, 2), '    ');
  assert.equal(indentForEnter('no-indent', 0, 2), '');
});

check('indentForEnter 行尾回车按左侧内容判断', () => {
  assert.equal(indentForEnter('  if (x) {', 10, 2), '    ');
  assert.equal(indentForEnter('  const a = 1;', 14, 2), '  ');
});

check('indentForEnter 行中间回车：左侧以括号结尾要加层', () => {
  assert.equal(indentForEnter('  fn(a, b)', 5, 2), '    '); // '  fn(' 结尾是 (
  assert.equal(indentForEnter('  fn(a, b)', 4, 2), '  ');   // '  fn' 普通行
});

check('leftPartForEnter 行首回车保留前导空白', () => {
  assert.equal(leftPartForEnter('  if (x)', 0), '  ');
  assert.equal(leftPartForEnter('  if (x)', 9), '  if (x)');
  assert.equal(leftPartForEnter('no-indent', 0), '');
});

check('配对表', () => {
  assert.equal(PAIRS['('], ')');
  assert.equal(PAIRS['{'], '}');
  assert.equal(PAIRS['['], ']');
  assert.equal(PAIRS['"'], '"');
  assert.equal(PAIRS[')'], undefined);
});

check('引号闭合条件：后面是词字符就不补', () => {
  assert.equal(shouldCloseQuote(undefined), true); // 行尾
  assert.equal(shouldCloseQuote(' '), true);
  assert.equal(shouldCloseQuote(')'), true);
  assert.equal(shouldCloseQuote('a'), false); // don't → 不补
});

// ── 查找匹配 ──────────────────────────────────────────
check('普通查询里的正则特殊字符会被转义', () => {
  const m = buildMatcher('a.b', {});
  const hits = findMatches(['a.b axb'], m);
  assert.equal(hits.length, 1, '只看 a.b，不该命中 axb');
  assert.deepEqual(hits[0], { line: 0, ch: 0, len: 3 });
});

check('大小写开关', () => {
  assert.equal(findMatches(['Abc abc'], buildMatcher('abc', {})).length, 2);
  assert.equal(findMatches(['Abc abc'], buildMatcher('abc', { caseSensitive: true })).length, 1);
});

check('全词匹配', () => {
  const lines = ['foo foobar foo'];
  assert.equal(findMatches(lines, buildMatcher('foo', {})).length, 3);
  assert.equal(findMatches(lines, buildMatcher('foo', { wholeWord: true })).length, 2);
});

check('正则模式', () => {
  const hits = findMatches(['a1 b22 c333'], buildMatcher('\\d+', { regex: true }));
  assert.equal(hits.length, 3);
  assert.equal(hits[2].len, 3);
});

check('非法正则返回 null 而不抛', () => {
  assert.equal(buildMatcher('([', { regex: true }), null);
  assert.equal(buildMatcher('', {}), null);
});

check('空查询返回 null', () => {
  assert.equal(buildMatcher('', {}), null);
});

check('空匹配（a*）不死循环', () => {
  const hits = findMatches(['bbb'], buildMatcher('a*', { regex: true }));
  assert.deepEqual(hits, []);
});

check('结果上限生效', () => {
  const lines = Array.from({ length: 30 }, () => 'x x x x');
  const hits = findMatches(lines, buildMatcher('x', {}), 50);
  assert.equal(hits.length, 50);
});

check('firstMatchAfter 从光标之后开始，找不到就回绕', () => {
  const matches = [
    { line: 0, ch: 2, len: 1 },
    { line: 5, ch: 0, len: 1 },
    { line: 9, ch: 3, len: 1 },
  ];
  assert.equal(firstMatchAfter(matches, { line: 0, ch: 0 }), 0);
  assert.equal(firstMatchAfter(matches, { line: 0, ch: 3 }), 1);
  assert.equal(firstMatchAfter(matches, { line: 7, ch: 0 }), 2);
  assert.equal(firstMatchAfter(matches, { line: 20, ch: 0 }), 0, '越过末尾要回绕');
  assert.equal(firstMatchAfter([], { line: 0, ch: 0 }), -1);
});

check('replaceAllMatches 计数并替换', () => {
  const r = replaceAllMatches(['foo bar foo', 'baz foo'], buildMatcher('foo', {}), 'X');
  assert.equal(r.count, 3);
  assert.deepEqual(r.lines, ['X bar X', 'baz X']);
});

check('replaceAllMatches 支持 $1 捕获组', () => {
  const r = replaceAllMatches(['a1 b22'], buildMatcher('([a-z])(\\d+)', { regex: true }), '$2$1');
  assert.deepEqual(r.lines, ['1a 22b']);
});

check('replaceAllMatches 无匹配时原样返回', () => {
  const r = replaceAllMatches(['abc'], buildMatcher('zzz', {}), 'X');
  assert.equal(r.count, 0);
  assert.deepEqual(r.lines, ['abc']);
});

check('replaceOneMatch 按坐标只换一处', () => {
  assert.equal(replaceOneMatch('foo foo', 'X', 4, 3), 'foo X');
  assert.equal(replaceOneMatch('foo foo', 'X', 0, 3), 'X foo');
});

// ── 行操作 ────────────────────────────────────────────
check('diffRange 中间单行替换', () => {
  assert.deepEqual(diffRange(['a', 'b', 'c'], ['a', 'x', 'c']), {
    start: 1, removedCount: 1, insertedCount: 1,
  });
});

check('diffRange 纯插入', () => {
  assert.deepEqual(diffRange(['a', 'b'], ['a', 'b', 'c']), {
    start: 2, removedCount: 0, insertedCount: 1,
  });
});

check('diffRange 纯删除', () => {
  assert.deepEqual(diffRange(['a', 'b', 'c'], ['a', 'c']), {
    start: 1, removedCount: 1, insertedCount: 0,
  });
});

check('diffRange 无变化', () => {
  const r = diffRange(['a', 'b'], ['a', 'b']);
  assert.equal(r.removedCount, 0);
  assert.equal(r.insertedCount, 0);
});

check('diffRange 首行插入（撤销要能还原到最前）', () => {
  assert.deepEqual(diffRange(['a', 'b'], ['x', 'a', 'b']), {
    start: 0, removedCount: 0, insertedCount: 1,
  });
});

check('moveLinesUp 单行上移', () => {
  const r = moveLinesUp(['a', 'b', 'c'], 1, 1);
  assert.deepEqual(r.lines, ['b', 'a', 'c']);
  assert.equal(r.from, 0);
  assert.equal(r.to, 0);
});

check('moveLinesUp 首行不动（返回同一引用）', () => {
  const lines = ['a', 'b'];
  const r = moveLinesUp(lines, 0, 0);
  assert.equal(r.lines, lines);
});

check('moveLinesUp 整块上移保持块内顺序', () => {
  const r = moveLinesUp(['a', 'b', 'c', 'd'], 1, 2);
  assert.deepEqual(r.lines, ['b', 'c', 'a', 'd']);
  assert.equal(r.from, 0);
  assert.equal(r.to, 1);
});

check('moveLinesDown 末行不动', () => {
  const lines = ['a', 'b'];
  assert.equal(moveLinesDown(lines, 1, 1).lines, lines);
});

check('moveLinesDown 块下移', () => {
  const r = moveLinesDown(['a', 'b', 'c'], 0, 1);
  assert.deepEqual(r.lines, ['c', 'a', 'b']);
  assert.equal(r.from, 1);
  assert.equal(r.to, 2);
});

check('copyLinesUp 选区落在副本上', () => {
  const r = copyLinesUp(['a', 'b', 'c'], 1, 1);
  assert.deepEqual(r.lines, ['a', 'b', 'b', 'c']);
  assert.equal(r.from, 1);
  assert.equal(r.to, 1);
});

check('copyLinesDown 选区落在副本上', () => {
  const r = copyLinesDown(['a', 'b', 'c'], 1, 1);
  assert.deepEqual(r.lines, ['a', 'b', 'b', 'c']);
  assert.equal(r.from, 2);
  assert.equal(r.to, 2);
});

check('deleteLines 删多行', () => {
  const r = deleteLines(['a', 'b', 'c', 'd'], 1, 2);
  assert.deepEqual(r.lines, ['a', 'd']);
  assert.equal(r.from, 1);
});

check('deleteLines 删光时留一个空行', () => {
  const r = deleteLines(['a'], 0, 0);
  assert.deepEqual(r.lines, ['']);
  assert.equal(r.from, 0);
});

check('insertLinesAt 插入空行', () => {
  const r = insertLinesAt(['a', 'b'], 1, 2);
  assert.deepEqual(r.lines, ['a', '', '', 'b']);
  assert.equal(r.from, 1);
  assert.equal(r.to, 1);
});

check('行操作不改原数组', () => {
  const lines = ['a', 'b', 'c'];
  moveLinesUp(lines, 1, 1);
  copyLinesDown(lines, 0, 0);
  deleteLines(lines, 0, 0);
  assert.deepEqual(lines, ['a', 'b', 'c']);
});

// ── 折叠映射（P6） ────────────────────────────────────
check('无折叠时映射恒等', () => {
  const map = createLineMap(6);
  assert.equal(map.isIdentity(), true);
  for (let i = 0; i < 6; i += 1) {
    assert.equal(map.toVisual(i), i);
    assert.equal(map.toDoc(i), i);
  }
});

check('一个折叠隐藏区间内的行', () => {
  const map = createLineMap(6);
  map.setFolds([{ start: 2, end: 4 }]);
  // 可见：0,1,2,5 → 4 个视觉行
  assert.equal(map.visualCount, 4);
  assert.equal(map.isIdentity(), false);
  assert.equal(map.toVisual(0), 0);
  assert.equal(map.toVisual(2), 2);
  assert.equal(map.toVisual(3), 2, '折叠内的行指向折叠起始行');
  assert.equal(map.toVisual(4), 2);
  assert.equal(map.toVisual(5), 3);
  assert.equal(map.toDoc(2), 2);
  assert.equal(map.toDoc(3), 5);
});

check('折叠区间合并重叠', () => {
  const map = createLineMap(10);
  map.setFolds([{ start: 1, end: 3 }, { start: 2, end: 5 }]);
  assert.deepEqual(map.getFolds(), [{ start: 1, end: 5 }]);
});

check('起点相同也合并', () => {
  const map = createLineMap(10);
  map.setFolds([{ start: 2, end: 3 }, { start: 2, end: 6 }]);
  assert.deepEqual(map.getFolds(), [{ start: 2, end: 6 }]);
});

check('乱序输入会排序', () => {
  const map = createLineMap(10);
  map.setFolds([{ start: 6, end: 8 }, { start: 1, end: 2 }]);
  assert.deepEqual(map.getFolds(), [{ start: 1, end: 2 }, { start: 6, end: 8 }]);
});

check('无效区间被丢弃（end <= start）', () => {
  const map = createLineMap(10);
  map.setFolds([{ start: 3, end: 3 }, { start: 5, end: 2 }]);
  assert.deepEqual(map.getFolds(), []);
  assert.equal(map.isIdentity(), true);
});

check('越界折叠被裁到行范围内', () => {
  const map = createLineMap(5);
  map.setFolds([{ start: 0, end: 999 }]);
  assert.deepEqual(map.getFolds(), [{ start: 0, end: 4 }]);
  assert.equal(map.visualCount, 1);
});

check('resize 后越界折叠被裁掉', () => {
  const map = createLineMap(6);
  map.setFolds([{ start: 3, end: 5 }]);
  assert.equal(map.visualCount, 4);
  map.resize(4);
  // 只剩 {3,5} → end 被裁到 3 → end <= start → 丢弃
  assert.deepEqual(map.getFolds(), []);
  assert.equal(map.visualCount, 4);
});

check('空文档不崩', () => {
  const map = createLineMap(0);
  assert.equal(map.visualCount, 0);
  assert.equal(map.toDoc(0), 0);
  assert.equal(map.toVisual(0), 0);
});

check('越界视觉行与文档行都被 clamp', () => {
  const map = createLineMap(5);
  assert.equal(map.toVisual(99), 4);
  assert.equal(map.toVisual(-3), 0);
  assert.equal(map.toDoc(99), 4);
  assert.equal(map.toDoc(-3), 0);
});

check('hiddenBefore 给出被隐藏的行数', () => {
  const map = createLineMap(6);
  map.setFolds([{ start: 1, end: 3 }]);
  assert.equal(map.hiddenBefore(0), 0);
  // 折叠 {1,3}：行 1 可见，2/3 隐藏；到行 4 之前共隐藏 2 行
  assert.equal(map.hiddenBefore(4), 2);
  assert.equal(map.toVisual(4), 2);
});

// ── 装饰合成（P7） ────────────────────────────────────
check('无装饰时原样返回', () => {
  const spans = composeSpans(tokensFromPlain('abc'), []);
  assert.deepEqual(spans, [{ text: 'abc', cls: null, deco: null }]);
});

check('装饰切成三段', () => {
  const spans = composeSpans(tokensFromPlain('abcde'), [{ ch: 1, len: 2, cls: 'hit' }]);
  assert.deepEqual(spans, [
    { text: 'a', cls: null, deco: null },
    { text: 'bc', cls: null, deco: 'hit' },
    { text: 'de', cls: null, deco: null },
  ]);
});

check('装饰跨 token 边界时按 token 拆开', () => {
  const tokens = [
    { text: '"a', cls: 'string' },
    { text: '(', cls: 'punctuation' },
    { text: 'b"', cls: 'string' },
  ];
  const spans = composeSpans(tokens, [{ ch: 2, len: 3, cls: 'hit' }]);
  // ch 2 是 '('，ch 3..4 是 'b"'
  assert.deepEqual(spans, [
    { text: '"a', cls: 'string', deco: null },
    { text: '(', cls: 'punctuation', deco: 'hit' },
    { text: 'b"', cls: 'string', deco: 'hit' },
  ]);
});

check('多个装饰各自生效', () => {
  const spans = composeSpans(tokensFromPlain('abcdef'), [
    { ch: 0, len: 1, cls: 'a' },
    { ch: 3, len: 2, cls: 'b' },
  ]);
  const marked = spans.filter((s) => s.deco !== null).map((s) => `${s.text}:${s.deco}`);
  assert.deepEqual(marked, ['a:a', 'de:b']);
});

check('重叠装饰被截断取先者', () => {
  const spans = composeSpans(tokensFromPlain('abcdef'), [
    { ch: 0, len: 3, cls: 'first' },
    { ch: 1, len: 4, cls: 'second' },
  ]);
  const marked = spans.filter((s) => s.deco !== null);
  assert.equal(marked.length, 1, '重叠部分不应出现两个 class');
  assert.equal(marked[0].deco, 'first');
  assert.equal(marked[0].text, 'abc');
});

check('非法装饰被丢弃', () => {
  const spans = composeSpans(tokensFromPlain('abc'), [
    { ch: -1, len: 1, cls: 'x' },
    { ch: 1, len: 0, cls: 'y' },
    null,
  ]);
  assert.deepEqual(spans, [{ text: 'abc', cls: null, deco: null }]);
});

check('空行与空 token 不产生 span', () => {
  assert.deepEqual(composeSpans(tokensFromPlain(''), []), []);
  assert.deepEqual(composeSpans([], []), []);
});

check('装饰越过行尾不会丢字符', () => {
  const spans = composeSpans(tokensFromPlain('ab'), [{ ch: 1, len: 99, cls: 'hit' }]);
  assert.equal(spans.map((s) => s.text).join(''), 'ab');
  assert.deepEqual(spans.map((s) => s.deco), [null, 'hit']);
});

// ── 括号配对（P7） ────────────────────────────────────
const plainTokens = (lines) => lines.map((line) => tokensFromPlain(line));

check('光标在左括号后，配对到右括号', () => {
  const lines = ['f(a)'];
  const pair = findBracketPair(lines, plainTokens(lines), { line: 0, ch: 2 });
  assert.deepEqual(pair, { open: { line: 0, ch: 1 }, close: { line: 0, ch: 3 } });
});

check('光标在右括号前，反向配对', () => {
  const lines = ['f(a)'];
  const pair = findBracketPair(lines, plainTokens(lines), { line: 0, ch: 3 });
  assert.deepEqual(pair, { open: { line: 0, ch: 1 }, close: { line: 0, ch: 3 } });
});

check('嵌套括号取内层', () => {
  const lines = ['((a))'];
  const pair = findBracketPair(lines, plainTokens(lines), { line: 0, ch: 2 });
  assert.deepEqual(pair, { open: { line: 0, ch: 1 }, close: { line: 0, ch: 3 } });
});

check('未闭合返回 null', () => {
  const lines = ['f(a'];
  assert.equal(findBracketPair(lines, plainTokens(lines), { line: 0, ch: 2 }), null);
});

check('跨行配对', () => {
  const lines = ['{', '  a', '}'];
  const pair = findBracketPair(lines, plainTokens(lines), { line: 0, ch: 1 });
  assert.deepEqual(pair, { open: { line: 0, ch: 0 }, close: { line: 2, ch: 0 } });
});

check('字符串里的括号不参与配对', () => {
  const lines = ['"(" + (a)'];
  const tokens = [[
    { text: '"("', cls: 'string' },
    { text: ' + ', cls: null },
    { text: '(', cls: 'punctuation' },
    { text: 'a', cls: null },
    { text: ')', cls: 'punctuation' },
  ]];
  // 光标在 ch=2（字符串里的 '(' 之后）→ 不应配到 ch=9 的 ')'
  assert.equal(findBracketPair(lines, tokens, { line: 0, ch: 3 }), null);
  // 光标在 ch=7（真正的 '(' 之后）→ 正常配对
  assert.deepEqual(findBracketPair(lines, tokens, { line: 0, ch: 7 }), {
    open: { line: 0, ch: 6 }, close: { line: 0, ch: 8 },
  });
});

check('预算耗尽时放弃而不是死循环', () => {
  const lines = ['(' + 'a'.repeat(40000)];
  assert.equal(findBracketPair(lines, plainTokens(lines), { line: 0, ch: 1 }, 100), null);
});

check('光标不在括号旁返回 null', () => {
  const lines = ['abc'];
  assert.equal(findBracketPair(lines, plainTokens(lines), { line: 0, ch: 2 }), null);
});

// ── 注释切换（P8） ────────────────────────────────────
check('按语言取注释符', () => {
  assert.equal(specFor('javascript').line, '//');
  assert.equal(specFor('typescript').line, '//');
  assert.equal(specFor('python').line, '#');
  assert.equal(specFor('sql').line, '--');
  assert.equal(specFor('css'), null, '只有块注释的语言先不支持');
  assert.equal(specFor('markdown'), null);
  assert.equal(specFor(null), null);
});

check('整块加行注释', () => {
  const r = toggleLineComments(['a', 'b'], 0, 1, '//');
  assert.equal(r.action, 'add');
  assert.deepEqual(r.lines, ['// a', '// b']);
});

check('整块去行注释', () => {
  const r = toggleLineComments(['// a', '// b'], 0, 1, '//');
  assert.equal(r.action, 'remove');
  assert.deepEqual(r.lines, ['a', 'b']);
});

check('部分已注释时统一加（不是去）', () => {
  const r = toggleLineComments(['// a', 'b'], 0, 1, '//');
  assert.equal(r.action, 'add');
  // 第一行已是注释 → 再加一层变成 '// // a'（与 VSCode 一致）
  assert.deepEqual(r.lines, ['// // a', '// b']);
});

check('空行跳过', () => {
  const r = toggleLineComments(['a', '', '  ', 'b'], 0, 3, '//');
  assert.deepEqual(r.lines, ['// a', '', '  ', '// b']);
});

check('缩进保留，注释符插在缩进之后', () => {
  const r = toggleLineComments(['  if (x) {', '    y();'], 0, 1, '//');
  assert.deepEqual(r.lines, ['  // if (x) {', '    // y();']);
});

check('去注释时只吃掉自己加的那个空格', () => {
  const r = toggleLineComments(['  //   keep', '// x'], 0, 1, '//');
  assert.equal(r.action, 'remove');
  assert.deepEqual(r.lines, ['    keep', 'x']);
});

check('python 用 #', () => {
  const r = toggleLineComments(['x = 1'], 0, 0, '#');
  assert.deepEqual(r.lines, ['# x = 1']);
});

check('REM 后面必须有空白才算注释（REMOVE 不是注释）', () => {
  const r = toggleLineComments(['REMOVE', 'REM ok'], 0, 1, 'REM');
  assert.equal(r.action, 'add', 'REMOVE 不算已注释 → 整体加');
  assert.deepEqual(r.lines, ['REM REMOVE', 'REM REM ok']);
});

check('选区全为空行返回 null', () => {
  assert.equal(toggleLineComments(['', '  '], 0, 1, '//'), null);
});

check('不修改原数组', () => {
  const lines = ['a'];
  toggleLineComments(lines, 0, 0, '//');
  assert.deepEqual(lines, ['a']);
});

check('返回的 from/to 保持原选区范围', () => {
  const r = toggleLineComments(['a', 'b', 'c'], 1, 2, '//');
  assert.equal(r.from, 1);
  assert.equal(r.to, 2);
});

// 注释符表与高亮的语言表是两份数据，必然漂移：这里用真实的 langOf 反向校验，
// 新增语言时若忘了配注释符，这条会失败（`.ps1` 就曾因为写成 ps1 而静默失效）
check('每个可识别语言的注释符都已配置或明确声明不支持', () => {
  const samples = [
    'a.js', 'a.mjs', 'a.jsx', 'a.ts', 'a.tsx', 'a.json', 'a.jsonc', 'a.yaml', 'a.toml', 'a.ini',
    'a.html', 'a.xml', 'a.css', 'a.scss', 'a.sass', 'a.less',
    'a.py', 'a.go', 'a.rs', 'a.java', 'a.kt', 'a.cs', 'a.php', 'a.rb', 'a.lua', 'a.dart', 'a.swift',
    'a.c', 'a.h', 'a.cpp', 'a.sh', 'a.bat', 'a.ps1', 'a.sql', 'a.md', 'a.http', 'a.graphql',
    'Dockerfile', 'makefile',
  ];
  const missing = [];
  for (const name of samples) {
    const lang = langOf(name);
    if (lang === null) continue;
    if (specFor(lang) !== null) continue;
    if (UNSUPPORTED.includes(lang)) continue;
    missing.push(`${name} → ${lang}`);
  }
  assert.deepEqual(missing, [], `这些语言既没注释符也没声明不支持: ${missing.join(', ')}`);
});

// ── 格式化：去尾空格 ──────────────────────────────────
check('trailingWhitespaceStart 定位与无空白', () => {  assert.equal(trailingWhitespaceStart('abc  '), 3);
  assert.equal(trailingWhitespaceStart('abc\t\t'), 3);
  assert.equal(trailingWhitespaceStart('abc'), -1);
  assert.equal(trailingWhitespaceStart('   '), 0);
  assert.equal(trailingWhitespaceStart(''), -1);
});

check('去尾空格：空格与制表符都删，行数与内容不变', () => {
  const r = trimTrailingWhitespace(['a  ', 'b\t', 'c']);
  assert.deepEqual(r.lines, ['a', 'b', 'c']);
  assert.equal(r.changed, true);
  assert.equal(r.trimmed, 2);
  assert.deepEqual(r.skipped, []);
});

check('去尾空格：没有尾空白时 changed=false 且不改动数组', () => {
  const r = trimTrailingWhitespace(['a', 'b']);
  assert.equal(r.changed, false);
  assert.equal(r.trimmed, 0);
  assert.deepEqual(r.lines, ['a', 'b']);
});

check('去尾空格：全空白行变成空串', () => {
  const r = trimTrailingWhitespace(['   ', '\t']);
  assert.deepEqual(r.lines, ['', '']);
  assert.equal(r.trimmed, 2);
});

check('去尾空格：字符串 token 内的行尾空白不动', () => {
  const lines = ['const s = "a  '];
  const tokens = [[{ text: 'const s = "a  ', cls: 'string' }]];
  const r = trimTrailingWhitespace(lines, tokens);
  assert.deepEqual(r.lines, lines);
  assert.equal(r.changed, false);
  assert.deepEqual(r.skipped, [0]);
});

check('去尾空格：template-string 与 regex 同样受保护', () => {
  const tpl = [[{ text: '`line   ', cls: 'template-string' }]];
  assert.deepEqual(trimTrailingWhitespace(['`line   '], tpl).skipped, [0]);
  const re = [[{ text: '/a  ', cls: 'regex' }]];
  assert.deepEqual(trimTrailingWhitespace(['/a  '], re).skipped, [0]);
});

check('去尾空格：字符串 token 结束于空白之前时不保护', () => {
  const lines = ['"abc"  '];
  const tokens = [[{ text: '"abc"', cls: 'string' }, { text: '  ', cls: null }]];
  const r = trimTrailingWhitespace(lines, tokens);
  assert.deepEqual(r.lines, ['"abc"']);
  assert.equal(r.trimmed, 1);
});

check('去尾空格：注释里的尾空白照删（注释不是内容）', () => {
  const lines = ['// x   '];
  const tokens = [[{ text: '// x   ', cls: 'comment' }]];
  assert.deepEqual(trimTrailingWhitespace(lines, tokens).lines, ['// x']);
});

check('去尾空格：纯文本（tokens=null）全部按普通行处理', () => {
  assert.deepEqual(trimTrailingWhitespace(['a  ', 'b  '], null).lines, ['a', 'b']);
});

check('去尾空格：tokens 比行数短时不崩', () => {
  const lines = ['a  ', 'b  '];
  const tokens = [[{ text: 'a  ', cls: 'string' }]];
  const r = trimTrailingWhitespace(lines, tokens);
  assert.deepEqual(r.lines, ['a  ', 'b']);
  assert.deepEqual(r.skipped, [0]);
});

check('isTrailingProtected 边界：token 起点在空白之后', () => {
  // 空白从 3 起，受保护的 token 从 4 起 → 不覆盖空白起点，不保护
  const tokens = [{ text: 'abc ', cls: null }, { text: ' ', cls: 'string' }];
  assert.equal(isTrailingProtected(tokens, 3), false);
  assert.equal(isTrailingProtected(null, 0), false);
});

// ── 格式化：末行换行 ──────────────────────────────────
check('末行换行：缺换行时补一个', () => {
  const r = normalizeFinalNewline(['a']);
  assert.deepEqual(r.lines, ['a', '']);
  assert.equal(r.added, true);
  assert.equal(r.changed, true);
});

check('末行换行：已以换行结尾时不动', () => {
  const lines = ['a', ''];
  const r = normalizeFinalNewline(lines);
  assert.deepEqual(r.lines, lines);
  assert.equal(r.changed, false);
});

check('末行换行：多余尾部空行压成一个', () => {
  const r = normalizeFinalNewline(['a', '', '', '']);
  assert.deepEqual(r.lines, ['a', '']);
  assert.equal(r.removedBlankLines, 2);
  assert.equal(r.changed, true);
});

check('末行换行：空文件保持 0 字节语义', () => {
  const r = normalizeFinalNewline(['']);
  assert.deepEqual(r.lines, ['']);
  assert.equal(r.changed, false);
});

check('末行换行：全是空行的文件收敛为单空行', () => {
  const r = normalizeFinalNewline(['', '', '', '']);
  assert.deepEqual(r.lines, ['']);
  assert.equal(r.changed, true);
});

// ── 格式化：组合 ──────────────────────────────────────
check('formatLines：去尾空格 + 末行换行，报告可读', () => {
  const src = splitText('a  \n\n\n').lines; // ['a  ', '', '', '']：尾部两个空行
  const r = formatLines(src);
  assert.deepEqual(r.lines, ['a', '']);
  assert.equal(r.changed, true);
  assert.equal(r.report.trimmedLines, 1);
  assert.equal(r.report.removedBlankLines, 2);
  assert.equal(r.report.finalNewlineAdded, false);
});

check('formatLines：干净文件返回 changed=false', () => {
  const src = splitText('a\nb\n').lines;
  const r = formatLines(src);
  assert.equal(r.changed, false);
  assert.deepEqual(r.lines, ['a', 'b', '']);
  assert.equal(r.report.trimmedLines, 0);
});

check('formatLines：可分别关闭两步', () => {
  const onlyTrim = formatLines(['a  '], { finalNewline: false });
  assert.deepEqual(onlyTrim.lines, ['a']);
  const onlyEol = formatLines(['a  '], { trimTrailing: false });
  assert.deepEqual(onlyEol.lines, ['a  ', '']);
});

// ── 命令表 ────────────────────────────────────────────
check('displayCombo 输出人可读键位', () => {
  assert.equal(displayCombo('Ctrl+Shift+Z'), 'Ctrl+Shift+Z');
  assert.equal(displayCombo('Alt+ArrowUp'), 'Alt+↑');
  assert.equal(displayCombo('Shift+Alt+F'), 'Shift+Alt+F');
  assert.equal(displayCombo('F3'), 'F3');
  assert.equal(displayCombo('Ctrl+/'), 'Ctrl+/');
});

check('list() 排除 hidden，并带上键位', () => {
  const c = createCommands()
    .register('a', { title: '甲命令', run: () => {}, when: 'editor' })
    .register('b', { title: '乙命令', run: () => {}, when: 'editor', hidden: true })
    .bind('Ctrl+F', 'a');
  const list = c.list({ when: 'editor' });
  assert.deepEqual(list.map((x) => x.id), ['a']);
  assert.deepEqual(list[0], { id: 'a', title: '甲命令', keys: ['Ctrl+F'] });
});

check('list() 按 when 过滤，无 when 的命令始终在列', () => {
  const c = createCommands()
    .register('a', { title: '甲', run: () => {}, when: 'editor' })
    .register('b', { title: '乙', run: () => {} });
  assert.deepEqual(c.list({ when: 'editor' }).map((x) => x.id), ['a', 'b']);
  assert.deepEqual(c.list({ when: 'other' }).map((x) => x.id), ['b']);
  assert.deepEqual(c.list().map((x) => x.id), ['a', 'b']);
});

check('execute() 无视 when（面板里点得动）', () => {
  let hits = 0;
  const c = createCommands().register('a', { run: () => { hits += 1; }, when: 'editor' });
  assert.equal(c.execute('a'), true);
  assert.equal(hits, 1);
  assert.equal(c.execute('没有的命令'), false);
});

check('run() 仍然受 when 约束（键盘分发不变）', () => {
  let hits = 0;
  const c = createCommands().register('a', { run: () => { hits += 1; }, when: 'editor' });
  assert.equal(c.run('a', { when: 'other' }), false);
  assert.equal(hits, 0);
  assert.equal(c.run('a', { when: 'editor' }), true);
  assert.equal(hits, 1);
});

// ── 命令面板过滤 ──────────────────────────────────────
check('filterCommands：空查询返回全量', () => {
  const items = [{ id: 'a', title: '甲', keys: [] }];
  assert.equal(filterCommands(items, '').length, 1);
  assert.equal(filterCommands(items, '   ').length, 1);
});

check('filterCommands：标题 / id / 键位都参与匹配', () => {
  const items = [
    { id: 'undo', title: '撤销', keys: ['Ctrl+Z'] },
    { id: 'find', title: '查找', keys: ['Ctrl+F'] },
  ];
  assert.deepEqual(filterCommands(items, '撤销').map((x) => x.id), ['undo']);
  assert.deepEqual(filterCommands(items, 'fin').map((x) => x.id), ['find']);
  assert.deepEqual(filterCommands(items, 'ctrl+f').map((x) => x.id), ['find']);
});

check('filterCommands：大小写不敏感，无匹配返回空数组', () => {
  const items = [{ id: 'undo', title: '撤销', keys: ['Ctrl+Z'] }];
  assert.equal(filterCommands(items, 'UNDO').length, 1);
  assert.deepEqual(filterCommands(items, 'zzz'), []);
});

console.log(`编辑器纯逻辑检查：${passed}/${total} 项通过`);

// ── 结构审查：导入一致性 ──────────────────────────────
// 跨模块改动最容易静默出错的地方：删了/改名了一个导出，导入方在浏览器里
// 才炸，而 Node 断言与 tsc 都看不见（apps/ui 不在 tsconfig 里）。
// 每轮由 `npm run check` 自动跑，不必靠人工扫。
const UI_ROOT = fileURLToPath(new URL('../apps/ui/dist', import.meta.url));

function listJs(dir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    if (statSync(full).isDirectory()) out.push(...listJs(full));
    else if (name.endsWith('.js')) out.push(full);
  }
  return out;
}

function exportedNames(source) {
  const names = new Set();
  const declRe = /export\s+(?:async\s+)?(?:function|const|let|class)\s+([A-Za-z_$][\w$]*)/g;
  for (const m of source.matchAll(declRe)) names.add(m[1]);
  // export { a, b as c }
  const listRe = /export\s*\{([^}]*)\}/g;
  for (const m of source.matchAll(listRe)) {
    for (const part of m[1].split(',')) {
      const trimmed = part.trim();
      if (trimmed === '') continue;
      const alias = /\bas\s+([A-Za-z_$][\w$]*)$/.exec(trimmed);
      names.add(alias === null ? trimmed : alias[1]);
    }
  }
  return names;
}

let importProblems = 0;
const files = listJs(UI_ROOT);
const sources = new Map(files.map((f) => [f, readFileSync(f, 'utf8')]));

for (const file of files) {
  const source = sources.get(file);
  const importRe = /import\s*(?:\{([^}]*)\}|\*\s+as\s+([A-Za-z_$][\w$]*))\s*from\s*'([^']+)'/g;
  for (const m of source.matchAll(importRe)) {
    const [, named, , spec] = m;
    if (spec.startsWith('node:') || !spec.startsWith('.')) continue;
    const target = resolve(dirname(file), spec);
    const rel = file.slice(UI_ROOT.length + 1);
    if (!existsSync(target)) {
      console.error(`✗ ${rel}: 导入的文件不存在 → ${spec}`);
      importProblems += 1;
      continue;
    }
    if (named === undefined) continue;
    const targetSource = sources.get(target) ?? readFileSync(target, 'utf8');
    const available = exportedNames(targetSource);
    for (const raw of named.split(',')) {
      const item = raw.trim();
      if (item === '') continue;
      const symbol = item.split(/\s+as\s+/)[0].trim();
      if (!available.has(symbol)) {
        console.error(`✗ ${rel}: 导入了 ${symbol}，但 ${spec} 没有导出它`);
        importProblems += 1;
      }
    }
  }
}

if (importProblems === 0) {
  console.log(`导入一致性：${files.length} 个前端模块全部匹配`);
} else {
  console.error(`导入一致性：${importProblems} 处不匹配`);
  process.exitCode = 1;
}

// 未使用导入：只警告不失败（可能被同名变量/注释误判）
const unused = [];
for (const file of files) {
  const source = sources.get(file);
  for (const m of source.matchAll(/import\s*\{([^}]*)\}\s*from\s*'[^']+'/g)) {
    for (const raw of m[1].split(',')) {
      const item = raw.trim();
      if (item === '') continue;
      const local = item.split(/\s+as\s+/).pop().trim();
      const hits = (source.match(new RegExp(`\\b${local}\\b`, 'g')) ?? []).length;
      if (hits <= 1) unused.push(`${file.slice(UI_ROOT.length + 1)}: ${local}`);
    }
  }
}
if (unused.length > 0) {
  console.log(`未使用导入（提示）：\n  ${unused.join('\n  ')}`);
} else {
  console.log('未使用导入：无');
}

if (process.exitCode === 1) console.error('存在失败项');
