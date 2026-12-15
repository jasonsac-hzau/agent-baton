/**
 * Tabler Icons 线条图标（MIT，v3.49，24x24 / stroke 2）。
 *
 * 只存 path 数据，运行时拼成 SVG sprite。比内联完整 SVG 省掉每个图标的
 * <svg>/<g> 包装和重复属性。
 * 来源：cdn.jsdelivr.net/npm/@tabler/icons@3.49.0/icons/outline/
 */

const PATHS = {
  'brand-git': [
    'M15 12a1 1 0 1 0 2 0a1 1 0 1 0 -2 0',
    'M11 8a1 1 0 1 0 2 0a1 1 0 1 0 -2 0',
    'M11 16a1 1 0 1 0 2 0a1 1 0 1 0 -2 0',
    'M12 15v-6',
    'M15 11l-2 -2',
    'M11 7l-1.9 -1.9',
    'M13.446 2.6l7.955 7.954a2.045 2.045 0 0 1 0 2.892l-7.955 7.955a2.045 2.045 0 0 1 -2.892 0l-7.955 -7.955a2.045 2.045 0 0 1 0 -2.892l7.955 -7.955a2.045 2.045 0 0 1 2.892 0',
  ],
  'brand-golang': [
    'M15.695 14.305c1.061 1.06 2.953 .888 4.226 -.384c1.272 -1.273 1.444 -3.165 .384 -4.226c-1.061 -1.06 -2.953 -.888 -4.226 .384c-1.272 1.273 -1.444 3.165 -.384 4.226',
    'M12.68 9.233c-1.084 -.497 -2.545 -.191 -3.591 .846c-1.284 1.273 -1.457 3.165 -.388 4.226c1.07 1.06 2.978 .888 4.261 -.384a3.669 3.669 0 0 0 1.038 -1.921h-2.427',
    'M5.5 15h-1.5',
    'M6 9h-2',
    'M5 12h-3',
  ],
  'brand-python': [
    'M12 9h-7a2 2 0 0 0 -2 2v4a2 2 0 0 0 2 2h3',
    'M12 15h7a2 2 0 0 0 2 -2v-4a2 2 0 0 0 -2 -2h-3',
    'M8 9v-4a2 2 0 0 1 2 -2h4a2 2 0 0 1 2 2v5a2 2 0 0 1 -2 2h-4a2 2 0 0 0 -2 2v5a2 2 0 0 0 2 2h4a2 2 0 0 0 2 -2v-4',
    'M11 6l0 .01',
    'M13 18l0 .01',
  ],
  'brand-rust': [
    'M10.139 3.463c.473 -1.95 3.249 -1.95 3.722 0a1.916 1.916 0 0 0 2.859 1.185c1.714 -1.045 3.678 .918 2.633 2.633a1.916 1.916 0 0 0 1.184 2.858c1.95 .473 1.95 3.249 0 3.722a1.916 1.916 0 0 0 -1.185 2.859c1.045 1.714 -.918 3.678 -2.633 2.633a1.916 1.916 0 0 0 -2.858 1.184c-.473 1.95 -3.249 1.95 -3.722 0a1.916 1.916 0 0 0 -2.859 -1.185c-1.714 1.045 -3.678 -.918 -2.633 -2.633a1.916 1.916 0 0 0 -1.184 -2.858c-1.95 -.473 -1.95 -3.249 0 -3.722a1.916 1.916 0 0 0 1.185 -2.859c-1.045 -1.714 .918 -3.678 2.633 -2.633a1.914 1.914 0 0 0 2.858 -1.184',
    'M8 12h6a2 2 0 1 0 0 -4h-6v8v-4',
    'M19 16h-2a2 2 0 0 1 -2 -2a2 2 0 0 0 -2 -2h-1',
    'M9 8h-4',
    'M5 16h4',
  ],
  'file-code': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M17 21h-10a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2',
    'M10 13l-1 2l1 2',
    'M14 13l1 2l-1 2',
  ],
  'file-lock': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M13 21h-6a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2h7l5 5v3',
    'M17 19a1 1 0 0 1 1 -1h3a1 1 0 0 1 1 1v2a1 1 0 0 1 -1 1h-3a1 1 0 0 1 -1 -1v-2',
    'M18 18v-1.5a1.5 1.5 0 1 1 3 0v1.5',
  ],
  'file-text': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M17 21h-10a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2',
    'M9 9l1 0',
    'M9 13l6 0',
    'M9 17l6 0',
  ],
  'file-type-css': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v4',
    'M8 16.5a1.5 1.5 0 0 0 -3 0v3a1.5 1.5 0 0 0 3 0',
    'M11 20.25c0 .414 .336 .75 .75 .75h1.25a1 1 0 0 0 1 -1v-1a1 1 0 0 0 -1 -1h-1a1 1 0 0 1 -1 -1v-1a1 1 0 0 1 1 -1h1.25a.75 .75 0 0 1 .75 .75',
    'M17 20.25c0 .414 .336 .75 .75 .75h1.25a1 1 0 0 0 1 -1v-1a1 1 0 0 0 -1 -1h-1a1 1 0 0 1 -1 -1v-1a1 1 0 0 1 1 -1h1.25a.75 .75 0 0 1 .75 .75',
  ],
  'file-type-html': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v4',
    'M2 21v-6',
    'M5 15v6',
    'M2 18h3',
    'M20 15v6h2',
    'M13 21v-6l2 3l2 -3v6',
    'M7.5 15h3',
    'M9 15v6',
  ],
  'file-type-js': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M3 15h3v4.5a1.5 1.5 0 0 1 -3 0',
    'M9 20.25c0 .414 .336 .75 .75 .75h1.25a1 1 0 0 0 1 -1v-1a1 1 0 0 0 -1 -1h-1a1 1 0 0 1 -1 -1v-1a1 1 0 0 1 1 -1h1.25a.75 .75 0 0 1 .75 .75',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2h-1',
  ],
  'file-type-pdf': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v4',
    'M5 18h1.5a1.5 1.5 0 0 0 0 -3h-1.5v6',
    'M17 18h2',
    'M20 15h-3v6',
    'M11 15v6h1a2 2 0 0 0 2 -2v-2a2 2 0 0 0 -2 -2h-1',
  ],
  'file-type-ts': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2h-1',
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M9 20.25c0 .414 .336 .75 .75 .75h1.25a1 1 0 0 0 1 -1v-1a1 1 0 0 0 -1 -1h-1a1 1 0 0 1 -1 -1v-1a1 1 0 0 1 1 -1h1.25a.75 .75 0 0 1 .75 .75',
    'M3.5 15h3',
    'M5 15v6',
  ],
  'file-type-zip': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M5 12v-7a2 2 0 0 1 2 -2h7l5 5v4',
    'M16 18h1.5a1.5 1.5 0 0 0 0 -3h-1.5v6',
    'M12 15v6',
    'M5 15h3l-3 6h3',
  ],
  'file': [
    'M14 3v4a1 1 0 0 0 1 1h4',
    'M17 21h-10a2 2 0 0 1 -2 -2v-14a2 2 0 0 1 2 -2h7l5 5v11a2 2 0 0 1 -2 2',
  ],
  'folder-open': [
    'M5 19l2.757 -7.351a1 1 0 0 1 .936 -.649h12.307a1 1 0 0 1 .986 1.164l-.996 5.211a2 2 0 0 1 -1.964 1.625h-14.026a2 2 0 0 1 -2 -2v-11a2 2 0 0 1 2 -2h4l3 3h7a2 2 0 0 1 2 2v2',
  ],
  'folder': [
    'M5 4h4l3 3h7a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2v-11a2 2 0 0 1 2 -2',
  ],
  'license': [
    'M15 21h-9a3 3 0 0 1 -3 -3v-1h10v2a2 2 0 0 0 4 0v-14a2 2 0 1 1 2 2h-2m2 -4h-11a3 3 0 0 0 -3 3v11',
    'M9 7l4 0',
    'M9 11l4 0',
  ],
};

const EXT_MAP = {
  '.ts': 'file-type-ts', '.mts': 'file-type-ts', '.cts': 'file-type-ts', '.tsx': 'file-type-ts',
  '.js': 'file-type-js', '.mjs': 'file-type-js', '.cjs': 'file-type-js', '.jsx': 'file-type-js',
  '.html': 'file-type-html', '.htm': 'file-type-html', '.vue': 'file-code',
  '.css': 'file-type-css', '.scss': 'file-type-css', '.less': 'file-type-css',
  '.pdf': 'file-type-pdf', '.zip': 'file-type-zip', '.gz': 'file-type-zip',
  '.py': 'brand-python', '.go': 'brand-golang', '.rs': 'brand-rust',
  '.json': 'file-code', '.yaml': 'file-code', '.yml': 'file-code', '.toml': 'file-code',
  '.sql': 'file-code', '.sh': 'file-code', '.svg': 'file-code',
  '.md': 'file-text', '.markdown': 'file-text', '.txt': 'file-text',
  '.png': 'file', '.jpg': 'file', '.jpeg': 'file', '.gif': 'file', '.webp': 'file', '.ico': 'file',
  '.lock': 'file-lock',
};

/** 目录按展开状态、文件按扩展名或名称给图标 id */
export function iconFor(name, isDir, expanded) {
  if (isDir) return expanded ? "folder-open" : "folder";
  const lower = name.toLowerCase();
  if (lower === "license" || lower.startsWith("license.")) return "license";
  if (lower === ".gitignore" || lower === ".gitattributes") return "brand-git";
  const dot = lower.lastIndexOf(".");
  if (dot >= 0) {
    const hit = EXT_MAP[lower.slice(dot)];
    if (hit !== undefined) return hit;
  }
  return "file";
}

/** symbol 集合注入 body，全局一次 */
export function mountSprite() {
  if (document.getElementById("ti-sprite") !== null) return;
  const NS = "http://www.w3.org/2000/svg";
  const host = document.createElementNS(NS, "svg");
  host.id = "ti-sprite";
  host.setAttribute("style", "display:none");
  host.setAttribute("aria-hidden", "true");
  for (const [id, paths] of Object.entries(PATHS)) {
    const symbol = document.createElementNS(NS, "symbol");
    symbol.setAttribute("id", "ti-" + id);
    symbol.setAttribute("viewBox", "0 0 24 24");
    for (const d of paths) {
      const path = document.createElementNS(NS, "path");
      path.setAttribute("d", d);
      symbol.append(path);
    }
    host.append(symbol);
  }
  document.body.prepend(host);
}

/** 渲染单个图标；stroke 由 CSS 的 currentColor 决定 */
export function iconEl(id) {
  const NS = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(NS, "svg");
  svg.setAttribute("class", "ti");
  const use = document.createElementNS(NS, "use");
  use.setAttribute("href", "#ti-" + id);
  svg.append(use);
  return svg;
}
