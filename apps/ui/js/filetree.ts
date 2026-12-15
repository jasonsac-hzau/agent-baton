/**
 * 文件树：扁平化 + 虚拟化。
 *
 * 参照 VSCode 的 explorer：数据层是带 parent/children 的节点表，视图层只渲染可视区。
 * 区别是不做 compressible folder（单层子目录直接合并展示），Baton 的目录深度不深，
 * 合并反而让「展开」语义变模糊。
 *
 * 行高 24px 固定——可变行高会让虚拟化退化成测量-修正，不值得。
 */

import { iconEl, iconFor, mountSprite } from './icons.js';

const ROW_H = 24;
const OVERSCAN = 3;

/** 树节点的数据层 */
interface TreeNode {
  path: string;
  name: string;
  type: 'dir' | 'file';
  depth: number;
  parent: TreeNode | null;
  expanded: boolean;
  loaded: boolean;
  loading: boolean;
  children: TreeNode[];
}

/** GET /fs/list 的条目 */
interface FsEntry {
  path: string;
  name: string;
  type: 'dir' | 'file';
}

interface TreeDeps {
  fsUrl: (action: string, relativePath?: string) => string;
  headers: () => Record<string, string>;
  onOpen: (path: string) => Promise<boolean> | void;
  onError?: (message: string) => void;
}

export function createFileTree(container: HTMLElement, deps: TreeDeps) {
  mountSprite();
  const nodes = new Map<string, TreeNode>(); // path -> node
  let rows: TreeNode[] = [];
  let selected: string | null = null;
  let body: HTMLElement | null = null;
  let rowsEl: HTMLElement | null = null;
  let visible = 60;

  function makeNode(
    path: string,
    name: string,
    type: 'dir' | 'file',
    depth: number,
    parent: TreeNode | null,
  ): TreeNode {
    return { path, name, type, depth, parent, expanded: false, loaded: false, loading: false, children: [] };
  }

  const root = makeNode('', '', 'dir', -1, null);
  nodes.set('', root);

  function flatten(): void {
    const out: TreeNode[] = [];
    const walk = (node: TreeNode): void => {
      for (const child of node.children) {
        out.push(child);
        if (child.type === 'dir' && child.expanded && child.loaded) walk(child);
      }
    };
    walk(root);
    rows = out;
  }

  function rowNode(index: number): HTMLElement | null {
    const node = rows[index];
    if (node === undefined) return null;

    const el = document.createElement('button');
    el.type = 'button';
    el.className = `tree-row${node.type === 'dir' ? ' dir' : ''}${selected === node.path ? ' on' : ''}`;
    el.style.top = `${index * ROW_H}px`;
    el.style.paddingLeft = `${6 + (node.depth + 1) * 12}px`;
    el.dataset.path = node.path;

    const tw = document.createElement('span');
    tw.className = 'tw';
    if (node.type === 'dir') tw.textContent = node.loading ? '·' : node.expanded ? '▾' : '▸';
    else tw.textContent = '';

    const ico = document.createElement('span');
    ico.className = 'ico';
    ico.append(iconEl(iconFor(node.name, node.type === 'dir', node.expanded)));

    const nm = document.createElement('span');
    nm.className = 'nm';
    nm.textContent = node.name;

    el.append(tw, ico, nm);
    el.addEventListener('click', () => void activate(node));
    return el;
  }

  function render(): void {
    if (body === null || rowsEl === null) return;
    const scrollTop = body.scrollTop;
    const height = body.clientHeight || 400;
    visible = Math.max(10, Math.ceil(height / ROW_H));
    rowsEl.style.height = `${rows.length * ROW_H}px`;

    const start = Math.max(0, Math.floor(scrollTop / ROW_H) - OVERSCAN);
    const end = Math.min(rows.length, start + visible + OVERSCAN * 2);

    const frag = document.createDocumentFragment();
    for (let i = start; i < end; i += 1) {
      const el = rowNode(i);
      if (el !== null) frag.append(el);
    }
    rowsEl.replaceChildren(frag);
  }

  async function loadDir(node: TreeNode): Promise<void> {
    if (node.loaded || node.loading) return;
    node.loading = true;
    render();
    try {
      const res = await fetch(deps.fsUrl('list', node.path), { headers: deps.headers() });
      const data: any = await res.json().catch(() => null);
      if (!res.ok || data?.ok !== true) throw new Error(data?.error?.message ?? `HTTP ${res.status}`);
      node.children = ((data.entries ?? []) as FsEntry[]).map((entry: FsEntry) =>
        makeNode(entry.path, entry.name, entry.type, node.depth + 1, node),
      );
      for (const child of node.children) nodes.set(child.path, child);
      node.loaded = true;
    } catch (error) {
      deps.onError?.(`读取目录失败：${error instanceof Error ? error.message : String(error)}`);
      node.children = [];
      node.loaded = true;
    } finally {
      node.loading = false;
      flatten();
      render();
    }
  }

  async function activate(node: TreeNode): Promise<void> {
    if (node.type === 'dir') {
      node.expanded = !node.expanded;
      if (node.expanded && !node.loaded) await loadDir(node);
      flatten();
      render();
      return;
    }
    selected = node.path;
    render();
    await deps.onOpen(node.path);
  }

  function build(): void {
    container.replaceChildren();

    const head = document.createElement('div');
    head.className = 'tree-head';
    const name = document.createElement('span');
    name.className = 'name';
    name.textContent = '工作区文件';
    const reload = document.createElement('button');
    reload.type = 'button';
    reload.className = 'ghost icon';
    reload.textContent = '⟳';
    reload.title = '重新加载';
    reload.addEventListener('click', () => void reset());
    head.append(name, reload);

    body = document.createElement('div');
    body.className = 'tree-body';
    rowsEl = document.createElement('div');
    rowsEl.className = 'tree-rows';
    body.append(rowsEl);
    body.addEventListener('scroll', () => requestAnimationFrame(render), { passive: true });

    container.append(head, body);
  }

  async function reset(): Promise<void> {
    // 「刷新」必须重读全部目录，但要保住用户的展开状态：
    // 先记下展开过的目录路径，清空重建后再逐个展开。老实现直接清空子树，
    // 结果是一刷新所有目录都收起，用户得重新点一遍。
    const openPaths: string[] = [];
    const collect = (node: TreeNode): void => {
      for (const child of node.children) {
        if (child.type === 'dir' && child.expanded) openPaths.push(child.path);
        collect(child);
      }
    };
    collect(root);

    root.children = [];
    root.loaded = false;
    root.expanded = true;
    nodes.clear();
    nodes.set('', root);
    rows = [];
    selected = null;
    await loadDir(root);

    // 逐个恢复展开；某个目录读失败不影响其余（loadDir 内部已兜底并报错）
    for (const path of openPaths) {
      const node = nodes.get(path);
      if (node === undefined) continue;
      node.expanded = true;
      await loadDir(node);
    }

    flatten();
    render();
  }

  build();
  // 初始化是异步的，未捕获的 rejection 会变成"界面空白且没有任何提示"
  void reset().catch((error) => {
    deps.onError?.(`文件树初始化失败：${error instanceof Error ? error.message : String(error)}`);
  });

  return {
    reload: reset,
    select: (path: string): void => {
      selected = path;
      render();
    },
  };
}
