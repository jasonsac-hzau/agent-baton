/**
 * 侧栏文件树：按当前 active workspace 调 /api/v1/fs/list 懒加载，点文件交给右侧文件面板。
 */

import { fsList } from './api.js';
import { icon } from './icons.js';
import { esc } from './util.js';

interface TreeNode {
  path: string;
  name: string;
  type: 'dir' | 'file';
  depth: number;
  expanded: boolean;
  loaded: boolean;
  loading: boolean;
  children: TreeNode[];
}

export interface FileTreeDeps {
  onOpenFile(path: string): void;
  onError(message: string): void;
}

export function createFileTree(container: HTMLElement, deps: FileTreeDeps) {
  let workspace = '';
  let alias = '';
  let nodes: TreeNode[] = [];
  let activePath: string | null = null;
  let rootError = '';

  function rowHtml(node: TreeNode): string {
    const pad = 8 + node.depth * 14;
    if (node.type === 'dir') {
      return `<button class="tree-row" type="button" data-dir="${esc(node.path)}" style="padding-left:${pad}px" title="${esc(node.path)}">${icon(node.expanded ? 'chevron-down' : 'chevron-right', 12, 'tf-chev')}${icon('folder', 15)}<span>${esc(node.name)}</span></button>`;
    }
    const on = node.path === activePath;
    const fileIcon = node.path.endsWith('.md') ? 'file-text' : 'file';
    return `<button class="tree-row${on ? ' on' : ''}" type="button" data-file="${esc(node.path)}" style="padding-left:${pad + 16}px" title="${esc(node.path)}">${icon(fileIcon, 15)}<span>${esc(node.name)}</span></button>`;
  }

  function render(): void {
    let html = `<div class="tree-root">${icon('chevron-down', 12, 'tf-chev')}${icon('folder', 15)}<span class="tree-root-name">${esc(alias || '未选择工作区')}</span></div>`;
    const walk = (list: TreeNode[]): void => {
      for (const node of list) {
        html += rowHtml(node);
        if (node.type === 'dir' && node.expanded && node.loaded) walk(node.children);
      }
    };
    walk(nodes);
    if (rootError) html += `<div class="tree-empty">${esc(rootError)}</div>`;
    else if (workspace && nodes.length === 0) html += '<div class="tree-empty">暂无文件或目录</div>';
    container.innerHTML = html;
  }

  function findNode(list: TreeNode[], path: string): TreeNode | null {
    for (const node of list) {
      if (node.path === path) return node;
      if (node.type === 'dir' && node.children.length > 0) {
        const hit = findNode(node.children, path);
        if (hit !== null) return hit;
      }
    }
    return null;
  }

  function toNodes(entries: Array<{ path: string; name: string; type: 'dir' | 'file' }>, depth: number): TreeNode[] {
    return entries.map((entry) => ({
      path: entry.path,
      name: entry.name,
      type: entry.type,
      depth,
      expanded: false,
      loaded: false,
      loading: false,
      children: [],
    }));
  }

  async function loadRoot(): Promise<void> {
    rootError = '';
    if (!workspace) {
      nodes = [];
      render();
      return;
    }
    const res = await fsList(workspace, '');
    if (!res.ok || res.data === undefined) {
      rootError = res.error ?? '读取工作区目录失败';
      nodes = [];
      deps.onError(rootError);
      render();
      return;
    }
    nodes = toNodes(res.data.entries ?? [], 0);
    render();
  }

  async function toggleDir(path: string): Promise<void> {
    const node = findNode(nodes, path);
    if (node === null || node.type !== 'dir') return;
    if (node.loading) return;
    if (!node.loaded) {
      node.loading = true;
      const res = await fsList(workspace, path);
      node.loading = false;
      if (!res.ok || res.data === undefined) {
        deps.onError(res.error ?? `读取目录失败：${path}`);
        return;
      }
      node.children = toNodes(res.data.entries ?? [], path.split('/').length);
      node.loaded = true;
    }
    node.expanded = !node.expanded;
    render();
  }

  container.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const dirNode = target.closest<HTMLElement>('[data-dir]');
    if (dirNode !== null) {
      const path = dirNode.dataset.dir ?? '';
      if (path) void toggleDir(path);
      return;
    }
    const fileNode = target.closest<HTMLElement>('[data-file]');
    if (fileNode !== null) {
      const path = fileNode.dataset.file ?? '';
      if (path) deps.onOpenFile(path);
    }
  });

  return {
    async setWorkspace(nextWorkspace: string, nextAlias: string): Promise<void> {
      workspace = nextWorkspace;
      alias = nextAlias;
      activePath = null;
      nodes = [];
      render();
      await loadRoot();
    },
    reload(): Promise<void> {
      return loadRoot();
    },
    setActiveFile(path: string | null): void {
      activePath = path;
      render();
    },
    getWorkspace(): string {
      return workspace;
    },
  };
}
