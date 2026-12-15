/**
 * 命令注册表 + 键位表。
 *
 * 为什么收敛到一处：现在有 4 个文件各自 `addEventListener('keydown')`
 * （app.js / workbench.js / settings.js / 编辑器内核），谁处理了 Ctrl+X 说不清，
 * 也没法给命令面板复用。这里一张表同时供键盘分发与命令面板使用。
 *
 * `when` 是守卫条件，P2 只有 'editor'（焦点在编辑器内）。后续加 'findOpen'
 * （查找框打开时 Ctrl+F 不再重新打开）等。
 */

/** 'Ctrl+Shift+Z' → { key:'z', ctrl:true, shift:true, alt:false } */
function parseCombo(combo) {
  const parts = combo.split('+').map((p) => p.trim()).filter((p) => p !== '');
  const key = (parts.pop() ?? '').toLowerCase();
  return {
    key,
    ctrl: parts.some((p) => p.toLowerCase() === 'ctrl'),
    shift: parts.some((p) => p.toLowerCase() === 'shift'),
    alt: parts.some((p) => p.toLowerCase() === 'alt'),
  };
}

/**
 * 键位显示：面板里给人看的那一份。
 * 必须与 parseCombo 用同一张表——两处各写一份，迟早出现「面板写着 Ctrl+F、
 * 实际按的是 F3」这种自相矛盾的说明。
 */
const KEY_LABELS = {
  arrowup: '↑',
  arrowdown: '↓',
  arrowleft: '←',
  arrowright: '→',
  enter: 'Enter',
  escape: 'Esc',
  tab: 'Tab',
  ' ': 'Space',
};

export function displayCombo(combo) {
  return combo
    .split('+')
    .map((part) => {
      const text = part.trim();
      if (text === '') return '';
      const lower = text.toLowerCase();
      if (lower === 'ctrl' || lower === 'control') return 'Ctrl';
      if (lower === 'shift') return 'Shift';
      if (lower === 'alt') return 'Alt';
      if (lower === 'meta') return 'Meta';
      if (KEY_LABELS[lower] !== undefined) return KEY_LABELS[lower];
      return text.length === 1 ? text.toUpperCase() : text;
    })
    .filter((text) => text !== '')
    .join('+');
}

interface CommandSpec {
  id: string;
  run: (ctx?: unknown) => void;
  when?: string;
  title?: string;
  hidden?: boolean;
}

interface Binding {
  key: string;
  ctrl: boolean;
  shift: boolean;
  alt: boolean;
  id: string;
  combo: string;
}

interface CommandListItem {
  id: string;
  title: string;
  keys: string[];
}

export function createCommands() {
  const specs = new Map<string, CommandSpec>();
  const bindings: Binding[] = [];

  const api = {
    /**
     * title 是命令面板里的可读名；hidden 表示不进面板（例如面板自己）
     */
    register(id: string, spec: Omit<CommandSpec, 'id'>) {
      specs.set(id, { ...spec, id });
      return api;
    },
    /** 绑定键位；同一命令可绑多个键 */
    bind(combo: string, id: string) {
      bindings.push({ ...parseCombo(combo), id, combo });
      return api;
    },
    ids: (): string[] => [...specs.keys()],

    /** 某个命令的所有键位（已格式化），面板右侧那一列 */
    keysFor(id: string): string[] {
      return bindings.filter((b) => b.id === id).map((b) => displayCombo(b.combo));
    },

    /**
     * 命令面板的数据源：按注册顺序，过滤掉 hidden 与 when 不匹配的。
     * `when` 为 undefined 表示任何上下文都能跑。
     */
    list(ctx?: { when?: string }): CommandListItem[] {
      const when = ctx?.when;
      return [...specs.values()]
        .filter((spec) => spec.hidden !== true)
        .filter((spec) => spec.when === undefined || when === undefined || spec.when === when)
        .map((spec) => ({
          id: spec.id,
          title: spec.title ?? spec.id,
          keys: api.keysFor(spec.id),
        }));
    },

    run(id: string, ctx?: { when?: string }): boolean {
      const spec = specs.get(id);
      if (spec === undefined) return false;
      if (spec.when !== undefined && ctx?.when !== spec.when) return false;
      spec.run(ctx);
      return true;
    },

    /**
     * 无条件执行——给命令面板用。
     * 面板打开时焦点在面板输入框里，`when: 'editor'` 的守卫必然不满足；
     * 若走 run() 则面板里点什么都静默无效。守卫是给键盘分发用的，
     * 面板本身就是「用户显式选了一个命令」，不需要再判上下文。
     */
    execute(id: string): boolean {
      const spec = specs.get(id);
      if (spec === undefined) return false;
      spec.run();
      return true;
    },

    /**
     * 按事件查键位并执行。
     * @returns {boolean} true 表示已处理，调用方应 preventDefault
     */
    handle(event: KeyboardEvent, ctx?: { when?: string }): boolean {
      // 合成事件（CDP/自动化注入）可能不带 altKey/shiftKey，undefined 会让
      // `false !== undefined` 判为不匹配——必须强制布尔化
      const ctrl = !!(event.ctrlKey || event.metaKey);
      const shift = !!event.shiftKey;
      const alt = !!event.altKey;
      const key = typeof event.key === 'string' ? event.key.toLowerCase() : '';
      for (const b of bindings) {
        if (b.key !== key) continue;
        if (b.ctrl !== ctrl) continue;
        if (b.shift !== shift) continue;
        if (b.alt !== alt) continue;
        const spec = specs.get(b.id);
        if (spec === undefined) continue;
        if (spec.when !== undefined && ctx?.when !== spec.when) continue;
        spec.run(ctx);
        return true;
      }
      return false;
    },
  };

  return api;
}
