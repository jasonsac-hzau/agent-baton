/**
 * 语法高亮：Prism 驱动。
 *
 * 为什么不自写：单趟正则扫描遇到「HTML 内嵌 CSS」「JSX」「模板字符串嵌套」
 * 必然出错，而这些恰恰是读代码时最需要看清的地方。Prism 的 grammar
 * 是语言感知的，输出 HTML 字符串，与叠层结构天然契合。
 *
 * Prism 由 `vendor/prism.js` 以普通 <script> 提前挂到 window.Prism——
 * 它是 UMD，不是 ESM，所以这里只能从全局取，不能 import。
 */

/** 扩展名 → Prism.languages 的键 */
const BY_EXT = {
  // JS 家族
  '.js': 'javascript', '.mjs': 'javascript', '.cjs': 'javascript', '.jsx': 'jsx',
  '.ts': 'typescript', '.mts': 'typescript', '.cts': 'typescript', '.tsx': 'tsx',
  // 数据与配置
  '.json': 'json', '.jsonc': 'json', '.json5': 'json',
  '.yaml': 'yaml', '.yml': 'yaml', '.toml': 'ini', '.ini': 'ini', '.cfg': 'ini',
  '.conf': 'ini', '.properties': 'ini',
  // Web
  '.html': 'markup', '.htm': 'markup', '.xml': 'markup', '.svg': 'markup', '.vue': 'markup',
  '.css': 'css', '.scss': 'scss', '.sass': 'sass', '.less': 'less',
  // 后端
  '.py': 'python', '.pyi': 'python', '.go': 'go', '.rs': 'rust',
  '.java': 'java', '.kt': 'kotlin', '.kts': 'kotlin', '.cs': 'csharp',
  '.php': 'php', '.rb': 'ruby', '.lua': 'lua', '.dart': 'dart', '.swift': 'swift',
  // C 家族
  '.c': 'c', '.h': 'c', '.cpp': 'cpp', '.cc': 'cpp', '.cxx': 'cpp', '.hpp': 'cpp', '.hxx': 'cpp',
  // Shell
  '.sh': 'bash', '.bash': 'bash', '.zsh': 'bash',
  '.bat': 'batch', '.cmd': 'batch',
  '.ps1': 'powershell', '.psm1': 'powershell', '.psd1': 'powershell',
  '.dockerfile': 'docker',
  // 其他
  '.sql': 'sql', '.md': 'markdown', '.markdown': 'markdown',
  '.http': 'http', '.rest': 'http',
  '.graphql': 'graphql', '.gql': 'graphql',
};

/** 无扩展名或特殊命名：按文件名识别（小写匹配） */
const BY_NAME = {
  dockerfile: 'docker',
  'docker-compose': 'yaml',
  makefile: 'makefile',
  gnumakefile: 'makefile',
  '.gitignore': 'git',
  '.gitattributes': 'git',
  '.editorconfig': 'ini',
  '.env': 'bash',
  '.bashrc': 'bash',
  '.zshrc': 'bash',
  '.npmrc': 'ini',
  '.prettierrc': 'json',
  '.eslintrc': 'json',
  'cargo.lock': 'ini',
  'go.mod': 'go',
  gemfile: 'ruby',
  rakefile: 'ruby',
  vagrantfile: 'ruby',
};

/** 扩展名或文件名 → Prism 语言键；识别不了返回 null（不高亮，不报错） */
export function langOf(path) {
  const lower = path.toLowerCase();
  const slash = Math.max(lower.lastIndexOf('/'), lower.lastIndexOf('\\'));
  const base = lower.slice(slash + 1);

  if (BY_NAME[base] !== undefined) return BY_NAME[base];

  const dot = base.lastIndexOf('.');
  if (dot < 0) return null;
  return BY_EXT[base.slice(dot)] ?? null;
}

export function escapeHtml(text) {
  return text
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;');
}

/** 把源码渲染成带 <span class="token xxx"> 的 HTML */
export function highlightCode(lang, source) {
  const prism = window.Prism;
  if (prism === undefined || lang === null || lang === undefined) return escapeHtml(source);
  const grammar = prism.languages[lang];
  if (grammar === undefined) return escapeHtml(source);
  try {
    // Prism 内部自己转义，不要再预先 escape，否则会出现 &amp;lt;
    return prism.highlight(source, grammar, lang);
  } catch {
    return escapeHtml(source);
  }
}
