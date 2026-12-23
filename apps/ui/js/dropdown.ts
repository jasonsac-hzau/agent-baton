/**
 * 统一下拉选择控件：把原生 <select> 升级为与主界面模型选择器一致的自定义弹层。
 *
 * 保留原生 select 作为值存储与 change 事件源，因此现有表单读取与事件绑定无需改动。
 * 所有设置页下拉（通用设置、提供商、协议、当前模型）共用同一套视觉与交互。
 */

import { icon } from './icons.js';
import { esc } from './util.js';

let nextSelectId = 0;

export function closeDropdowns(except: HTMLElement | null = null): void {
  closeMenus(except);
}

export function updateDropdownDirection(wrapper: HTMLElement, minSpace = 240): void {
  const trigger = wrapper.querySelector<HTMLElement>('.ui-select-trigger') ?? wrapper;
  const rect = trigger.getBoundingClientRect();
  const below = window.innerHeight - rect.bottom;
  const above = rect.top;
  wrapper.classList.toggle('drop-up', below < minSpace && above > below);
}

function closeMenus(except: HTMLElement | null = null): void {
  document.querySelectorAll<HTMLElement>('.ui-select.open, .ui-multiselect.open').forEach((item) => {
    if (item === except) return;
    item.classList.remove('open');
    item.querySelector<HTMLElement>('.ui-select-menu')?.setAttribute('hidden', '');
    item.querySelector<HTMLElement>('.ui-select-trigger')?.setAttribute('aria-expanded', 'false');
  });
}

let globalBound = false;

function bindGlobal(): void {
  if (globalBound) return;
  globalBound = true;
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target === null || target.closest('.ui-select') === null) {
      if (target === null || target.closest('.ui-multiselect') === null) closeMenus();
    }
  });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') closeMenus();
  });
}

function rebuildOptions(select: HTMLSelectElement, menu: HTMLElement): void {
  const rows: string[] = [];
  for (const option of Array.from(select.options)) {
    const value = option.value;
    const selected = option.selected;
    const disabled = option.disabled;
    rows.push(`<button class="ui-select-option${selected ? ' selected' : ''}" type="button" role="option" aria-selected="${selected}" data-ui-select-value="${esc(value)}"${disabled ? ' disabled' : ''}>
      <span class="ui-select-option-label">${esc(option.textContent ?? '')}</span>
      ${selected ? icon('check', 14, 'ui-select-check') : ''}
    </button>`);
  }
  menu.innerHTML = rows.length > 0 ? rows.join('') : '<div class="ui-select-empty">—</div>';
}

function syncSelect(select: HTMLSelectElement, wrapper: HTMLElement, trigger: HTMLButtonElement, label: HTMLElement, menu: HTMLElement): void {
  const selected = select.options[select.selectedIndex];
  label.textContent = selected?.textContent?.trim() || '—';
  trigger.disabled = select.disabled;
  wrapper.classList.toggle('disabled', select.disabled);
  rebuildOptions(select, menu);
}

function upgrade(select: HTMLSelectElement): void {
  if (select.dataset.uiSelect === '1') {
    const wrapper = select.closest<HTMLElement>('.ui-select');
    if (wrapper !== null) {
      const trigger = wrapper.querySelector<HTMLButtonElement>('.ui-select-trigger');
      const label = wrapper.querySelector<HTMLElement>('.ui-select-label');
      const menu = wrapper.querySelector<HTMLElement>('.ui-select-menu');
      if (trigger !== null && label !== null && menu !== null) syncSelect(select, wrapper, trigger, label, menu);
    }
    return;
  }
  select.dataset.uiSelect = '1';
  const id = select.id || `ui-select-${++nextSelectId}`;
  const wrapper = document.createElement('div');
  wrapper.className = 'ui-select';
  wrapper.dataset.uiSelectFor = id;
  select.parentNode?.insertBefore(wrapper, select);
  wrapper.appendChild(select);
  select.classList.add('ui-select-native');
  select.setAttribute('aria-hidden', 'true');
  select.tabIndex = -1;

  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'ui-select-trigger';
  trigger.setAttribute('aria-haspopup', 'listbox');
  trigger.setAttribute('aria-expanded', 'false');
  trigger.innerHTML = `<span class="ui-select-label"></span><span class="ui-select-chev" aria-hidden="true">${icon('chevron-down', 14)}</span>`;
  const menu = document.createElement('div');
  menu.className = 'ui-select-menu';
  menu.setAttribute('role', 'listbox');
  menu.hidden = true;
  wrapper.appendChild(trigger);
  wrapper.appendChild(menu);

  const label = trigger.querySelector<HTMLElement>('.ui-select-label') ?? trigger;
  syncSelect(select, wrapper, trigger, label, menu);

  trigger.addEventListener('click', (event) => {
    event.stopPropagation();
    if (select.disabled) return;
    const opening = !wrapper.classList.contains('open');
    closeMenus(opening ? wrapper : null);
    if (opening) updateDropdownDirection(wrapper);
    wrapper.classList.toggle('open', opening);
    menu.hidden = !opening;
    trigger.setAttribute('aria-expanded', String(opening));
  });
  menu.addEventListener('click', (event) => {
    const option = event.target instanceof Element ? event.target.closest<HTMLButtonElement>('[data-ui-select-value]') : null;
    if (option === null || option.disabled) return;
    event.stopPropagation();
    const value = option.dataset.uiSelectValue ?? '';
    if (select.value !== value) {
      select.value = value;
      select.dispatchEvent(new Event('change', { bubbles: true }));
    }
    closeMenus();
    // 重新渲染可能导致原节点被替换；只在仍连接文档时同步。
    if (wrapper.isConnected) syncSelect(select, wrapper, trigger, label, menu);
  });
  select.addEventListener('change', () => {
    if (wrapper.isConnected) syncSelect(select, wrapper, trigger, label, menu);
  });
}

/** 在 root 内升级/同步全部原生 select。应在动态 innerHTML 渲染后调用。 */
export function enhanceSelects(root: ParentNode = document): void {
  bindGlobal();
  root.querySelectorAll<HTMLSelectElement>('select').forEach((select) => {
    if (!select.classList.contains('ui-select-native') || select.closest('.ui-select') === null) upgrade(select);
    else upgrade(select);
  });
}

/** 只同步某个自定义 select 的选项/标签（不离开弹层）。 */
export function refreshSelect(select: HTMLSelectElement | null): void {
  if (select === null || !select.classList.contains('ui-select-native')) return;
  upgrade(select);
}
