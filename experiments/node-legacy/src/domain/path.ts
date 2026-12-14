import path from 'node:path';

/**
 * 统一项目根路径表示：绝对路径 + POSIX 分隔符 + Windows 盘符小写。
 * 保证 C:\a 与 c:/a 被视为同一项目，也保证 scope_ref 的 LIKE 前缀匹配可用。
 */
export function normalizeRootPath(input: string): string {
  const absolute = path.resolve(input);
  const posix = absolute.split(path.sep).join('/');
  if (/^[A-Z]:\//.test(posix)) {
    return posix.charAt(0).toLowerCase() + posix.slice(1);
  }
  return posix;
}

/** 将任意绝对路径转为相对项目根的 POSIX 路径；不在项目内则返回 null */
export function toRelativePosix(rootPath: string, target: string): string | null {
  const relative = path.relative(rootPath.split('/').join(path.sep), target);
  if (relative === '' || relative.startsWith('..')) return null;
  return relative.split(path.sep).join('/');
}

export function projectName(rootPath: string): string {
  const base = rootPath.split('/').filter((s) => s.length > 0).pop();
  return base ?? rootPath;
}
