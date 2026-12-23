/**
 * 右侧文件内容面板：标签页 + 面包屑 + 编辑/预览 + 保存（ifMtime）+ 可拖分隔条。
 *
 * 复用既有编辑器内核（code-editor.ts / highlight.ts / markdown.ts）；
 * 文件读写全部走 /api/v1/fs/*（按文件打开时的 workspace）。
 */

import { fsRaw, fsRead, fsWrite } from './api.js';
import { createCodeEditor } from './code-editor.js';
import { highlightCode, langOf } from './highlight.js';
import { renderMarkdown } from './markdown.js';
import { get as getSetting } from './settings.js';
import { icon } from './icons.js';
import { esc, toast } from './util.js';

const MD_EXT = new Set(['.md', '.markdown', '.mdx']);

type CodeEditor = ReturnType<typeof createCodeEditor>;

interface FileState {
  path: string;
  name: string;
  workspace: string;
  kind: 'text' | 'md' | 'media' | 'note';
  mode: 'preview' | 'edit';
  text: string;
  mtime: number;
  dirty: boolean;
  lang: string | null;
  mediaKind?: 'image' | 'pdf' | 'media';
  mime?: string;
  note?: string;
  mediaUrl?: string;
}

export interface FilePaneDeps {
  getWorkspace(): string;
  getWorkspaceAlias(): string;
  onActiveFileChange(path: string | null): void;
  onPaneOpenChange?(open: boolean): void;
}

function $id<T extends HTMLElement>(id: string): T {
  const node = document.getElementById(id);
  if (node === null) throw new Error(`页面缺少元素 #${id}`);
  return node as unknown as T;
}

export function createFilePane(deps: FilePaneDeps) {
  const paneEl = $id<HTMLElement>('filePane');
  const splitterEl = $id<HTMLElement>('fileSplitter');
  const tabsEl = $id<HTMLElement>('wbTabs');
  const crumbEl = $id<HTMLElement>('wbCrumb');
  const modeSeg = $id<HTMLElement>('wbModeSeg');
  const saveBtn = $id<HTMLButtonElement>('wbSaveBtn');
  const closeBtn = $id<HTMLButtonElement>('filePaneClose');
  const codeEl = $id<HTMLElement>('wbCode');
  const mainBody = $id<HTMLElement>('mainBody');
  const appEl = $id<HTMLElement>('app');

  const states = new Map<string, FileState>();
  let openTabs: string[] = [];
  let activePath: string | null = null;
  let editor: CodeEditor | null = null;
  let renderedMedia: FileState | null = null;
  let paneOpen = false;
  let fileWidth = 520;

  function current(): FileState | null {
    if (activePath === null) return null;
    return states.get(activePath) ?? null;
  }

  function syncEditorText(): void {
    const state = current();
    if (editor !== null && state !== null && state.mode === 'edit') {
      state.text = editor.getText();
    }
  }

  function destroyEditor(): void {
    if (editor !== null) {
      editor.destroy?.();
      editor = null;
    }
  }

  function releaseMedia(state: FileState): void {
    if (state.mediaUrl !== undefined) {
      URL.revokeObjectURL(state.mediaUrl);
      state.mediaUrl = undefined;
    }
  }

  function applyFileWidth(): void {
    paneEl.style.width = `${fileWidth}px`;
  }

  function applyPaneVisibility(): void {
    const should = paneOpen && openTabs.length > 0 && activePath !== null;
    paneEl.hidden = !should;
    splitterEl.hidden = !should;
    appEl.classList.toggle('file-open', should);
  }

  function ensurePaneOpen(): void {
    if (paneOpen) return;
    const maxW = Math.max(320, mainBody.clientWidth - 440);
    fileWidth = Math.min(maxW, Math.max(420, Math.round(mainBody.clientWidth * 0.42)));
    paneOpen = true;
    applyFileWidth();
    applyPaneVisibility();
    deps.onPaneOpenChange?.(true);
  }

  function renderTabs(): void {
    tabsEl.innerHTML = openTabs.map((path) => {
      const state = states.get(path);
      if (state === undefined) return '';
      const on = path === activePath;
      const fileIcon = state.kind === 'md' ? 'file-text' : 'file';
      return `
        <div class="wb-tab${on ? ' on' : ''}" data-tab="${esc(path)}">
          ${icon(fileIcon, 14)}
          <span>${esc(state.name)}</span>
          ${state.dirty ? '<span class="tab-dirty" title="未保存">●</span>' : ''}
          <button class="tab-x" type="button" data-tab-close="${esc(path)}" title="关闭" aria-label="关闭 ${esc(state.name)}">${icon('x', 12)}</button>
        </div>`;
    }).join('');
  }

  function renderCrumb(state: FileState | null): void {
    if (state === null) {
      crumbEl.innerHTML = '';
      return;
    }
    const alias = deps.getWorkspaceAlias() || 'workspace';
    const sep = '<span style="opacity:.5">/</span>';
    const segments = state.path.split('/').map((segment, index, list) => (
      index === list.length - 1 ? `<b>${esc(segment)}</b>` : `<span>${esc(segment)}</span>`
    ));
    crumbEl.innerHTML = `${icon(state.kind === 'md' ? 'file-text' : 'file', 14)}<span>${esc(alias)}</span>${sep}${segments.join(sep)}`;
  }

  function syncToolbar(): void {
    const state = current();
    const editBtn = modeSeg.querySelector<HTMLButtonElement>('[data-mode="edit"]');
    const previewBtn = modeSeg.querySelector<HTMLButtonElement>('[data-mode="preview"]');
    const canPreview = state !== null && state.kind === 'md';
    const previewOn = canPreview && state !== null && state.mode === 'preview';
    if (editBtn !== null) editBtn.classList.toggle('on', !previewOn);
    if (previewBtn !== null) {
      previewBtn.classList.toggle('on', previewOn);
      previewBtn.disabled = !canPreview;
      previewBtn.title = canPreview ? '预览 Markdown' : '仅 Markdown 文件支持预览';
    }
    saveBtn.disabled = !(state !== null && state.dirty);
  }

  async function loadMedia(state: FileState, body: HTMLElement): Promise<void> {
    try {
      const res = await fsRaw(state.workspace, state.path);
      if (!res.ok) {
        body.textContent = `加载失败（HTTP ${res.status}）`;
        return;
      }
      const blob = await res.blob();
      if (current() !== state) return;
      state.mediaUrl = URL.createObjectURL(blob);
      body.replaceChildren();
      if (state.mediaKind === 'image') {
        const img = document.createElement('img');
        img.src = state.mediaUrl;
        img.alt = state.path;
        body.append(img);
      } else if (state.mediaKind === 'pdf') {
        const frame = document.createElement('iframe');
        frame.src = state.mediaUrl;
        frame.title = state.path;
        body.append(frame);
      } else {
        const isVideo = typeof state.mime === 'string' && state.mime.startsWith('video/');
        const player = document.createElement(isVideo ? 'video' : 'audio');
        player.src = state.mediaUrl;
        player.controls = true;
        body.append(player);
      }
    } catch (err) {
      body.textContent = `加载失败：${err instanceof Error ? err.message : String(err)}`;
    }
  }

  function renderContent(): void {
    const state = current();
    destroyEditor();
    if (renderedMedia !== null && renderedMedia !== state) {
      releaseMedia(renderedMedia);
    }
    renderedMedia = null;
    codeEl.replaceChildren();
    if (state === null) return;

    if (state.kind === 'note') {
      const note = document.createElement('div');
      note.className = 'preview-note';
      note.textContent = state.note ?? '不提供预览';
      codeEl.append(note);
      return;
    }

    if (state.kind === 'media') {
      renderedMedia = state;
      const body = document.createElement('div');
      body.className = 'preview-media';
      body.textContent = '加载中…';
      codeEl.append(body);
      void loadMedia(state, body);
      return;
    }

    if (state.kind === 'md' && state.mode === 'preview') {
      const body = document.createElement('div');
      body.className = 'md-body';
      body.innerHTML = renderMarkdown(state.text);
      for (const pre of body.querySelectorAll<HTMLElement>('pre.code[data-lang]')) {
        const lang = pre.dataset.lang;
        const code = pre.textContent ?? '';
        if (lang && lang.length > 0) pre.innerHTML = `<code>${highlightCode(lang, code)}</code>`;
      }
      codeEl.append(body);
      return;
    }

    const body = document.createElement('div');
    body.className = 'editor-body';
    const instance = createCodeEditor({
      text: state.text,
      lang: state.lang,
      onChange: (next: string) => {
        if (state.path !== activePath) return;
        state.text = next;
        if (!state.dirty) {
          state.dirty = true;
          renderTabs();
          syncToolbar();
        }
      },
      onStatus: () => { /* 格式化等提示保持静默 */ },
    });
    editor = instance;
    body.append(instance.el);
    if (instance.bar !== undefined) body.append(instance.bar);
    if (instance.palette !== undefined) body.append(instance.palette);
    codeEl.append(body);
  }

  function renderAll(): void {
    applyPaneVisibility();
    renderTabs();
    const state = current();
    renderCrumb(state);
    syncToolbar();
    renderContent();
  }

  function openPaneIfNeeded(): void {
    applyPaneVisibility();
    ensurePaneOpen();
    applyPaneVisibility();
  }

  async function openFile(path: string): Promise<void> {
    syncEditorText();
    const existing = states.get(path);
    if (existing !== undefined) {
      activePath = path;
      openPaneIfNeeded();
      renderAll();
      deps.onActiveFileChange(path);
      return;
    }
    const workspace = deps.getWorkspace();
    if (!workspace) {
      toast('请先选择工作区');
      return;
    }
    const res = await fsRead(workspace, path);
    if (!res.ok || res.data === undefined) {
      toast(res.error ?? `打不开：${path}`);
      return;
    }
    const data = res.data;
    const name = path.split('/').pop() ?? path;
    let state: FileState;
    if (data.kind === 'text') {
      const dot = path.lastIndexOf('.');
      const ext = dot < 0 ? '' : path.slice(dot).toLowerCase();
      const isMd = MD_EXT.has(ext);
      state = {
        path, name, workspace,
        kind: isMd ? 'md' : 'text',
        mode: isMd && getSetting('preview.mdDefault') !== 'edit' ? 'preview' : 'edit',
        text: data.text ?? '',
        mtime: Number(data.mtime ?? 0),
        dirty: false,
        lang: isMd ? null : langOf(path),
      };
    } else if (data.kind === 'image' || data.kind === 'pdf' || data.kind === 'media') {
      state = {
        path, name, workspace, kind: 'media', mode: 'preview', text: '',
        mtime: Number(data.mtime ?? 0), dirty: false, lang: null,
        mediaKind: data.kind, mime: data.mime,
      };
    } else {
      const label = data.kind === 'too-large' ? '文件过大（>2MB），不提供预览' : '二进制或非 UTF-8 文件，不提供预览';
      const size = Math.max(1, Math.round((data.size ?? 0) / 1024));
      state = {
        path, name, workspace, kind: 'note', mode: 'preview', text: '',
        mtime: Number(data.mtime ?? 0), dirty: false, lang: null,
        note: `${label} · ${size} KB`,
      };
    }
    states.set(path, state);
    if (!openTabs.includes(path)) openTabs.push(path);
    activePath = path;
    openPaneIfNeeded();
    renderAll();
    deps.onActiveFileChange(path);
  }

  function switchTab(path: string): void {
    if (!states.has(path)) return;
    if (path === activePath) return;
    syncEditorText();
    activePath = path;
    renderAll();
    deps.onActiveFileChange(path);
  }

  function closeTab(path: string): void {
    const state = states.get(path);
    if (state === undefined) return;
    if (state.dirty && !window.confirm(`${path} 有未保存的修改，确定关闭？`)) return;
    if (activePath === path) syncEditorText();
    releaseMedia(state);
    states.delete(path);
    const index = openTabs.indexOf(path);
    openTabs = openTabs.filter((item) => item !== path);
    if (openTabs.length === 0) {
      destroyEditor();
      activePath = null;
      paneOpen = false;
      renderedMedia = null;
      applyPaneVisibility();
      renderTabs();
      renderCrumb(null);
      syncToolbar();
      codeEl.replaceChildren();
      deps.onActiveFileChange(null);
      return;
    }
    if (activePath === path) {
      activePath = openTabs[Math.min(index, openTabs.length - 1)] ?? openTabs[0] ?? null;
      renderAll();
      deps.onActiveFileChange(activePath);
      return;
    }
    renderTabs();
    syncToolbar();
  }

  function hasDirty(): boolean {
    for (const state of states.values()) {
      if (state.dirty) return true;
    }
    return false;
  }

  function confirmDiscard(): boolean {
    if (!hasDirty()) return true;
    return window.confirm('有未保存的修改，切换工作区会关闭文件面板，继续？');
  }

  /** 工作区切换后清空标签与状态（不弹窗；调用前由 confirmDiscard 确认） */
  function resetForWorkspace(): void {
    for (const state of states.values()) releaseMedia(state);
    destroyEditor();
    states.clear();
    openTabs = [];
    activePath = null;
    paneOpen = false;
    renderedMedia = null;
    applyPaneVisibility();
    renderTabs();
    renderCrumb(null);
    syncToolbar();
    codeEl.replaceChildren();
    deps.onActiveFileChange(null);
  }

  function closePane(): void {
    if (hasDirty() && !window.confirm('有未保存的修改，确定关闭文件面板？')) return;
    resetForWorkspace();
  }

  async function save(): Promise<boolean> {
    const state = current();
    if (state === null || !state.dirty) return false;
    syncEditorText();
    const res = await fsWrite(state.workspace, state.path, state.text, state.mtime);
    if (res.status === 409) {
      const body = res.data;
      const overwrite = window.confirm('文件已被外部修改。\n确定 = 用我的内容覆盖；取消 = 载入磁盘上的最新内容');
      if (!overwrite) {
        if (body?.current !== undefined) {
          state.text = body.current.text ?? state.text;
          state.mtime = body.current.mtime ?? state.mtime;
          state.dirty = false;
          renderTabs();
          syncToolbar();
          renderContent();
        }
        return false;
      }
      const forced = await fsWrite(state.workspace, state.path, state.text, body?.current?.mtime ?? 0);
      if (!forced.ok || forced.data === undefined) {
        toast(forced.error ?? '保存失败');
        return false;
      }
      state.mtime = forced.data.mtime;
      state.dirty = false;
      renderTabs();
      syncToolbar();
      toast(`已保存 ${state.name}`);
      return true;
    }
    if (!res.ok || res.data === undefined) {
      toast(res.error ?? '保存失败');
      return false;
    }
    state.mtime = res.data.mtime;
    state.dirty = false;
    renderTabs();
    syncToolbar();
    toast(`已保存 ${state.name}`);
    return true;
  }

  function toggleMode(): boolean {
    const state = current();
    if (state === null || state.kind !== 'md') return false;
    syncEditorText();
    state.mode = state.mode === 'preview' ? 'edit' : 'preview';
    syncToolbar();
    renderContent();
    return true;
  }

  tabsEl.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const close = target.closest<HTMLElement>('[data-tab-close]');
    if (close !== null) {
      event.stopPropagation();
      const path = close.dataset.tabClose ?? '';
      if (path) closeTab(path);
      return;
    }
    const tab = target.closest<HTMLElement>('[data-tab]');
    if (tab !== null) {
      const path = tab.dataset.tab ?? '';
      if (path) switchTab(path);
    }
  });

  modeSeg.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null) return;
    const button = target.closest<HTMLButtonElement>('[data-mode]');
    if (button === null || button.disabled) return;
    const state = current();
    if (state === null || state.kind !== 'md') return;
    syncEditorText();
    state.mode = button.dataset.mode === 'edit' ? 'edit' : 'preview';
    syncToolbar();
    renderContent();
  });

  saveBtn.addEventListener('click', () => { void save(); });
  closeBtn.addEventListener('click', closePane);

  splitterEl.addEventListener('pointerdown', (event) => {
    if (!paneOpen) return;
    if (event.pointerType === 'mouse' && event.button !== 0) return;
    event.preventDefault();
    splitterEl.classList.add('dragging');
    try { splitterEl.setPointerCapture(event.pointerId); } catch { /* 合成事件无活动指针时忽略 */ }
    const startX = event.clientX;
    const startWidth = fileWidth;
    const maxWidth = Math.max(320, mainBody.clientWidth - 420);
    const move = (moveEvent: PointerEvent): void => {
      fileWidth = Math.min(maxWidth, Math.max(320, startWidth + (startX - moveEvent.clientX)));
      applyFileWidth();
    };
    const up = (): void => {
      splitterEl.classList.remove('dragging');
      splitterEl.removeEventListener('pointermove', move);
      splitterEl.removeEventListener('pointerup', up);
      splitterEl.removeEventListener('pointercancel', up);
    };
    splitterEl.addEventListener('pointermove', move);
    splitterEl.addEventListener('pointerup', up);
    splitterEl.addEventListener('pointercancel', up);
  });

  return {
    openFile,
    closePane,
    resetForWorkspace,
    confirmDiscard,
    save,
    toggleMode,
    hasDirty,
    isOpen: (): boolean => openTabs.length > 0 && activePath !== null,
    getActivePath: (): string | null => activePath,
  };
}
