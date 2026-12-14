import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join } from 'node:path';
import { normalizeWorkspacePath, workspaceKey } from './paths.js';

/**
 * 工作区注册表：`~/.baton/workspaces.json`。
 *
 * 为什么放用户目录而不是工作区内：注册表要跨工作区存在（最近列表、当前选中），
 * 而工作区自己的 `.baton/board.db` 只存该项目的数据。这与 VS Code 的
 * 「全局最近列表 + 目录内 .vscode」两级结构同构。
 */
export interface WorkspaceRecord {
  /** 展示用绝对路径（正斜杠、已解析符号链接） */
  readonly path: string;
  /** 别名，缺省用目录名 */
  readonly alias: string;
  readonly addedAt: string;
  readonly lastOpenedAt: string;
  /** 预留多根：后续对应 claude 的 --add-dir */
  readonly extraDirs: readonly string[];
}

export interface Registry {
  readonly version: 1;
  readonly activePath: string | null;
  readonly items: readonly WorkspaceRecord[];
}

const EMPTY: Registry = { version: 1, activePath: null, items: [] };

export function registryPath(): string {
  return join(homedir(), '.baton', 'workspaces.json');
}

export function loadRegistry(): Registry {
  const file = registryPath();
  if (!existsSync(file)) return EMPTY;
  try {
    const parsed = JSON.parse(readFileSync(file, 'utf8')) as Partial<Registry>;
    const items = Array.isArray(parsed.items)
      ? parsed.items.filter(
          (item): item is WorkspaceRecord =>
            typeof item === 'object' &&
            item !== null &&
            typeof (item as WorkspaceRecord).path === 'string',
        )
      : [];
    return {
      version: 1,
      activePath: typeof parsed.activePath === 'string' ? parsed.activePath : null,
      items,
    };
  } catch {
    // 注册表损坏时按空处理，不阻断控制台启动
    return EMPTY;
  }
}

export function saveRegistry(registry: Registry): void {
  const file = registryPath();
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, `${JSON.stringify(registry, null, 2)}\n`, 'utf8');
}

export function findRecord(registry: Registry, path: string): WorkspaceRecord | null {
  const key = workspaceKey(path);
  return registry.items.find((item) => workspaceKey(item.path) === key) ?? null;
}

/** 加入注册表并设为当前；已存在时只更新打开时间 */
export function addWorkspace(
  registry: Registry,
  inputPath: string,
  alias?: string,
  now = new Date().toISOString(),
): Registry {
  const path = normalizeWorkspacePath(inputPath);
  const existing = findRecord(registry, path);
  if (existing !== null) {
    return {
      ...registry,
      activePath: existing.path,
      items: registry.items.map((item) =>
        item === existing ? { ...item, lastOpenedAt: now } : item,
      ),
    };
  }
  const record: WorkspaceRecord = {
    path,
    alias: alias !== undefined && alias.length > 0 ? alias : path.split('/').pop() ?? path,
    addedAt: now,
    lastOpenedAt: now,
    extraDirs: [],
  };
  return { version: 1, activePath: path, items: [...registry.items, record] };
}

/** 只从注册表移除，不动磁盘 */
export function removeWorkspace(registry: Registry, path: string): Registry {
  const key = workspaceKey(path);
  const items = registry.items.filter((item) => workspaceKey(item.path) !== key);
  const active = registry.activePath;
  return {
    version: 1,
    activePath: active !== null && workspaceKey(active) === key ? (items[0]?.path ?? null) : active,
    items,
  };
}

export function setActive(registry: Registry, path: string, now = new Date().toISOString()): Registry {
  const record = findRecord(registry, path);
  if (record === null) return registry;
  return {
    ...registry,
    activePath: record.path,
    items: registry.items.map((item) =>
      item === record ? { ...item, lastOpenedAt: now } : item,
    ),
  };
}
