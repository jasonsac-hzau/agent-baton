import { token } from './api.js';
import { createEditor } from './editor.js';
import { createFileTree } from './filetree.js';
import { get as getSetting, init as initSettings, set as setSetting } from './settings.js';

/**
 * 工作台外壳：四栏宽度、分隔拖拽、快捷键，以及把文件树和编辑器接起来。
 *
 * 宽度存 px 而不是百分比：tree/preview/contacts 是定宽工具区，chat 是弹性内容区，
 * 窗口变化时让 chat 吸收差值比所有栏一起缩放更符合 IDE 的直觉。
 */

const STORE_KEY = 'baton:layout:v2';

/** 每个可拖分隔的宽度/高度区间（单位 px） */
const LIMITS: Record<string, [number, number]> = {
  tree: [150, 420],
  preview: [240, 1600],
  contacts: [140, 320],
  term: [80, 480],
};
const VARS: Record<string, string> = {
  tree: '--tree-w',
  preview: '--preview-w',
  contacts: '--contacts-w',
  term: '--term-h',
};

/** 四栏布局尺寸；字符串索引给 clamp / 拖动分配按 key 访问用 */
interface Layout {
  tree: number;
  preview: number;
  contacts: number;
  term: number;
  [key: string]: number;
}

function clamp(value: number, [min, max]: [number, number]): number {
  return Math.min(max, Math.max(min, value));
}

/** 首次打开按窗口宽分配：先给聊天区留够 300px，剩下给预览 */
function initialLayout(): Layout {
  const tree = 220;
  const contacts = 178;
  const preview = clamp(window.innerWidth - tree - contacts - 300 - 12, [240, 720]);
  return { tree, preview, contacts, term: 0 };
}

const DEFAULTS = initialLayout();

function readLayout(): Layout {
  try {
    const raw: Partial<Layout> = JSON.parse(localStorage.getItem(STORE_KEY) ?? '{}');
    const merged = { ...DEFAULTS, ...raw } as Layout;
    // 窗口变小后历史布局会把聊天区挤没，按当前可用宽度重新收敛
    const budget = window.innerWidth - 24 - merged.tree - merged.contacts;
    merged.preview = clamp(merged.preview, [240, Math.max(240, budget - 280)]);
    return merged;
  } catch {
    return { ...DEFAULTS };
  }
}

function saveLayout(next: Layout): void {
  try {
    localStorage.setItem(STORE_KEY, JSON.stringify(next));
  } catch {
    /* 隐私模式下不持久化，不影响使用 */
  }
}

const layout = readLayout();
let lastTreeWidth = layout.tree > 0 ? layout.tree : DEFAULTS.tree;

function applyLayout(): void {
  for (const [key, varName] of Object.entries(VARS)) {
    document.documentElement.style.setProperty(varName, `${layout[key]}px`);
  }
  const opened = layout.term > 0;
  const splitterH = document.querySelector('.splitter-h') as HTMLElement | null;
  const terminal = document.getElementById('terminal');
  if (splitterH !== null) splitterH.hidden = !opened;
  if (terminal !== null) terminal.hidden = !opened;

  // 折叠不能只靠 --tree-w:0——CSS 里 .tree 有 min-width，会把它撑回去
  const tree = document.getElementById('tree');
  const treeSplitter = document.querySelector('.splitter[data-split="tree"]') as HTMLElement | null;
  const collapsed = layout.tree <= 0;
  if (tree !== null) tree.hidden = collapsed;
  if (treeSplitter !== null) treeSplitter.hidden = collapsed;
}

function drag(
  element: HTMLElement,
  axis: 'x' | 'y',
  onDelta: (delta: number) => void,
  onEnd?: () => void,
): void {
  element.addEventListener('pointerdown', (event) => {
    event.preventDefault();
    element.classList.add('dragging');
    element.setPointerCapture(event.pointerId);
    let last = axis === 'x' ? event.clientX : event.clientY;

    const move = (moveEvent) => {
      const now = axis === 'x' ? moveEvent.clientX : moveEvent.clientY;
      const delta = now - last;
      last = now;
      if (delta !== 0) onDelta(delta);
    };
    const up = () => {
      element.classList.remove('dragging');
      element.removeEventListener('pointermove', move);
      element.removeEventListener('pointerup', up);
      saveLayout(layout);
      onEnd?.();
    };

    element.addEventListener('pointermove', move);
    element.addEventListener('pointerup', up);
  });
}

function wireSplitters(): void {
  for (const element of document.querySelectorAll<HTMLElement>('.splitter')) {
    const key = element.dataset.split;
    if (key === undefined || LIMITS[key] === undefined) continue;
    drag(element, 'x', (delta) => {
      layout[key] = clamp(layout[key] + delta, LIMITS[key]);
      if (key === 'tree' && layout.tree > 0) lastTreeWidth = layout.tree;
      applyLayout();
    });
  }

  const termSplitter = document.querySelector('.splitter-h') as HTMLElement | null;
  if (termSplitter !== null) {
    // 向上拖 = 终端变高，所以取负
    drag(termSplitter, 'y', (delta) => {
      layout.term = clamp(layout.term - delta, LIMITS.term);
      applyLayout();
    });
  }
}

function toggleTree(): void {
  layout.tree = layout.tree > 0 ? 0 : lastTreeWidth;
  applyLayout();
  saveLayout(layout);
}

function headers(): Record<string, string> {
  return { Authorization: `Bearer ${token()}` };
}

/**
 * 工作台的错误不能只写 console——页面里没人看得到，
 * 表现出来就是"文件树空白"，排查时完全不知道卡在哪。
 */
function reportError(message: string): void {
  console.warn('[baton]', message);
  const preview = document.getElementById('preview');
  if (preview === null) return;
  preview.replaceChildren();
  const note = document.createElement('div');
  note.className = 'preview-note';
  note.textContent = `工作台错误：${message}`;
  preview.append(note);
}

function fsUrl(action: string, relativePath?: string): string {
  const wsSelect = document.querySelector('#ws') as HTMLSelectElement | null;
  const workspace = wsSelect?.value ?? '';
  const query = new URLSearchParams();
  if (workspace.length > 0) query.set('workspace', workspace);
  if (relativePath !== undefined) query.set('path', relativePath);
  return `/api/v1/fs/${action}?${query.toString()}`;
}

function boot(): void {
  applyLayout();
  wireSplitters();
  initSettings();

  const editor = createEditor(document.getElementById('preview') as HTMLElement, {
    fsUrl,
    headers,
    onError: reportError,
  });

  const tree = createFileTree(document.getElementById('tree') as HTMLElement, {
    fsUrl,
    headers,
    onOpen: (path) => void editor.open(path),
    onError: reportError,
  });

  document.querySelector('#ws')?.addEventListener('change', () => {
    void tree.reload();
  });

  // 预览区 Ctrl+滚轮调字号：必须 preventDefault，否则浏览器会当成整页缩放
  const preview = document.getElementById('preview');
  if (preview !== null) {
    preview.addEventListener(
      'wheel',
      (event) => {
        if (!event.ctrlKey) return;
        event.preventDefault();
        const step = event.deltaY < 0 ? 1 : -1;
        const current = Number(getSetting('editor.fontSize'));
        const next = Math.min(22, Math.max(10, current + step));
        if (next !== current) setSetting('editor.fontSize', next);
      },
      { passive: false },
    );
  }

  document.addEventListener('keydown', (event) => {
    const mod = event.ctrlKey || event.metaKey;
    if (!mod) return;
    const key = event.key.toLowerCase();
    if (key === 's') {
      event.preventDefault();
      void editor.save();
      return;
    }
    if (key === 'b') {
      event.preventDefault();
      toggleTree();
      return;
    }
    if (key === 'e') {
      event.preventDefault();
      void editor.toggleMode();
    }
  });

  // 有未保存改动时拦截关闭
  window.addEventListener('beforeunload', (event) => {
    if (!editor.hasDirty()) return;
    event.preventDefault();
    event.returnValue = '';
  });
}

try {
  boot();
} catch (error) {
  // 工作台起不来时不要让整页静默失败，把原因挂到标题和状态栏上
  const message = error instanceof Error ? error.message : String(error);
  document.title = `工作台错误：${message}`;
  const meta = document.getElementById('meta');
  if (meta !== null) meta.textContent = `工作台启动失败：${message}`;
  console.error('[baton] workbench boot failed', error);
}
