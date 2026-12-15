/**
 * 命令面板（Ctrl+Shift+P）。只管 DOM 与过滤；命令注册表在 commands.js，
 * 执行与焦点回还在 code-editor。
 *
 * 为什么自带过滤而不是复用查找面板：面板要一行显示「命令名 + 键位」，
 * 且 Esc / 执行后必须把焦点还给编辑器——查找框关掉是回到编辑器，
 * 面板关掉也要回到编辑器，但两者的输入与列表行为不同，混在一起只会互相牵制。
 *
 * 与 find.js 相同的挂载约束：它必须挂在 .editor-body（position:relative）上，
 * 放进 .ce-wrap 会随内容滚走。
 */

/**
 * 过滤：标题、id、键位都参与匹配，空查询返回全量。
 * 拆成纯函数是为了能在 Node 里断言——DOM 部分没法自动测。
 */
export interface PaletteItem {
  id: string;
  title: string;
  keys: string[];
}

export function filterCommands(items: PaletteItem[], query?: string): PaletteItem[] {
  const q = String(query ?? '').trim().toLowerCase();
  if (q === '') return items;
  return items.filter((item) => {
    const keys = Array.isArray(item.keys) ? item.keys.join(' ') : '';
    return `${item.title} ${item.id} ${keys}`.toLowerCase().includes(q);
  });
}

export function createPalette(handlers: { onRun?: (id: string) => void; onClose?: () => void }) {
  const el = document.createElement('div');
  el.className = 'cmd-palette';
  el.hidden = true;
  el.setAttribute('role', 'dialog');
  el.setAttribute('aria-label', '命令面板');

  const input = document.createElement('input');
  input.className = 'cmd-input';
  input.type = 'text';
  input.placeholder = '输入命令名';
  input.setAttribute('aria-label', '命令');
  input.spellcheck = false;

  const list = document.createElement('div');
  list.className = 'cmd-list';
  list.setAttribute('role', 'listbox');
  list.setAttribute('aria-label', '命令列表');

  const empty = document.createElement('div');
  empty.className = 'cmd-empty';
  empty.textContent = '没有匹配的命令';

  el.append(input, list, empty);

  let items: PaletteItem[] = [];
  let visible: PaletteItem[] = [];
  let index = 0;

  /** 只重绘列表，不动输入框——输入框的值是唯一真相 */
  function renderList() {
    visible = filterCommands(items, input.value);
    if (visible.length === 0) index = -1;
    else index = Math.max(0, Math.min(index, visible.length - 1));

    list.replaceChildren();
    for (let i = 0; i < visible.length; i += 1) {
      const item = visible[i];
      const row = document.createElement('div');
      row.className = i === index ? 'cmd-item on' : 'cmd-item';
      row.setAttribute('role', 'option');
      row.setAttribute('aria-selected', String(i === index));
      row.dataset.id = item.id;

      const title = document.createElement('span');
      title.className = 'cmd-title';
      title.textContent = item.title;

      const keys = document.createElement('span');
      keys.className = 'cmd-keys';
      keys.textContent = Array.isArray(item.keys) ? item.keys.join(' / ') : '';

      row.append(title, keys);
      // pointerdown 而不是 click：click 之前会先触发「点外面就关」的监听，
      // 在部分浏览器里行还没收到 click 面板就没了
      row.addEventListener('pointerdown', (event) => {
        event.preventDefault();
        index = i;
        run();
      });
      list.append(row);
    }
    empty.hidden = visible.length > 0;
    list.hidden = visible.length === 0;
  }

  function move(step) {
    if (visible.length === 0) return;
    index = (index + step + visible.length) % visible.length;
    renderList();
    list.children[index]?.scrollIntoView({ block: 'nearest' });
  }

  function run() {
    const item = visible[index];
    if (item === undefined) return;
    close();
    handlers.onRun?.(item.id);
  }

  function close() {
    if (el.hidden) return;
    el.hidden = true;
    input.value = '';
    items = [];
    visible = [];
    index = 0;
    list.replaceChildren();
    document.removeEventListener('pointerdown', onOutside, true);
    handlers.onClose?.();
  }

  function onOutside(event) {
    if (el.contains(event.target)) return;
    close();
  }

  input.addEventListener('input', () => {
    index = 0;
    renderList();
  });

  input.addEventListener('keydown', (event) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      move(1);
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      move(-1);
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      run();
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      close();
    }
  });

  return {
    el,
    isOpen: () => el.hidden === false,
    open(next: PaletteItem[]) {
      items = next;
      index = 0;
      input.value = '';
      renderList();
      el.hidden = false;
      document.addEventListener('pointerdown', onOutside, true);
      input.focus();
    },
    close,
    /** 当前可见项（测试与状态栏用） */
    visible: () => visible,
  };
}
