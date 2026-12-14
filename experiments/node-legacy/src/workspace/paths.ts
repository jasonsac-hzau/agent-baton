import { realpathSync } from 'node:fs';
import { resolve } from 'node:path';

/**
 * 工作区路径归一化。
 *
 * 三个工具写盘时的路径形态各不相同：盘符大小写不一、正反斜杠混用、
 * 尾斜杠时有时无。比较前必须统一，否则同一目录会被当成两个工作区。
 *
 * 规则：绝对路径 → 解析符号链接（失败则保留原值）→ 正斜杠 → 去尾斜杠。
 * Windows 上的大小写不敏感只体现在 `workspaceKey`，`path` 保留原样用于展示。
 */
export function normalizeWorkspacePath(input: string): string {
  const absolute = resolve(input);
  let real = absolute;
  try {
    real = realpathSync.native(absolute);
  } catch {
    // 目录还不存在时保留输入值，由调用方决定是否报错
  }
  const forward = real.replace(/\\/gu, '/');
  return forward.length > 1 ? forward.replace(/\/+$/u, '') : forward;
}

/** 比较用的键：Windows 文件系统大小写不敏感，注册表查重必须忽略大小写 */
export function workspaceKey(input: string): string {
  return normalizeWorkspacePath(input).toLowerCase();
}

/** 展示名：取目录名，根目录回退到完整路径 */
export function workspaceName(path: string): string {
  const parts = normalizeWorkspacePath(path).split('/').filter((part) => part.length > 0);
  return parts[parts.length - 1] ?? path;
}
