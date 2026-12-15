/**
 * DOM 取用小工具：把「按 id 取元素」的 null 检查收在类型层，而不是散在业务代码里。
 *
 * 为什么 `byId` 直接抛错而不是返回 `T | null`：整个应用只有一份 index.html，
 * 缺 id 属于启动期就该暴露的编程错误（浏览器会在第一次调用时立刻指出缺哪个），
 * 若返回可空，50 多处调用就都要写 `?.` 或 `!`，噪音远大于保护。
 */

/** 按 id 取元素；返回类型由调用方指定（HTMLInputElement / HTMLSelectElement …） */
export function byId<T extends HTMLElement = HTMLElement>(id: string): T {
  const node = document.getElementById(id);
  if (node === null) throw new Error(`页面缺少元素 #${id}`);
  return node as unknown as T;
}

/** 按选择器取单个元素，可指定根节点与元素类型 */
export function qs<T extends Element = HTMLElement>(
  selector: string,
  root: ParentNode = document,
): T | null {
  return root.querySelector<T>(selector);
}

/** 按选择器取全部元素为数组（可直接 for...of / map） */
export function qsa<T extends Element = HTMLElement>(
  selector: string,
  root: ParentNode = document,
): T[] {
  return Array.from(root.querySelectorAll<T>(selector));
}

/**
 * 事件委托的统一入口：把 `event.target` 收窄成 Element 后再 closest。
 * target 为 null（合成事件、窗口外）时按「点在空白处」处理，返回 null。
 */
export function closest(event: Event, selector: string): HTMLElement | null {
  const target = event.target;
  return target instanceof Element ? (target.closest(selector) as HTMLElement | null) : null;
}

/** 取 dataset 的必填字段（缺失时给空串，调用方按空串处理） */
export function dataOf(node: HTMLElement | null, key: string): string {
  if (node === null) return '';
  return node.dataset[key] ?? '';
}
