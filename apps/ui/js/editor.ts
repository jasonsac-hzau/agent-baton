import { highlightCode, langOf } from './highlight.js';
import { renderMarkdown } from './markdown.js';
import { get as getSetting } from './settings.js';

/**
 * 预览与编辑器。
 *
 * 三种形态：
 * - 代码/文本 → contenteditable 内核（虚拟化 + Prism 行缓存，见 code-editor.ts）
 * - Markdown  → 预览（渲染后的正文）可切到编辑
 * - 图片/PDF/音视频 → 只读预览
 *
 * 不再有「textarea + 高亮叠层」：叠层要求两层字体度量像素级一致，任何
 * 亚像素误差都会重影。改为单层 contenteditable，颜色直接写在行内 span 上，
 * 对齐问题从结构上消失（ADR-027）。
 */

import { createCodeEditor } from './code-editor.js';

const MD_EXT = new Set(['.md', '.markdown', '.mdx']);

/** 当前打开的文件；null 表示预览区是空态/提示 */
interface Current {
  path: string;
  text: string;
  mtime: number;
  dirty: boolean;
  kind: 'text' | 'md';
  mode: 'preview' | 'edit';
  lang: string | null;
}

/**
 * 编辑器头部与内核的引用袋。三种形态（代码编辑 / Markdown 预览 / 媒体预览）用到的字段不同：
 * `dirty` 与 `save` 每次都会有；`note`、`codeEditor` 只在代码编辑形态存在。
 */
interface DomRefs {
  dirty: HTMLElement;
  note?: HTMLElement;
  save: HTMLButtonElement;
  codeEditor?: ReturnType<typeof createCodeEditor>;
}

/** workbench 注入的依赖（路径生成、鉴权头、回调） */
export interface EditorDeps {
  fsUrl: (action: string, relativePath?: string) => string;
  headers: () => Record<string, string>;
  onError?: (message: string) => void;
  onSaved?: (path: string) => void;
  onDirtyChange?: (path: string, dirty: boolean) => void;
  onOpen?: (path: string) => void;
}

/** GET /fs/read 的响应（image / pdf / media 分支） */
interface MediaMeta {
  kind: string;
  size?: number;
  mime?: string;
  error?: { message?: string };
}

export function createEditor(container: HTMLElement, deps: EditorDeps) {
  let current: Current | null = null;
  let dom: DomRefs | null = null;
  let mediaUrl: string | null = null;
  /** 状态提示（格式化结果等）的消失定时器，重建编辑器时必须清掉 */
  let noteTimer = 0;

  function lineCount(text: string): number {
    return text.length === 0 ? 1 : text.split('\n').length;
  }

  function setEmpty(text: string): void {
    current = null;
    dom = null;
    container.replaceChildren();
    const note = document.createElement('div');
    note.className = 'preview-empty';
    note.textContent = text;
    container.append(note);
  }

  function showNote(text: string): void {
    container.replaceChildren();
    const note = document.createElement('div');
    note.className = 'preview-note';
    note.textContent = text;
    container.append(note);
    current = null;
    dom = null;
  }

  function revokeMedia(): void {
    if (mediaUrl === null) return;
    URL.revokeObjectURL(mediaUrl);
    mediaUrl = null;
  }

  function makeHead(path: string, rightNodes: HTMLElement[]): HTMLElement {
    const head = document.createElement('div');
    head.className = 'editor-head';
    const label = document.createElement('span');
    label.className = 'path';
    label.textContent = path;
    head.append(label, ...rightNodes);
    return head;
  }

  function makeButton(text: string, title: string, onClick: () => void): HTMLButtonElement {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'ghost tool';
    button.textContent = text;
    button.title = title;
    button.addEventListener('click', onClick);
    return button;
  }

  // ── 媒体预览（M2） ──
  async function showMedia(path: string, meta: MediaMeta): Promise<boolean> {
    revokeMedia();
    container.replaceChildren();
    current = null;
    dom = null;

    const tag = document.createElement('span');
    tag.className = 'ro-tag';
    tag.textContent = `只读 · ${Math.max(1, Math.round((meta.size ?? 0) / 1024))} KB`;
    container.append(makeHead(path, [tag]));

    const body = document.createElement('div');
    body.className = 'preview-media';
    body.textContent = '加载中…';
    container.append(body);

    const res = await fetch(deps.fsUrl('raw', path), { headers: deps.headers() });
    if (!res.ok) {
      body.textContent = `加载失败（HTTP ${res.status}）`;
      return false;
    }
    const blob = await res.blob();
    mediaUrl = URL.createObjectURL(blob);
    body.replaceChildren();

    if (meta.kind === 'image') {
      const img = document.createElement('img');
      img.src = mediaUrl;
      img.alt = path;
      body.append(img);
    } else if (meta.kind === 'pdf') {
      const frame = document.createElement('iframe');
      frame.src = mediaUrl;
      frame.title = path;
      body.append(frame);
    } else {
      const isVideo = typeof meta.mime === 'string' && meta.mime.startsWith('video/');
      const player = document.createElement(isVideo ? 'video' : 'audio');
      player.src = mediaUrl;
      player.controls = true;
      body.append(player);
    }
    return true;
  }

  function markDirty(next: boolean): void {
    if (current === null || dom === null) return;
    current.dirty = next;
    dom.dirty.hidden = !next;
    dom.save.disabled = !next;
    deps.onDirtyChange?.(current.path, next);
  }

  // ── 编辑器 ──
  function build(path: string, text: string, mtime: number, lang: string | null): void {
    // 旧实例必须先销毁：它持有 ResizeObserver 和 document 级 selectionchange 监听，
    // 不销毁就会随「打开过的文件数」线性累积，光标每动一次触发 N 次回调
    dom?.codeEditor?.destroy?.();
    revokeMedia();
    // 上一个文件的提示定时器必须清掉：它会去隐藏新 dom 的 note
    window.clearTimeout(noteTimer);
    container.replaceChildren();
    dom = {} as DomRefs;

    dom.dirty = document.createElement('span');
    dom.dirty.className = 'dirty';
    dom.dirty.textContent = '●';
    dom.dirty.hidden = true;

    /** 状态提示：格式化结果这种一次性消息，2.6s 后自己消失，不占常驻空间 */
    dom.note = document.createElement('span');
    dom.note.className = 'editor-note';
    dom.note.hidden = true;
    dom.note.setAttribute('role', 'status');

    dom.save = makeButton('保存 Ctrl+S', '保存（Ctrl+S）', () => void save());
    dom.save.disabled = true;

    // 格式与命令面板只转调内核方法，所以按钮先建好（head 要一次拼完），
    // 点击时才去取实例——那时 dom.codeEditor 早已赋值
    const formatBtn = makeButton('格式', '格式化文档：去尾空格 + 末行换行（Shift+Alt+F）', () => {
      dom?.codeEditor?.format?.();
    });
    const paletteBtn = makeButton('命令', '命令面板（Ctrl+Shift+P）', () => {
      dom?.codeEditor?.openPalette?.();
    });

    const tools: HTMLElement[] = [dom.dirty, dom.note, formatBtn, paletteBtn, dom.save];
    if (current !== null && current.kind === 'md') {
      tools.unshift(makeButton('预览', '切换到预览（Ctrl+E）', () => toggleMode()));
    }
    container.append(makeHead(path, tools));

    const body = document.createElement('div');
    body.className = 'editor-body';

    // 统一走 contenteditable 内核。lang = null 时 tokens 为 null，每行只做转义，
    // 零解析开销；且内核自带行号与虚拟化，比 textarea 更快（textarea 要排版全文）。
    // 两套编辑器意味着所有编辑功能实现两遍，删掉分支是净收益（EDITOR-CORE §14）。
    const editor = createCodeEditor({
      text,
      lang,
      onChange: (next: string) => {
        if (current === null) return;
        current.text = next;
        markDirty(true);
      },
      onStatus: (note: string) => setNote(note),
    });
    dom.codeEditor = editor;

    body.append(editor.el);
    // 查找面板与命令面板都挂在 body 上（不是 wrap 内）：wrap 是滚动容器，
    // 面板放里面会随内容滚走
    if (editor.bar !== undefined) body.append(editor.bar);
    if (editor.palette !== undefined) body.append(editor.palette);

    container.append(body);
  }

  function setNote(text: string): void {
    if (dom === null || dom.note === undefined) return;
    const note = dom.note;
    note.textContent = text;
    note.hidden = false;
    window.clearTimeout(noteTimer);
    noteTimer = window.setTimeout(() => {
      if (dom?.note !== undefined) dom.note.hidden = true;
    }, 2600);
  }

  // ── Markdown 预览 ──
  function showMarkdown(path: string, text: string, mtime: number): void {
    revokeMedia();
    container.replaceChildren();
    dom = {} as DomRefs;

    dom.dirty = document.createElement('span');
    dom.dirty.className = 'dirty';
    dom.dirty.textContent = '●';
    dom.dirty.hidden = true;
    dom.save = makeButton('保存 Ctrl+S', '保存（Ctrl+S）', () => void save());
    dom.save.disabled = true;
    container.append(
      makeHead(path, [
        dom.dirty,
        makeButton('编辑', '切换到编辑（Ctrl+E）', () => toggleMode()),
        dom.save,
      ]),
    );

    const body = document.createElement('div');
    body.className = 'md-body';
    body.innerHTML = renderMarkdown(text);
    // markdown.ts 已把围栏块输出成 <pre class="code" data-lang>，这里回填颜色
    for (const pre of body.querySelectorAll('pre.code[data-lang]')) {
      const lang = (pre as HTMLElement).dataset.lang;
      const code = pre.textContent ?? '';
      if (lang && lang.length > 0) {
        pre.innerHTML = `<code>${highlightCode(lang, code)}</code>`;
      }
    }
    container.append(body);
  }

  function toggleMode(): boolean {
    if (current === null || current.kind !== 'md') return false;
    if (current.mode === 'preview') {
      current.mode = 'edit';
      build(current.path, current.text, current.mtime, langOf(current.path));
      if (current.dirty) markDirty(true);
      return true;
    }
    if (dom?.codeEditor !== undefined) current.text = dom.codeEditor.getText();
    current.mode = 'preview';
    showMarkdown(current.path, current.text, current.mtime);
    if (current.dirty) markDirty(true);
    return true;
  }

  // ── 打开 / 保存 ──
  async function open(path: string): Promise<boolean> {
    if (current !== null && current.dirty) {
      const keep = window.confirm(`${current.path} 有未保存的修改，确定放弃并打开新文件？`);
      if (!keep) return false;
    }
    const res = await fetch(deps.fsUrl('read', path), { headers: deps.headers() });
    const data = await res.json().catch(() => null);
    if (!res.ok || data?.ok !== true) {
      showNote(`打不开：${data?.error?.message ?? res.status}`);
      return false;
    }
    if (data.kind !== 'text') {
      if (data.kind === 'image' || data.kind === 'pdf' || data.kind === 'media') {
        return showMedia(path, data as MediaMeta);
      }
      const label = data.kind === 'too-large' ? '文件过大（>2MB），不提供预览' : '二进制或非 UTF-8 文件，不提供预览';
      showNote(`${label} · ${Math.round((data.size ?? 0) / 1024)} KB`);
      return false;
    }

    const dot = path.lastIndexOf('.');
    const ext = dot < 0 ? '' : path.slice(dot).toLowerCase();
    const isMd = MD_EXT.has(ext);
    current = {
      path,
      text: data.text,
      mtime: data.mtime,
      dirty: false,
      kind: isMd ? 'md' : 'text',
      mode: isMd && getSetting('preview.mdDefault') === 'edit' ? 'edit' : isMd ? 'preview' : 'edit',
      lang: isMd ? null : langOf(path),
    };

    if (isMd && current.mode === 'preview') showMarkdown(path, data.text, data.mtime);
    else build(path, data.text, data.mtime, langOf(path));

    deps.onOpen?.(path);
    return true;
  }

  async function save(): Promise<boolean> {
    if (current === null || !current.dirty) return false;
    // 保存前把 DOM 的编辑同步回模型（contenteditable 分支）
    if (dom?.codeEditor !== undefined) current.text = dom.codeEditor.getText();
    const res = await fetch(deps.fsUrl('write', current.path), {
      method: 'PUT',
      headers: { ...deps.headers(), 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: current.text, ifMtime: current.mtime }),
    });
    const data = await res.json().catch(() => null);

    if (res.status === 409) {
      const overwrite = window.confirm('文件已被外部修改。\n确定 = 用我的内容覆盖；取消 = 载入磁盘上的最新内容');
      if (!overwrite) {
        current.text = data?.current?.text ?? current.text;
        current.mtime = data?.current?.mtime ?? current.mtime;
        if (current.mode === 'edit' && dom?.codeEditor !== undefined) {
          dom.codeEditor.setText(current.text);
        } else if (current.kind === 'md') {
          showMarkdown(current.path, current.text, current.mtime);
        }
        markDirty(false);
        return false;
      }
      const forced = await fetch(deps.fsUrl('write', current.path), {
        method: 'PUT',
        headers: { ...deps.headers(), 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: current.text, ifMtime: data?.current?.mtime }),
      });
      const forcedData = await forced.json().catch(() => null);
      if (!forced.ok) {
        deps.onError?.(forcedData?.error?.message ?? `保存失败（${forced.status}）`);
        return false;
      }
      current.mtime = forcedData.mtime;
      markDirty(false);
      deps.onSaved?.(current.path);
      return true;
    }

    if (!res.ok) {
      deps.onError?.(data?.error?.message ?? `保存失败（${res.status}）`);
      return false;
    }

    current.mtime = data.mtime;
    markDirty(false);
    deps.onSaved?.(current.path);
    return true;
  }

  setEmpty('从左侧选择文件');

  return {
    open,
    save,
    toggleMode,
    hasDirty: (): boolean => current !== null && current.dirty === true,
    currentPath: (): string | null => (current === null ? null : current.path),
  };
}
