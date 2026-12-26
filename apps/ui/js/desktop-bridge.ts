/**
 * 桌面壳（Wails v3）桥接：/wails/runtime.js 的窗口控制与事件 API 访问。
 *
 * 浏览器 `baton serve` 模式下不加载此运行时，所有函数退化或返回 null，
 * 因此调用方必须用 isDesktop() 或返回值守卫。
 */

import { isDesktop } from './api.js';
import { byId } from './dom.js';

export interface WailsRuntime {
  Events: {
    On(name: string, callback: (event: any) => void): () => void;
  };
  Window: {
    Minimise(): Promise<void>;
    ToggleMaximise(): Promise<void>;
    IsMaximised(): Promise<boolean>;
    Close(): Promise<void>;
  };
}

let runtimePromise: Promise<WailsRuntime | null> | null = null;

/** 动态加载 Wails 运行时（仅桌面端；加载失败返回 null，不抛错）。 */
export function loadWailsRuntime(): Promise<WailsRuntime | null> {
  if (runtimePromise !== null) return runtimePromise;
  runtimePromise = (async () => {
    if (!isDesktop()) return null;
    try {
      const spec = '/wails/runtime.js';
      const mod = (await import(/* @vite-ignore */ spec)) as Partial<WailsRuntime> | null;
      if (mod === null || mod.Events === undefined || mod.Window === undefined) return null;
      return mod as WailsRuntime;
    } catch {
      return null;
    }
  })();
  return runtimePromise;
}

let chromeInitialized = false;

/**
 * 初始化无边框窗口标题栏：显示 ZCode 风格窗口控制按钮并绑定 Wails 窗口 API。
 * 最小化 = 挂到后台（任务栏），最大化/还原 = ToggleMaximise，关闭 = 走壳的 WM_CLOSE
 * 拦截（隐藏到托盘，托盘/快捷键/重复启动再唤出）。
 */
export async function initWindowChrome(): Promise<void> {
  if (chromeInitialized || !isDesktop()) return;
  chromeInitialized = true;
  document.body.classList.add('is-desktop');
  const controls = byId<HTMLElement>('windowControls');
  const runtime = await loadWailsRuntime();
  if (runtime === null) return;
  controls.hidden = false;

  const minBtn = byId<HTMLButtonElement>('winMinBtn');
  const maxBtn = byId<HTMLButtonElement>('winMaxBtn');
  const closeBtn = byId<HTMLButtonElement>('winCloseBtn');
  const titlebar = byId<HTMLElement>('titlebar');

  const syncMaxState = async (): Promise<void> => {
    let maximized = false;
    try {
      maximized = await runtime.Window.IsMaximised();
    } catch {
      return;
    }
    maxBtn.classList.toggle('maximized', maximized);
    maxBtn.dataset.maximized = maximized ? 'true' : 'false';
    const label = maximized ? '还原窗口' : '最大化窗口';
    maxBtn.title = label;
    maxBtn.setAttribute('aria-label', label);
  };

  const toggleMaximize = (): void => {
    void runtime.Window.ToggleMaximise().then(syncMaxState).catch(() => {});
  };

  minBtn.addEventListener('click', () => {
    // 挂到后台：最小化到任务栏；托盘常驻仍由 Ctrl+Shift+B / 重复启动唤回。
    void runtime.Window.Minimise();
  });
  maxBtn.addEventListener('click', toggleMaximize);
  closeBtn.addEventListener('click', () => {
    // Wails Window.Close 在 Windows 上发送 WM_CLOSE，壳的 WndProcInterceptor 会隐藏到托盘。
    void runtime.Window.Close();
  });
  titlebar.addEventListener('dblclick', (event) => {
    const target = event.target instanceof Element ? event.target : null;
    if (target !== null && target.closest('button') !== null) return;
    toggleMaximize();
  });
  window.addEventListener('resize', () => { void syncMaxState(); });
  await syncMaxState();
}
