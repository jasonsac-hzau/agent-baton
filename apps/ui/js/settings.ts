/**
 * 设置：定义表驱动设置页，改值写入 localStorage 并即时应用 CSS 变量。
 *
 * 存储键沿用 `baton:settings:v1`；只存本机浏览器偏好，不经过后端。
 */

const STORE_KEY = 'baton:settings:v1';

export interface SettingItem {
  key: string;
  group: string;
  label: string;
  desc?: string;
  type: 'range' | 'select' | 'bool';
  def: string | number | boolean;
  min?: number;
  max?: number;
  step?: number;
  unit?: string;
  cssVar?: string;
  options?: Array<[string, string]>;
}

export const GROUPS = ['常用', '聊天', '编辑器', '文件树', '预览', '行为'];

export const SCHEMA: SettingItem[] = [
  {
    key: 'startModule', group: '常用', label: '启动页', desc: '打开应用时默认停留的功能模块',
    type: 'select', def: 'harness',
    options: [['harness', 'Harness 消息'], ['route', '路由推荐'], ['workspaces', '外部工作区']],
  },
  { key: 'sidebarOpen', group: '常用', label: '侧栏默认展开', type: 'bool', def: true },
  {
    key: 'chat.fontSize', group: '聊天', label: '字号', desc: '11–18 px',
    type: 'range', min: 11, max: 18, step: 1, def: 14, unit: 'px', cssVar: '--fs-chat',
  },
  {
    key: 'chat.style', group: '聊天', label: '消息样式', desc: '气泡贴合 ChatGPT 风格；扁平更接近原控制台',
    type: 'select', def: 'bubble',
    options: [['bubble', '气泡'], ['flat', '扁平（色条）']],
  },
  {
    key: 'editor.fontSize', group: '编辑器', label: '字号', desc: '10–22 px',
    type: 'range', min: 10, max: 22, step: 1, def: 13, unit: 'px', cssVar: '--fs-editor',
  },
  {
    key: 'editor.lineHeight', group: '编辑器', label: '行高', desc: '0 = 自动（字号 × 1.5）',
    type: 'range', min: 0, max: 34, step: 1, def: 0, unit: 'px', cssVar: '--lh-editor',
  },
  {
    key: 'editor.fontFamily', group: '编辑器', label: '字体',
    type: 'select', def: 'Consolas', cssVar: '--font-editor',
    options: [
      ['Consolas', 'Consolas'],
      ['Cascadia Mono', 'Cascadia Mono'],
      ['JetBrains Mono', 'JetBrains Mono'],
      ['Fira Code', 'Fira Code'],
      ['ui-monospace', '系统等宽'],
    ],
  },
  {
    key: 'editor.tabSize', group: '编辑器', label: 'Tab 宽度',
    type: 'select', def: '2', cssVar: '--tab-size',
    options: [['2', '2 空格'], ['4', '4 空格']],
  },
  { key: 'editor.wrap', group: '编辑器', label: '自动换行', type: 'bool', def: false },
  {
    key: 'tree.fontSize', group: '文件树', label: '字号', desc: '10–16 px',
    type: 'range', min: 10, max: 16, step: 0.5, def: 12, unit: 'px', cssVar: '--fs-tree',
  },
  {
    key: 'tree.icons', group: '文件树', label: '图标主题',
    type: 'select', def: 'mono',
    options: [['mono', '单色（VSCode）'], ['char', '字符']],
  },
  {
    key: 'preview.mdDefault', group: '预览', label: 'Markdown 默认',
    type: 'select', def: 'preview',
    options: [['preview', '预览'], ['edit', '编辑']],
  },
  { key: 'behavior.confirmSave', group: '行为', label: '保存前确认', type: 'bool', def: false },
  { key: 'behavior.confirmSwitch', group: '行为', label: '切文件提示未保存', type: 'bool', def: true },
];

type SettingValues = Record<string, string | number | boolean>;

function defaults(): SettingValues {
  const out: SettingValues = {};
  for (const item of SCHEMA) out[item.key] = item.def;
  return out;
}

function readValues(): SettingValues {
  try {
    const raw = JSON.parse(localStorage.getItem(STORE_KEY) || '{}') as Record<string, string | number | boolean>;
    const out = defaults();
    for (const key of Object.keys(raw)) out[key] = raw[key] as string | number | boolean;
    return out;
  } catch {
    return defaults();
  }
}

let values: SettingValues = readValues();

export function get(key: string): any {
  return values[key];
}

export function set(key: string, next: unknown): unknown {
  values[key] = next as string | number | boolean;
  try {
    localStorage.setItem(STORE_KEY, JSON.stringify(values));
  } catch {
    /* 隐私模式下不持久化 */
  }
  apply();
  return next;
}

/** 写 CSS 变量与 data 属性；字体族拼引号，行高 0 表示自动 */
export function apply(): void {
  const root = document.documentElement;
  for (const item of SCHEMA) {
    if (item.cssVar === undefined) continue;
    const value = values[item.key];
    if (item.key === 'editor.fontFamily') {
      root.style.setProperty(item.cssVar, `"${String(value)}", ui-monospace, monospace`);
    } else if (item.key === 'editor.lineHeight' && Number(value) === 0) {
      const size = Number(values['editor.fontSize'] ?? 13);
      root.style.setProperty(item.cssVar, `${Math.round(size * 1.5)}px`);
    } else if (item.key === 'editor.tabSize' || item.key === 'chat.fontSize' || item.key === 'editor.fontSize') {
      root.style.setProperty(item.cssVar, item.unit === undefined ? String(value) : `${String(value)}${item.unit}`);
    } else {
      root.style.setProperty(item.cssVar, item.unit === undefined ? String(value) : `${String(value)}${item.unit}`);
    }
  }
  document.body.dataset.chatStyle = String(values['chat.style'] ?? 'bubble');
}

function optionText(item: SettingItem, value: unknown): string {
  const hit = (item.options ?? []).find(([optionValue]) => optionValue === String(value));
  return hit === undefined ? String(value) : hit[1];
}

export function renderSettingsPage(container: HTMLElement): void {
  container.innerHTML = GROUPS.map((group) => {
    const items = SCHEMA.filter((item) => item.group === group);
    if (items.length === 0) return '';
    return `
      <section class="set-group" data-settings-group="${group}">
        <h2>${group}</h2>
        <div class="set-card card">
          ${items.map((item) => {
            const value = values[item.key];
            let control = '';
            if (item.type === 'bool') {
              control = `<button class="toggle${value ? ' on' : ''}" type="button" role="switch" aria-checked="${value === true}" data-toggle="${item.key}" aria-label="${item.label}"><i></i></button>`;
            } else if (item.type === 'range') {
              control = `<input type="range" min="${item.min}" max="${item.max}" step="${item.step}" value="${String(value)}" data-range="${item.key}" data-unit="${item.unit ?? ''}" aria-label="${item.label}"><span class="range-val" data-range-val="${item.key}">${String(value)}${item.unit ?? ''}</span>`;
            } else {
              const options = (item.options ?? []).map(([optionValue, text]) => `<option value="${optionValue}"${optionValue === String(value) ? ' selected' : ''}>${text}</option>`).join('');
              control = `<select class="set-select" data-select="${item.key}" aria-label="${item.label}">${options}</select>`;
            }
            return `
              <div class="set-row">
                <div class="set-text">
                  <span class="set-label">${item.label}</span>
                  ${item.desc ? `<span class="set-desc">${item.desc}</span>` : ''}
                </div>
                <div class="set-ctl">${control}</div>
              </div>`;
          }).join('')}
        </div>
      </section>`;
  }).join('');
}

export function bindSettingsPage(container: HTMLElement, onChange?: (key: string, value: string | number | boolean) => void): void {
  container.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target.closest('[data-toggle]') : null;
    if (target === null) return;
    const key = target.getAttribute('data-toggle');
    if (key === null) return;
    const next = !values[key];
    values[key] = next;
    target.classList.toggle('on', next);
    target.setAttribute('aria-checked', String(next));
    try { localStorage.setItem(STORE_KEY, JSON.stringify(values)); } catch { /* ignore */ }
    apply();
    onChange?.(key, next);
  });

  container.addEventListener('input', (event) => {
    const target = event.target;
    if (!(target instanceof HTMLInputElement)) return;
    const key = target.getAttribute('data-range');
    if (key === null) return;
    const next = Number(target.value);
    values[key] = next;
    const label = container.querySelector(`[data-range-val="${key}"]`);
    if (label !== null) label.textContent = `${next}${target.getAttribute('data-unit') ?? ''}`;
    try { localStorage.setItem(STORE_KEY, JSON.stringify(values)); } catch { /* ignore */ }
    apply();
    onChange?.(key, next);
  });

  container.addEventListener('change', (event) => {
    const target = event.target;
    if (!(target instanceof HTMLSelectElement)) return;
    const key = target.getAttribute('data-select');
    if (key === null) return;
    values[key] = target.value;
    try { localStorage.setItem(STORE_KEY, JSON.stringify(values)); } catch { /* ignore */ }
    apply();
    onChange?.(key, target.value);
  });
}

export { optionText };
