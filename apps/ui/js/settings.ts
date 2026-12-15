/**
 * 设置：一张定义表驱动全部 UI，改值直接写 CSS 变量。
 *
 * 为什么写变量而不是重渲染组件：改字号时重新渲染会丢掉 textarea 的光标位置、
 * 让文件树重新加载；写变量只触发样式重算，DOM 不动。
 *
 * 存储用本地偏好（与布局分开），键名 `baton:settings:v1`。
 */

const STORE_KEY = 'baton:settings:v1';

/** 一项设置的描述（驱动 UI 与 CSS 变量的定义表） */
export interface SettingItem {
  key: string;
  group: string;
  label: string;
  type: 'range' | 'select' | 'bool';
  def: string | number | boolean;
  min?: number;
  max?: number;
  step?: number;
  unit?: string;
  cssVar?: string;
  options?: Array<[string, string]>;
}

/** 当前值集合；值类型随 type 不同而混合，按 key 读取时由调用方约定 */
type SettingsValues = Record<string, any>;
const COMMON = ['editor.fontSize', 'editor.lineHeight', 'editor.fontFamily', 'chat.style'];

export const SCHEMA: SettingItem[] = [
  { key: 'editor.fontSize', group: '编辑器', label: '字号', type: 'range', min: 10, max: 22, step: 1, def: 13, unit: 'px', cssVar: '--fs-editor' },
  // 0 = 自动（字号 × 1.5），与 VSCode 的 editor.lineHeight: 0 一致
  { key: 'editor.lineHeight', group: '编辑器', label: '行高（0=自动）', type: 'range', min: 0, max: 34, step: 1, def: 0, unit: 'px', cssVar: '--lh-editor' },
  {
    key: 'editor.fontFamily', group: '编辑器', label: '字体', type: 'select', def: 'Consolas',
    cssVar: '--font-editor',
    options: [
      ['Consolas', 'Consolas'],
      ['Cascadia Mono', 'Cascadia Mono'],
      ['JetBrains Mono', 'JetBrains Mono'],
      ['Fira Code', 'Fira Code'],
      ['ui-monospace', '系统等宽'],
    ],
  },
  { key: 'editor.tabSize', group: '编辑器', label: 'Tab 宽度', type: 'select', def: '2', options: [['2', '2 空格'], ['4', '4 空格']], cssVar: '--tab-size' },
  { key: 'editor.wrap', group: '编辑器', label: '自动换行', type: 'bool', def: false },
  { key: 'chat.fontSize', group: '聊天', label: '字号', type: 'range', min: 11, max: 18, step: 1, def: 13, unit: 'px', cssVar: '--fs-chat' },
  {
    key: 'chat.style', group: '聊天', label: '消息样式', type: 'select', def: 'flat',
    options: [['flat', '扁平（色条）'], ['bubble', '气泡']],
  },
  { key: 'tree.fontSize', group: '文件树', label: '字号', type: 'range', min: 10, max: 16, step: 0.5, def: 12, unit: 'px', cssVar: '--fs-tree' },
  {
    key: 'tree.icons', group: '文件树', label: '图标主题', type: 'select', def: 'mono',
    options: [['mono', '单色（VSCode）'], ['char', '字符']],
  },
  {
    key: 'preview.mdDefault', group: '预览', label: 'Markdown 默认', type: 'select', def: 'preview',
    options: [['preview', '预览'], ['edit', '编辑']],
  },
  { key: 'behavior.confirmSave', group: '行为', label: '保存前确认', type: 'bool', def: false },
  { key: 'behavior.confirmSwitch', group: '行为', label: '切文件提示未保存', type: 'bool', def: true },
];

const GROUPS = ['常用', '编辑器', '聊天', '文件树', '预览', '行为'];

export function byKey(key: string): SettingItem | undefined {
  return SCHEMA.find((item) => item.key === key);
}

function defaults(): SettingsValues {
  const out: SettingsValues = {};
  for (const item of SCHEMA) out[item.key] = item.def;
  return out;
}

function read(): SettingsValues {
  try {
    const raw: SettingsValues = JSON.parse(localStorage.getItem(STORE_KEY) ?? '{}');
    return { ...defaults(), ...raw };
  } catch {
    return defaults();
  }
}

let values: SettingsValues = read();

export function get(key: string): any {
  return values[key];
}

export function set(key: string, next: unknown): unknown {
  values[key] = next;
  try {
    localStorage.setItem(STORE_KEY, JSON.stringify(values));
  } catch {
    /* 隐私模式下不持久化，不影响本次会话 */
  }
  apply();
  return next;
}

/** 写 CSS 变量。字体族要拼引号，否则含空格的字体名不生效 */
export function apply() {
  const root = document.documentElement;
  for (const item of SCHEMA) {
    if (item.cssVar === undefined) continue;
    const v = values[item.key];
    if (item.key === 'editor.fontFamily') {
      root.style.setProperty(item.cssVar, `"${String(v)}", ui-monospace, monospace`);
    } else if (item.key === 'editor.lineHeight' && Number(v) === 0) {
      // 自动行高：1.5 倍字号，取整避免亚像素累积（VSCode 的默认比例）
      const fs = Number(values['editor.fontSize'] ?? 13);
      root.style.setProperty(item.cssVar, `${Math.round(fs * 1.5)}px`);
    } else {
      root.style.setProperty(item.cssVar, item.unit === undefined ? String(v) : `${String(v)}${item.unit}`);
    }
  }
  document.body.dataset.chatStyle = String(values['chat.style']);
  document.body.dataset.treeIcons = String(values['tree.icons']);
}

function label(item: SettingItem): string {
  return `${item.label}`;
}

function optionText(item: SettingItem, value: unknown): string {
  const hit = (item.options ?? []).find(([v]) => v === String(value));
  return hit === undefined ? String(value) : hit[1];
}

function makeControl(item: SettingItem): HTMLElement {
  const wrap = document.createElement('div');
  wrap.className = 'set-ctl';

  if (item.type === 'range') {
    const range = document.createElement('input');
    range.type = 'range';
    range.min = String(item.min);
    range.max = String(item.max);
    range.step = String(item.step);
    range.value = String(values[item.key]);
    const num = document.createElement('span');
    num.className = 'set-num';
    num.textContent = String(values[item.key]);
    range.addEventListener('input', () => {
      const next = Number(range.value);
      num.textContent = String(next);
      set(item.key, next);
    });
    wrap.append(range, num);
    return wrap;
  }

  if (item.type === 'select') {
    const select = document.createElement('select');
    select.className = 'set-select';
    for (const [value, text] of item.options ?? []) {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = text;
      if (String(values[item.key]) === value) option.selected = true;
      select.append(option);
    }
    select.addEventListener('change', () => set(item.key, select.value));
    wrap.append(select);
    return wrap;
  }

  // bool
  const box = document.createElement('input');
  box.type = 'checkbox';
  box.className = 'set-check';
  box.checked = values[item.key] === true;
  box.addEventListener('change', () => set(item.key, box.checked));
  wrap.append(box);
  return wrap;
}

let panel: HTMLElement | null = null;
let activeGroup = '常用';
let query = '';

function matches(item: SettingItem): boolean {
  if (query.length === 0) return true;
  const q = query.toLowerCase();
  return item.label.toLowerCase().includes(q) || item.key.toLowerCase().includes(q) || item.group.includes(q);
}

function rowsFor(): SettingItem[] {
  if (query.length > 0) return SCHEMA.filter(matches);
  if (activeGroup === '常用') return SCHEMA.filter((item) => COMMON.includes(item.key));
  return SCHEMA.filter((item) => item.group === activeGroup);
}

function renderPanel(): void {
  if (panel === null) return;
  // 闭包里无法沿用外层的 null 收窄，先取到局部常量
  const host: HTMLElement = panel;
  const tree = host.querySelector('.set-tree') as HTMLElement;
  const list = host.querySelector('.set-list') as HTMLElement;

  tree.replaceChildren();
  for (const group of GROUPS) {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = `set-group${activeGroup === group && query.length === 0 ? ' on' : ''}`;
    button.textContent = group;
    button.addEventListener('click', () => {
      activeGroup = group;
      query = '';
      const input = host.querySelector('.set-search') as HTMLInputElement | null;
      if (input !== null) input.value = '';
      renderPanel();
    });
    tree.append(button);
  }

  list.replaceChildren();
  const rows = rowsFor();
  if (rows.length === 0) {
    const empty = document.createElement('p');
    empty.className = 'set-empty';
    empty.textContent = '没有匹配的设置';
    list.append(empty);
    return;
  }
  for (const item of rows) {
    const row = document.createElement('div');
    row.className = 'set-row';
    const text = document.createElement('div');
    text.className = 'set-text';
    text.innerHTML = `<div class="set-label">${label(item)}</div><div class="set-key">${item.key}</div>`;
    row.append(text, makeControl(item));
    list.append(row);
  }
}

function buildPanel() {
  const overlay = document.createElement('div');
  overlay.className = 'set-overlay';
  overlay.hidden = true;

  const box = document.createElement('div');
  box.className = 'set-panel';
  box.setAttribute('role', 'dialog');
  box.setAttribute('aria-label', '设置');

  const head = document.createElement('div');
  head.className = 'set-head';
  const title = document.createElement('span');
  title.textContent = '设置';
  const close = document.createElement('button');
  close.type = 'button';
  close.className = 'ghost icon';
  close.textContent = '✕';
  close.title = '关闭（Esc）';
  close.addEventListener('click', () => hide());
  head.append(title, close);

  const search = document.createElement('input');
  search.className = 'set-search';
  search.type = 'search';
  search.placeholder = '搜索设置…';
  search.addEventListener('input', () => {
    query = search.value.trim();
    renderPanel();
  });

  const body = document.createElement('div');
  body.className = 'set-body';
  const tree = document.createElement('nav');
  tree.className = 'set-tree';
  const list = document.createElement('div');
  list.className = 'set-list';
  body.append(tree, list);

  box.append(head, search, body);
  overlay.append(box);
  overlay.addEventListener('click', (event) => {
    if (event.target === overlay) hide();
  });
  document.body.append(overlay);
  panel = overlay;
  renderPanel();
}

export function show() {
  if (panel === null) buildPanel();
  renderPanel();
  if (panel !== null) panel.hidden = false;
}

export function hide() {
  if (panel !== null) panel.hidden = true;
}

export function isOpen() {
  return panel !== null && panel.hidden === false;
}

export function toggle() {
  if (isOpen()) hide();
  else show();
}

/** 初始化：应用一次变量，绑定按钮与快捷键 */
export function init() {
  apply();
  document.getElementById('settingsBtn')?.addEventListener('click', () => show());
  document.addEventListener('keydown', (event) => {
    if ((event.ctrlKey || event.metaKey) && event.key === ',') {
      event.preventDefault();
      toggle();
      return;
    }
    if (event.key === 'Escape' && isOpen()) hide();
  });
}

export { SCHEMA as SETTINGS_SCHEMA, optionText };
