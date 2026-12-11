# 工作台布局与编辑器（V2：IDE 式四栏）

| 项 | 内容 |
| --- | --- |
| 文档编号 | D-004 |
| 版本 | **V2.0**（V1 的「右侧单栏工作台」作废） |
| 状态 | 待决策 |
| 日期 | 2026-12-09 |
| 依赖 | `../01-plan/PROJECT-PLAN.md`、`../../apps/ui/style.css` |

**目标**：把 Baton 从「聊天控制台」改成「IDE 工作台 + 聊天侧栏」——文件树在左、预览居中、终端贴预览底部、智能体聊天在右，四条可拖分隔，文件可编辑并 Ctrl+S 保存。

## 0 与 V1 的差异

| 项 | V1（作废） | V2（本方案） |
| --- | --- | --- |
| 布局 | 会话 \| 聊天 \| 定位轨 \| 右侧工作台 | 文件树 \| 预览(+终端) \| 好友 \| 聊天 |
| 主次 | 聊天为主，文件为辅 | **文件为主，聊天为侧栏** |
| 拖动 | 仅右侧面板宽度 | **三条垂直分隔 + 一条水平分隔** |
| 文件 | 只读预览 | **可编辑、可保存** |

## 1 布局

```
┌─────────────────────────────────────────────────────────────────────┐
│ topbar：工作区选择 · 刷新 · 面板开关                                  │
├──────────┬─────────────────────────────┬──────────┬────────────────┤
│          │ 预览区                       │ 好友      │ 聊天流          │
│ 文件树    │ 面包屑 / 工具栏               │ 列表      │                │
│          │                             │          │                │
│ 240px    │ 编辑器（可编辑 + 行号）        │ 178px    │ 消息流          │
│ 可拖      │                             │ 可拖      │                │
│          ├─────────────────────────────┤          │                │
│          │ 终端（可折叠，上下可拖）       │          │                │
├──────────┴─────────────────────────────┴──────────┴────────────────┤
│ （无全局状态栏；终端高度记忆到本地）                                  │
└─────────────────────────────────────────────────────────────────────┘
```

**HTML 结构**：

```html
<main class="shell">
  <aside class="tree" id="tree"></aside>
  <section class="workarea">
    <div class="preview" id="preview"></div>
    <div class="splitter-h" id="splitTerm"></div>
    <div class="terminal" id="terminal" hidden></div>
  </section>
  <aside class="contacts" id="contacts"></aside>
  <section class="chat">
    <header class="chat-head"></header>
    <div class="stream" id="stream"></div>
    <footer class="composer"></footer>
  </section>
</main>
```

`workarea` 用 `grid-template-rows: minmax(0,1fr) 4px var(--term-h, 0px)`，终端开关时改 `--term-h`（0 / 220px）。

**分隔条**：三条垂直（树↔workarea、workarea↔contacts、contacts↔chat）+ 一条水平（预览↔终端）。统一 4px 热区、拖拽时 `cursor: col-resize/row-resize`、`pointerdown/move/up`。

**持久化**：所有宽度/高度存**百分比**（不是 px），窗口缩放不失真。三个垂直分隔各自维护「左侧 pane 占相邻两 pane 之和的比例」。

## 2 编辑与保存

### 2.1 编辑器技术选型

| 方案 | 实现 | 优点 | 缺点 | 结论 |
| --- | --- | --- | --- | --- |
| A | `<textarea>` + 行号 gutter | 稳、快、零坑 | 编辑时无高亮 | ❌ **已否决（12-10）** |
| B | textarea 透明叠加在高亮层上 | 有色 + 可编辑 | 滚动/字体对齐需像素级同步 | ❌ **已否决（12-10，实测错位 + 自检误杀）** |
| C | contenteditable 三层虚拟化 | 单层无对齐问题；虚拟化支持大文件 | 需自建撤销栈与选区模型 | ✅ **已采用（ADR-027）** |

**对本文初版判断的更正**：V2.0 原写「C 排除，因中文 IME 的 composition 事件极难处理」。实测相反——`compositionstart/end` 期间不动 DOM、结束后统一同步即可，中文输入正常。真正的代价是**撤销栈**：`replaceChildren` 重建 DOM 会清空浏览器原生撤销栈，必须自建事务（见 `EDITOR-CORE.md` §5）。叠层（B）反而先失败：Prism 每个 token span 的行内边界累积亚像素取整，两层宽度差可达几十像素；且原 `selfCheck` 在 1280×860 窗口把对齐正常的 `package.json` 误判为错位，失败即永久关高亮、无提示。

**B 的实现要点**：同一份文本喂给两个层，`<pre><code>` 负责显示、textarea 只留光标与选区（`color: transparent; caret-color: var(--text)`）；两层共用 `font-family/font-size/line-height/padding`，`scrollTop` 由 textarea 的 scroll 事件驱动 pre。

### 2.2 保存协议

```
PUT /api/v1/fs/write
{ workspace, path, text, ifMtime }
→ 200 { ok:true, mtime }
→ 409 { ok:false, error:{code:'BATON_E_STALE'}, current:{ text, mtime } }
→ 403 { ok:false, error:{code:'BATON_E_USAGE'} }   // 越界或只读
```

**`ifMtime` 是必须的**：文件可能被编辑器之外的东西改（agent 自己改代码、git checkout）。服务端比对 `stat.mtimeMs`，不一致返回 409。

**前端 409 处理**：三选一对话框——「覆盖」「重载（丢弃我的修改）」「另存为」。**不自动合并**，文本三路合并成本远超收益。

### 2.3 编辑态

| 行为 | 决策 |
| --- | --- |
| 保存快捷键 | `Ctrl+S`，拦截浏览器默认（`preventDefault`） |
| 脏标记 | 标签与面包屑显示 `●`，树节点加圆点 |
| 切换文件未保存 | **弹确认**（保存 / 丢弃 / 取消），不做静默暂存 |
| 外部改动检测 | 切回标签时比对 mtime，变了提示重载 |
| 只读文件 | `kind: binary/image/too-large` 一律只读，隐藏保存快捷键 |
| 关闭窗口 | `beforeunload` 提示未保存 |

### 2.4 可编辑的范围

只允许**文本类**（`kind === 'text'`）且 **≤ 2MB**。二进制、图片、超限文件统一只读——避免把编码问题带进保存链路。

UTF-8 假设：读时检测 BOM 并记录，写时按原编码回写；非 UTF-8（GBK 等）暂不支持编辑，标记为只读。

## 3 接口增补

在 V1 的 `/fs/list`、`/fs/read`、`/fs/raw` 之外新增：

```
PUT /api/v1/fs/write     → 见 §2.2
GET /api/v1/fs/stat?workspace=&path=  → { mtime, size, mode }   // 轮询外部改动
```

**安全不变**：`realpath` + 前缀校验，写路径额外校验「父目录存在且为目录」，拒绝写入符号链接目标。

## 4 面板开关

| 按钮 | 行为 |
| --- | --- |
| 文件树 | 折叠左侧栏（记忆状态） |
| 终端 | 切换 `--term-h`，首次打开自动 spawn shell |
| 聊天 | 折叠右侧两栏（好友 + 聊天一起收），给预览腾空间 |
| 全部 | 只留预览，接近全屏编辑 |

快捷键：`Ctrl+B` 树、`` Ctrl+` `` 终端、`Ctrl+Shift+C` 聊天。

## 5 定位轨的去留

原 26px minimap 绑在聊天流右边缘。V2 里聊天已是最右，**不再占独立列**，改为 `chat` 内部的绝对定位竖条（右贴边 6px），滚动同步逻辑不变。

## 6 分阶段

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| **M1** | 四栏骨架 + 三条分隔 + `/fs/list` + 虚拟树 + textarea 编辑 + Ctrl+S | 拖动不抖；保存后磁盘一致；`..` 越界 403 |
| **M2** | `/fs/read` 预览分发 + 高亮层叠加 + 409 冲突 | 代码/md/图片/PDF 正确；外部改动能提示 |
| **M3** | 终端插件 + vendor xterm + 水平分隔 | `git status` 彩色正常；高度可拖 |
| **M4** | 面板开关快捷键、面包屑、文件搜索、状态持久 | 刷新后布局还原 |

## 7 决策点（需拍板）

| # | 决策 | 推荐 | 备选 | 影响 |
| --- | --- | --- | --- | --- |
| 1 | 编辑时是否高亮 | **M1 先不做，M2 叠层补** | 直接上叠层 | 叠层有滚动同步坑，先跑通保存链路更稳 |
| 2 | 聊天区最小宽度 | **280px** | 240 / 320 | 太窄消息气泡折行严重 |
| 3 | 终端默认状态 | **关闭**（按需打开） | 默认展开 220px | 默认开会挤掉预览高度 |
| 4 | 未保存切换文件 | **弹确认** | 静默暂存到内存 | 静默暂存容易丢，用户以为存了 |
| 5 | 定位轨 | **保留**（贴聊天右缘） | 移除 | 长会话定位依赖它，移除是回退 |
| 6 | 窗口窄于 1000px | **自动折叠树 + 聊天** | 允许横向滚动 | 四栏挤在一起不可用 |

## 8 风险

| 风险 | 缓解 |
| --- | --- |
| 四栏 + 嵌套分隔导致拖动卡顿 | 拖动只改变量不重排 DOM；`requestAnimationFrame` 节流 |
| textarea 与高亮层滚动不同步 | 只监听 textarea 的 scroll，单向驱动 pre |
| 保存覆盖 agent 的改动 | `ifMtime` + 409，绝不静默覆盖 |
| 大文件拖慢渲染 | 只读上限 2MB；行号用虚拟渲染 |
| 中文输入法 | 用 textarea，不碰 contenteditable |
| 布局变量过多难维护 | 三个分隔各一个百分比变量，命名 `--split-a/b/c/term` |

## 9 实现状态（2026-12-09，M1 完成）

M1 已落地并逐项验证。落地过程中修掉五个问题，都是「不报错但功能不生效」的类型：

| # | 问题 | 现象 | 修复 |
| --- | --- | --- | --- |
| 1 | `workbench.js` 从未被加载 | 四栏骨架是死的，左侧全空 | `app.js` 末尾 `import('./workbench.js')` |
| 2 | `clamp(x, 240, 720)` 少传数组 | 模块顶层抛 `TypeError: 240 is not iterable`，**整个模块静默中断**，`boot()` 从不执行 | 改 `clamp(x, [240, 720])` |
| 3 | `save()` 调 `fsUrl('write')` 漏 path | 写入目标变成工作区根目录，保存必失败 | `fsUrl('write', current.path)` |
| 4 | 折叠设 `--tree-w: 0` 被 CSS `min-width: 120px` 撑住 | `Ctrl+B` 无效 | 改 `hidden`，并同步隐藏对应分隔条 |
| 5 | localStorage 里的历史布局超宽 | 聊天区被挤到约 100px | `readLayout` 按当前窗口重新收敛 preview 宽度 |

**#2 最值得记**：异常发生在模块顶层、`try` 之外，所以既没有改标题也没有写状态栏，表现为「模块加载了（title 变了）但什么都不工作」。诊断靠的是在 `boot()` 第一行直接写 DOM——二元验证比加日志更快。

**验收结果**：

- 文件树渲染正常：220px、目录在前、24px 行高、折叠箭头、图标
- 打开 `README.md` → 行号 gutter 与内容对齐，中文正常
- 末尾追加 `<!-- baton-save-test -->` → `Ctrl+S` → **磁盘出现该标记** → 已还原
- `GET /api/v1/fs/list?path=../..` → **403**
- `npm run verify` → 171 tests pass

**遗留**：无。`/fs/raw`（图片/PDF/预览）与代码高亮均已在 12-10 实现——高亮改由 Prism 驱动、单层行内 span，不做叠层（ADR-027）。

## 10 M2 进度（2026-12-09）

已完成：

| 项 | 内容 | 验收 |
| --- | --- | --- |
| `/fs/raw` | 二进制回流，`Content-Type` 按扩展名、`nosniff`、CSP 收窄；上限 32MB | `GET` 返回 200 + `image/svg+xml` + 267 字节 |
| 预览分发 | `read` 在 NUL 探测前按扩展名返回 `image` / `pdf` / `media` | SVG 点开显示 `只读 · 1 KB` + 图片居中渲染 |
| blob 加载 | 前端 `fetch` 拿 blob 再挂 `createObjectURL`——鉴权是 `Authorization` 头，`<img src>` 带不了 | 图片正常显示，切换文件时 `revokeObjectURL` |
| 409 收紧 | **已存在文件必须带 `ifMtime`**，缺失也返回 409 | 旧 mtime → 409；无 mtime → 409（此前是 200，等于留了静默覆盖后门） |

**踩坑**：`curl -I` 发的是 HEAD，被 `method === 'GET'` 挡成 404，误以为路由没注册——用 `curl -D - -o /dev/null` 才看到真实的 200。

未完成（下一轮）：

| 项 | 原因 |
| --- | --- |
| ~~代码高亮叠层~~ | **已解决（12-10）**：不做叠层，改为单层 contenteditable + 行内 token span，对齐问题从结构上消失（ADR-027） |
| markdown 渲染切换 | `markdown.js` 已现成，加"预览/编辑"切换即可，成本低 |

## 11 M3 方案：Markdown 预览与代码高亮

两个功能共用同一个 `tokenizer`，所以一起做——分开做等于把同一份逻辑写两遍。

### 11.1 关键洞察：一份 tokenizer，两处出口

```
                    ┌──────────────┐
   编辑器（.ts）───▶ │              │ ───▶ <span class="tok-k"> 叠在 textarea 下
                    │  tokenize()  │
   md 代码块 ──────▶ │  (lang, src) │ ───▶ <pre class="code" data-lang> 内联高亮
                    └──────────────┘
```

`markdown.js` 已经把围栏代码块输出成 `<pre class="code" data-lang="ts"><code>…</code></pre>`（第 83-84 行），**`data-lang` 就是 tokenizer 需要的语言标识**。所以 md 渲染完只需一次 `querySelectorAll('[data-lang]')` 回填高亮，不用改 markdown.js。

### 11.2 Markdown 预览/编辑切换

| 项 | 决策 |
| --- | --- |
| 默认视图 | **预览**（Baton 是浏览场景，不是写代码的主编辑器） |
| 切换入口 | 顶部按钮「预览 / 编辑」+ `Ctrl+E` |
| 切换粒度 | 全局默认，**不按文件记忆**（避免"为什么这个文件打开是编辑态"的困惑） |
| 编辑态修改后切预览 | 用**内存文本**渲染（不落盘），标题栏保留 `●` 与保存按钮 |
| 预览态能否编辑 | 不能。要改就切编辑态——预览是只读快照 |
| 分屏 | **不做**。预览区宽 240–420px，分屏两边都不可用 |

渲染直接复用 `renderMarkdown()`，缺的只是 `.md-body` 的排版样式（标题层级、代码块底色、表格边框、引用竖线、列表缩进）。

### 11.3 代码高亮：叠层 + 对齐自检降级

**方案**：textarea 文字透明（保留 caret 与选区），底下垫一层渲染好的 `<pre><code>`。

**必须锁死的六个属性**（任何一项不一致都会错位）：

```css
.editor-body { --code-font: ui-monospace, "Cascadia Mono", Consolas, monospace; }
.editor-area, .editor-highlight {
  font-family: var(--code-font);
  font-size: 12.5px;
  line-height: 19px;        /* 必须固定 px，不能用 unitless */
  letter-spacing: 0;        /* 不能有 letter-spacing */
  tab-size: 2;
  padding: 8px 10px;        /* 四边必须一致 */
  white-space: pre;         /* 不折行，否则长度不一致 */
  word-wrap: normal;
}
.editor-area {
  color: transparent;       /* 文字透明 */
  caret-color: var(--text); /* 光标仍可见 */
  background: transparent;
  resize: none;
  position: relative;
  z-index: 1;
}
.editor-area::selection { background: rgba(88,166,255,0.28); color: transparent; }
.editor-highlight { position: absolute; inset: 0; pointer-events: none; overflow: hidden; }
```

**对齐自检（关键的安全网）**：

```js
// 渲染后立即校验：行高不一致说明字体度量没对齐，直接关高亮
const ok = Math.abs(area.scrollHeight - pre.scrollHeight) <= 2
        && Math.abs(area.scrollWidth - pre.scrollWidth) <= 2;
if (!ok) highlightLayer.hidden = true;   // 退化为纯文本，不比现在差
```

这条自检的价值：**最差情况是"没有高亮"，绝不会出现"高亮错位"**。错位的编辑器比没高亮的更难用。

**滚动同步**：只监听 textarea 的 `scroll`，单向驱动 `pre.scrollTop/scrollLeft`。反向监听会打架。

**性能**：输入时 `debounce 60ms` 再重新 tokenize；**>3000 行或 >200KB 直接关高亮**（纯文本仍可编辑）。

### 11.4 tokenizer 设计

```js
tokenize(lang, source) → [{ start, end, cls }]   // 位置区间，不产出 HTML
```

返回**位置区间**而不是 HTML 字符串，两个好处：编辑器层可以直接拼 `<span>`，md 代码块层可以复用同一份区间；也避免了二次转义。

**token 类别**（只做五类，多了收益递减）：

| class | 匹配 |
| --- | --- |
| `tok-c` | `// …` `/* … */` `# …`（按语言） |
| `tok-s` | `"…"` `'…'` `` `…` `` 三引号 |
| `tok-n` | 数字、十六进制、浮点 |
| `tok-k` | 关键字表（每语言 20–40 个词） |
| `tok-f` | 标识符后紧跟 `(` |

**语言覆盖**：`js/ts/jsx/tsx/json/css/scss/html/py/go/rs/sh/yaml/yml/toml/ini/sql`。未知扩展名 → 不高亮，不报错。

**实现要点**：单趟扫描，维护 `inString` / `inComment` 状态，避免正则回溯爆炸。约 160 行。

### 11.5 交互细节

| 场景 | 行为 |
| --- | --- |
| `.md` 打开 | 预览态，顶部「编辑」按钮 |
| `.md` 编辑中按 `Ctrl+E` | 切预览（内存文本渲染） |
| 非 md 文本文件 | 无切换按钮，直接进编辑器（带高亮） |
| 非 UTF-8 / 二进制 / 超大 | 沿用 M2 的只读提示，不涉及高亮 |
| 高亮自检失败 | 该文件本次会话内永久关闭高亮，不反复抖动 |

### 11.6 决策点

| # | 决策 | 推荐 | 备选 | 影响 |
| --- | --- | --- | --- | --- |
| 1 | md 默认视图 | **预览** | 编辑（VSCode 式） | 选编辑会让「看文档」多一次点击 |
| 2 | md 切换是否记忆 | **不记忆** | 按文件记住 | 记忆会让行为不可预测 |
| 3 | 高亮实现 | **叠层 + 自检降级** | 只读高亮（编辑无色） | 叠层有对齐成本，但有自检兜底 |
| 4 | 语言范围 | **15 种常见** | 只做 js/ts/json | 多了维护成本上升 |
| 5 | 大文件阈值 | **3000 行 / 200KB 关高亮** | 不设限 | 不设限会在大文件上卡输入 |
| 6 | 是否做分屏预览 | **不做** | 左右分屏 | 预览区太窄，分屏不可用 |

### 11.7 分阶段

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| **M3a** | tokenizer + md 预览切换 + `.md-body` 样式 + md 代码块高亮 | `.md` 打开即渲染；代码块有颜色；`Ctrl+E` 可在预览/编辑间切 |
| **M3b** | 编辑器叠层高亮 + 对齐自检 | `.ts` 编辑时有颜色且不错位；自检失败时退化为纯文本 |

**M3a 先做**：它只依赖 tokenizer 和现成的 `renderMarkdown`，零对齐风险；M3b 才是高风险部分，独立验证。

### 11.8 实现状态（2026-12-09，M3a + M3b 完成）

**已完成**：

| 文件 | 内容 |
| --- | --- |
| `apps/ui/js/highlight.js` | 新增。单趟扫描产出 `[{start,end,cls}]` 区间，再按区间拼 HTML；19 种扩展名映射；5 类 token |
| `apps/ui/js/editor.js` | 重写。三种形态（编辑器 / md 预览 / 媒体），`toggleMode()` 支持 `Ctrl+E` |
| `apps/ui/style.css` | `.editor-highlight` 叠层、5 个 token 颜色、`.md-body` 完整排版 |

**实测**：

- `.md` 打开即渲染：h1 带下边框、引用块竖线、列表圆点、链接可点
- `Ctrl+E` 切换：按钮在「编辑 / 预览」间翻转，行号同步
- `.ts` 编辑：`import`/`export` 红、注释灰斜体、数字黄、函数调用紫，行号与文字对齐
- 176 tests pass

**踩到一个必然踩的坑**：透明用 `:has(.editor-highlight)` 判断，而自检失败时 `hidden` 只是 `display: none`——元素仍在，`:has` 继续匹配，**结果是「高亮没了、文字也透明」→ 整片空白**。改用 `.editor-body.layered` class 控制，自检失败时同时移除 class 和隐藏高亮层。

**另一处调整**：`requestAnimationFrame` 单帧时 textarea 滚动尺寸尚未稳定，改为双 rAF；容差从 2px 放宽到 4px（字体度量的亚像素舍入）。

## 11 已知问题与修正（2026-12-11）

| 问题 | 现象 | 成因 | 状态 |
| --- | --- | --- | --- |
| 「刷新」丢失全部展开状态 | 点「刷新」或「⟳」（两者都调 `reset()`）后，所有目录收回根部，用户要重新逐层点开 | `reset()` 直接 `root.children = []` + `nodes.clear()` 重建，没有任何展开恢复逻辑；`loadDir()` 又有 `if (node.loaded) return`，重读只发生在根上 | ✅ **已修**：`reset()` 先递归收集 `expanded` 的目录路径，清空重建后逐个 `loadDir` 恢复；单个目录读失败不影响其余 |
| 两个刷新按钮行为重复 | 「刷新」与「⟳ 重新加载」都调 `reset()` | 同一函数 | 保留（无害，语义一致） |

> 更正：本文件初版把该问题记为「不重读已展开的子目录」，与代码不符——`reset()` 是清空重建，不是复用旧子树。真实问题是**展开状态丢失**，已按此修正实现。

