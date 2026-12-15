/**
 * 注释切换：按语言选注释符，对选区逐行加/去行注释。纯函数，不碰 DOM。
 *
 * 只做**行注释**。块注释（`/* *\/`、`<!-- -->`）的「切换」要判断选区首尾是否已被
 * 包裹、跨行时 open/close 该落哪一行——边界情况多、收益小（css/html 用块注释的场景
 * 远少于 js/ts/py 用 `//`、`#`）。这类语言先让 Ctrl+/ 无操作，见 EDITOR-CORE §12。
 *
 * 语言名与 Prism 的 grammar 名一致（apps/ui/js/highlight.js 里同一套映射）。
 */

interface CommentSpec { line: string }

const SPECS: Record<string, CommentSpec> = {
  javascript: { line: '//' },
  typescript: { line: '//' },
  jsx: { line: '//' },
  tsx: { line: '//' },
  json: { line: '//' },
  java: { line: '//' },
  c: { line: '//' },
  cpp: { line: '//' },
  csharp: { line: '//' },
  kotlin: { line: '//' },
  swift: { line: '//' },
  dart: { line: '//' },
  go: { line: '//' },
  rust: { line: '//' },
  php: { line: '//' },
  scss: { line: '//' },
  sass: { line: '//' },
  less: { line: '//' },
  python: { line: '#' },
  ruby: { line: '#' },
  bash: { line: '#' },
  powershell: { line: '#' },
  yaml: { line: '#' },
  docker: { line: '#' },
  makefile: { line: '#' },
  http: { line: '#' },
  graphql: { line: '#' },
  lua: { line: '--' },
  sql: { line: '--' },
  ini: { line: ';' },
  batch: { line: 'REM' },
};

/**
 * 明确不支持注释切换的语言。`markup` / `css` 只有块注释（`<!-- -->`、`/* *\/`），
 * 切换块注释的边界情况多、收益小，先不做——这份名单让漂移能被断言抓住：
 * highlight.js 里新增一门语言时，要么在这里加注释符，要么列进来。
 */
export const UNSUPPORTED = ['markup', 'css', 'sass', 'markdown'];

/** 该语言的行注释前缀；没有则返回 null（css / html / markdown / 纯文本） */
export function specFor(lang: string | null | undefined): CommentSpec | null {
  if (lang === null || lang === undefined) return null;
  const spec = SPECS[lang];
  return spec === undefined ? null : spec;
}

/** 去掉缩进后是否以该前缀开头 */
function isCommented(line: string, prefix: string): boolean {
  const body = line.trimStart();
  if (!body.startsWith(prefix)) return false;
  // `REM` 后面必须跟空白，否则 `REMOVE` 会被误判成注释
  if (prefix === 'REM') {
    const next = body.charAt(prefix.length);
    return next === '' || next === ' ' || next === '\t';
  }
  return true;
}

/**
 * 切换选区各行的行注释。
 * - 空行跳过（不留只有注释符的空行）
 * - 缩进保留：注释符插在缩进之后
 * - 不是「全部已注释」就统一加（VSCode 行为：部分注释时执行的是「全部注释」）
 *
 * 选区没有任何非空行时返回 null。
 */
const LEADING = /^[ \t]*/u;

/** 前导空白（没有则空串）。`exec` 返回 null 时给出空串，避免 `[0]` 取到 null。 */
function leadingOf(row: string): string {
  return LEADING.exec(row)?.[0] ?? '';
}

export function toggleLineComments(
  lines: string[],
  from: number,
  to: number,
  prefix: string,
): { lines: string[]; from: number; to: number; action: 'add' | 'remove' } | null {
  const targets: number[] = [];
  for (let i = from; i <= to; i += 1) {
    if ((lines[i] ?? '').trim() !== '') targets.push(i);
  }
  if (targets.length === 0) return null;

  const allCommented = targets.every((i) => isCommented(lines[i] ?? '', prefix));
  const out = [...lines];

  if (allCommented) {
    for (const i of targets) {
      const row = out[i];
      const lead = leadingOf(row);
      let body = row.slice(lead.length + prefix.length);
      // 只吃掉我们自己加的那一个空格，不碰用户原有的对齐
      if (body.startsWith(' ')) body = body.slice(1);
      out[i] = lead + body;
    }
    return { lines: out, from, to, action: 'remove' };
  }

  for (const i of targets) {
    const row = out[i];
    const lead = leadingOf(row);
    out[i] = `${lead}${prefix} ${row.slice(lead.length)}`;
  }
  return { lines: out, from, to, action: 'add' };
}
