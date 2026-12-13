/**
 * 查找/替换面板。只管 DOM 与事件，匹配逻辑在 search.js，跳转逻辑在 code-editor。
 *
 * 为什么不用 `<dialog>` / 原生 find：原生 find 依赖 DOM 文本，虚拟化下窗口外
 * 的行不存在；`<dialog>` 会抢焦点并盖住编辑器，而这里要的是「编辑时随手开、
 * 不打断输入」的条状面板。
 */
export function createFindBar(handlers) {
  const el = document.createElement('div');
  el.className = 'find-bar';
  el.hidden = true;

  // ── 查找行 ──
  const findRow = document.createElement('div');
  findRow.className = 'find-row';

  const input = document.createElement('input');
  input.className = 'find-input';
  input.type = 'text';
  input.placeholder = '查找';
  input.setAttribute('aria-label', '查找');

  const count = document.createElement('span');
  count.className = 'find-count';
  count.textContent = '';

  const btnPrev = button('↑', '上一个（Shift+F3）');
  const btnNext = button('↓', '下一个（F3）');
  const btnCase = button('Aa', '区分大小写');
  const btnWord = button('ab', '全词匹配');
  const btnRegex = button('.*', '正则表达式');
  const btnClose = button('×', '关闭（Esc）');

  findRow.append(input, count, btnPrev, btnNext, btnCase, btnWord, btnRegex, btnClose);

  // ── 替换行（Ctrl+H 才显示）──
  const replaceRow = document.createElement('div');
  replaceRow.className = 'find-row';
  replaceRow.hidden = true;

  const replaceInput = document.createElement('input');
  replaceInput.className = 'find-input';
  replaceInput.type = 'text';
  replaceInput.placeholder = '替换为';
  replaceInput.setAttribute('aria-label', '替换为');

  const btnReplace = button('替换', '替换当前匹配');
  const btnReplaceAll = button('全部', '替换全部');

  replaceRow.append(replaceInput, btnReplace, btnReplaceAll);

  // ── 跳转行（Ctrl+G）：用面板而不是 window.prompt ──
  // prompt 是原生对话框，在 WebView / 自动化环境里会卡住整页
  const gotoRow = document.createElement('div');
  gotoRow.className = 'find-row';
  gotoRow.hidden = true;

  const gotoInput = document.createElement('input');
  gotoInput.className = 'find-input';
  gotoInput.type = 'text';
  gotoInput.placeholder = '行号';
  gotoInput.setAttribute('aria-label', '跳转到行号');

  const gotoLabel = document.createElement('span');
  gotoLabel.className = 'find-count';
  gotoLabel.textContent = '行';

  gotoRow.append(gotoInput, gotoLabel);

  const hint = document.createElement('div');
  hint.className = 'find-hint';
  hint.hidden = true;

  el.append(findRow, replaceRow, gotoRow, hint);

  // ── 事件 ──
  let queryTimer = 0;

  input.addEventListener('input', () => {
    window.clearTimeout(queryTimer);
    queryTimer = window.setTimeout(() => {
      hint.hidden = true;
      handlers.onQuery?.(input.value, options());
    }, 200);
  });

  input.addEventListener('keydown', (event) => {
    // 焦点在输入框里时 F3 不会冒泡到编辑器，必须在这里也处理
    if (event.key === 'F3') {
      event.preventDefault();
      handlers.onStep?.(event.shiftKey ? -1 : 1);
      return;
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      handlers.onStep?.(event.shiftKey ? -1 : 1);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      handlers.onClose?.();
    }
  });

  replaceInput.addEventListener('keydown', (event) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      handlers.onReplace?.(replaceInput.value);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      handlers.onClose?.();
    }
  });

  gotoInput.addEventListener('keydown', (event) => {
    if (event.key === 'Enter') {
      event.preventDefault();
      handlers.onGoto?.(gotoInput.value);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      handlers.onClose?.();
    }
  });

  btnPrev.addEventListener('click', () => handlers.onStep?.(-1));
  btnNext.addEventListener('click', () => handlers.onStep?.(1));
  btnClose.addEventListener('click', () => handlers.onClose?.());
  btnReplace.addEventListener('click', () => handlers.onReplace?.(replaceInput.value));
  btnReplaceAll.addEventListener('click', () => handlers.onReplaceAll?.(replaceInput.value));

  /** @type {Array<[HTMLButtonElement, string]>} */
  const toggles = [
    [btnCase, 'caseSensitive'],
    [btnWord, 'wholeWord'],
    [btnRegex, 'regex'],
  ];
  for (const [btn, key] of toggles) {
    btn.addEventListener('click', () => {
      btn.classList.toggle('on');
      hint.hidden = true;
      handlers.onQuery?.(input.value, options());
      input.focus();
    });
  }

  function options() {
    return {
      caseSensitive: btnCase.classList.contains('on'),
      wholeWord: btnWord.classList.contains('on'),
      regex: btnRegex.classList.contains('on'),
    };
  }

  return {
    el,
    isOpen: () => el.hidden === false,
    /** @param {'find'|'replace'|'goto'} mode */
    open(mode) {
      findRow.hidden = mode === 'goto';
      replaceRow.hidden = mode !== 'replace';
      gotoRow.hidden = mode !== 'goto';
      el.hidden = false;
      const target = mode === 'goto' ? gotoInput : input;
      target.focus();
      target.select();
    },
    close() {
      el.hidden = true;
      hint.hidden = true;
    },
    focusInput: () => input.focus(),
    query: () => input.value,
    replacement: () => replaceInput.value,
    options,
    /** 显示「3/17」；total 为 0 时显示「无结果」 */
    setCount(current, total) {
      count.textContent = total === 0 ? (input.value === '' ? '' : '无结果') : `${current}/${total}`;
      count.classList.toggle('empty', total === 0 && input.value !== '');
    },
    /** 正则语法错误等提示 */
    warn(message) {
      hint.textContent = message;
      hint.hidden = false;
    },
  };

  function button(label, title) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'find-btn';
    btn.textContent = label;
    btn.title = title;
    return btn;
  }
}
