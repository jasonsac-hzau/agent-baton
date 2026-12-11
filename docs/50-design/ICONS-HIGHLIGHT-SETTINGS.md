# 文件图标、语法高亮与设置面板

| 项 | 内容 |
| --- | --- |
| 文档编号 | D-006 |
| 版本 | V1.0 |
| 状态 | 已实施（S1/S2/S4 完成；S3 改用 Tabler，见 §1.3） |
| 日期 | 2026-12-10 |
| 依赖 | `WORKBENCH-PANEL.md`、`CHAT-AND-FOCUS.md` |

## 0 调研结论：有哪些能直接复用

| 资源 | 许可证 | 体积 | 可复用部分 | 结论 |
| --- | --- | --- | --- | --- |
| **material-icon-theme**（Material Extensions） | **MIT** | 906 个 SVG，全量约 2MB | 文件/文件夹图标形状 + `generateManifest()` 给出「文件名 → 图标」映射 | **采用形状，转单色**：去掉多彩填充，`fill` 统一改 `currentColor` |
| **Prism.js** 1.30 | **MIT** | core 7.29KB（gzip 约 2KB），每语言 300–500B | 语言 grammar + `Prism.highlight(code, grammar, lang)` | **采用**，替换自写 tokenizer |
| **VSCode Seti 主题** | MIT | 较小 | 单色极简图标 | 备选（风格不同） |
| VSCode 设置 UI | —（设计参考） | — | 左树 + 右列表 + 顶部搜索、`Ctrl+,` 入口、修改项左侧色条 | **只借鉴交互**，不照搬 2000 项平铺 |
| Zed 设置页 | —（设计参考） | — | 语义分组、常用项置顶、即时生效 | **借鉴分组逻辑** |

**两个关键结论**：

1. **图标不用自己画**。MIT 许可可自由使用，`material-icon-theme` 的 SVG 是 24×24、多彩、可直接内联。
2. **高亮不该继续自写**。现有 `highlight.js` 是单趟正则扫描，5 类 token——JS/TS 够用，但遇到 HTML 内嵌 CSS、JSX、模板字符串嵌套必然出错。Prism 的 grammar 是语言感知的，且**输出 HTML 字符串**，与叠层结构天然契合（直接塞进 `<pre>`）。

## 1 文件图标（按 VSCode）

### 1.1 两种「VSCode 风格」

| 风格 | 视觉 | 说明 |
| --- | --- | --- |
| **Seti**（VSCode 默认） | 单色、极简、线条细 | 不抢眼，信息密度低 |
| **Material**（最流行第三方） | 多彩（TS 蓝、JS 黄、MD 灰、JSON 黄绿） | 辨识度高，一眼区分文件类型 |

**推荐 Seti（单色）**：用户已确认单色风格。单色图标不抢眼球，在多栏窄界面里不会和语法高亮、消息色条争注意力；代价是类型辨识度靠形状而非颜色。

### 1.2 接入方式

**SVG sprite + `currentColor`**：把选中的 25 个图标内联进一个 `<svg style="display:none">` 的 `<symbol>` 集合，用 `<use href="#mi-ts">` 引用。

- 单色：SVG 里所有 `fill` 改成 `currentColor`，默认 `--muted`，hover 时提亮
- 一次 HTTP、零额外请求
- 单个文件约 **10–14KB**（单色去掉了渐变和 defs）
- 映射表：扩展名 → symbol id（约 30 行）

**要裁的图标**：`ts js json md html css scss py go rs sh yaml toml sql png jpg svg pdf zip lock git docker file folder folder-src folder-node folder-docs folder-config`

### 1.3 与现有实现的关系

现在 `filetree.js` 的 `extIcon()` 返回 `≡` `◨` `·` 三个字符。替换为 `iconFor(name)` 返回 symbol id，`<svg><use>` 渲染。目录用 `folder` / `folder-open` 两个 symbol。

**实际实现（12-10）用的是 Tabler Icons v3.49，17 个图标**，不是本文推荐的 material-icon-theme。理由：Material 是多色 SVG，要先去掉渐变与 `defs`、把 `fill` 全改 `currentColor` 才能单色化，裁剪成本高于直接取 Tabler 的 outline path（本来就是 stroke + `currentColor`，单个 path 数据仅几十字节）。代价是图标总数从计划的 25 个降到 17 个，未覆盖的扩展名回落 `file`。

## 2 语法高亮

### 2.1 现状核对

**高亮其实已经实现**（`apps/ui/js/highlight.js`，2026-12-09 落地），你跑的服务里 `highlight.js` 返回 200。看不到颜色的原因大概率是两个：

1. 你看的是 `.md` 文件（md 走预览，编辑态不高亮）
2. 高亮自检失败时降级为纯文本（4px 容差）

### 2.2 是否换成 Prism

| 维度 | 自写 tokenizer | Prism |
| --- | --- | --- |
| 体积 | 0（已存在） | ~25KB（core + 8 语言） |
| JS/TS 准确性 | 够用 | 更好 |
| HTML 内嵌 CSS/JS | **不支持** | 支持 |
| JSX/TSX | 勉强 | 支持 |
| 模板字符串嵌套 | 不支持 | 支持 |
| 维护成本 | 自己修正则 | 社区维护 |
| 与叠层适配 | 已适配 | 输出 HTML，天然适配 |

**推荐换 Prism**，理由：高亮的价值在「准确」，自写正则的边界错误会持续积累；而 Prism 输出 HTML 字符串，`paintHighlight()` 只要把 `highlightCode()` 换成 `Prism.highlight()` 即可，叠层结构不变。

**代价**：需要 vendor `prism-core.js` + 8 个语言定义，且 token 类名从 `.tok-k` 变成 `.token.keyword`，样式要改。

### 2.3 语言范围

`js ts jsx tsx json css scss html py go rs sh yaml sql` —— 12 种，约 30KB。

## 3 设置面板

### 3.1 入口与布局

- 入口：工具栏齿轮按钮 + `Ctrl+,`（与 VSCode 一致）
- 布局：**左侧分类树 + 右侧设置列表**（VSCode 式），顶部搜索框可跨分类过滤

**分类树**（6 项，固定）：常用 · 编辑器 · 聊天 · 文件树 · 预览 · 行为

```
┌─ 设置 ────────────────────────────── ✕ ┐
│ 🔍 搜索设置…                            │
├──────────┬──────────────────────────────┤
│ 常用      │ 编辑器                        │
│ 编辑器 ◀  │  字号      [— 13 +] ▁▂▃▄▅    │
│ 聊天      │  行高      [— 1.7 +]          │
│ 文件树    │  字体      [Consolas     ▾]   │
│ 预览      │  Tab 宽度  [2 ▾]              │
│ 行为      │  自动换行  [ ]                │
└──────────┴──────────────────────────────┘
```

**"常用"是聚合页**：把字号、字体、行高、消息样式四项置顶（Zed 的做法），其余分类是完整列表。搜索时忽略分类直接平铺结果。

### 3.2 可设置项盘点（现有硬编码 → 设置）

| 分组 | 项 | 现值（硬编码位置） | 类型 |
| --- | --- | --- | --- |
| 编辑器 | 字号 | `11.5px`（`.editor-area`） | 数字 10–20 |
| 编辑器 | 行高 | `18px`（`.editor-area` / `.editor-highlight`） | 数字 14–28 |
| 编辑器 | 字体 | `var(--mono)` | 枚举 |
| 编辑器 | Tab 宽度 | `2`（`tab-size` + 插入逻辑） | 枚举 2/4 |
| 编辑器 | 自动换行 | `wrap="off"` | 布尔 |
| 聊天 | 字号 | `13px`（`.bubble`） | 数字 11–18 |
| 聊天 | 消息样式 | 扁平 | 枚举 扁平/气泡 |
| 文件树 | 字号 | 继承 | 数字 10–16 |
| 文件树 | 图标主题 | 字符 | 枚举 Material/Seti/字符 |
| 预览 | md 默认视图 | 预览 | 枚举 预览/编辑 |
| 行为 | 保存前确认 | 无 | 布尔 |
| 行为 | 切文件前提示 | 有（`confirm`） | 布尔 |
| 布局 | 四栏宽度 | localStorage | 已有 |

**共 13 项，可用一套「定义表 → 渲染」驱动**：每项声明 `{ key, group, label, type, min, max, options, default }`，UI 自动生成，避免手写 13 个控件。

### 3.3 持久化

**localStorage**（`baton:settings:v1`）。理由：纯前端偏好，无跨设备需求；已有 `baton:layout:v2` 的先例。

**生效方式**：写 CSS 变量（`--editor-fs`、`--editor-lh`...），CSS 里改用变量，**改设置即时生效，无需重渲染**。

### 3.4 字号/字体调整（第 4 点）

| 交互 | 实现 |
| --- | --- |
| 字号 | **预览区 Ctrl+滚轮**（上滚加、下滚减），滑块 + 数字输入作为设置面板入口 |
| 字体 | 下拉枚举等宽字体：`Consolas / Cascadia Mono / JetBrains Mono / Fira Code / 系统等宽`，下拉项用该字体渲染自身名称（预览） |
| 行高 | 数字输入，范围 14–28 |

**Ctrl+滚轮的作用域与边界**：

- 只在鼠标位于**预览区**（`#preview`）内生效，在聊天区/文件树滚动滚轮仍是普通滚动
- 必须 `preventDefault()`，否则浏览器会把 Ctrl+滚轮解释为整页缩放
- 步长 1px，范围 `10–22`；到边界时不再变化但给出一次轻提示
- 改完写入设置面板同一个 key，设置面板里的数值会同步刷新

## 4 决策点

| # | 决策 | 推荐 | 备选 | 代价 |
| --- | --- | --- | --- | --- |
| 1 | 图标风格 | **单色（Seti 风格）** ✅已确认 | Material 多彩 | 单色辨识度靠形状，弱于彩色 |
| 2 | 图标接入 | **sprite 内联 25 个** | 每文件单独请求 | 首屏多 10–14KB |
| 3 | 高亮引擎 | **换 Prism（12 语言）** | 扩充自写 | vendor 30KB + 改 token 类名 |
| 4 | 设置入口 | **齿轮 + `Ctrl+,`** | 仅快捷键 | 占工具栏一格 |
| 5 | 设置布局 | **左树 + 右列表** ✅已确认 | 单页分组 | 多一层点击，但分类更清晰 |
| 6 | 持久化 | **本地偏好存储** | 后端配置文件 | 换浏览器丢偏好 |
| 7 | 字号交互 | **预览区 Ctrl+滚轮** ✅已确认 | 滑块 / `Ctrl+±` | 需处理 preventDefault 与作用域 |
| 8 | 字体选择 | **预置枚举 + 字体预览** | 自由输入 | 自由输入要处理无效字体回退 |
| 9 | 生效方式 | **CSS 变量即时生效** | 保存后刷新 | 需把现有硬编码全改成变量 |

## 5 实现顺序

| 阶段 | 内容 | 依赖 | 预估 | 状态 |
| --- | --- | --- | --- | --- |
| **S1** | 设置面板（定义表 + 渲染 + localStorage + CSS 变量） | 无 | 大 | ✅ 完成：`settings.js` 302 行，12 项 / 6 组 |
| **S2** | 编辑器/聊天/树字号字体接入变量 | S1 | 中 | ✅ 完成：`--fs-editor` / `--lh-editor` / `--fs-chat` / `--fs-tree` |
| **S3** | SVG sprite 图标 + `iconFor()` 替换 | 无 | 中 | ✅ 完成（改用 Tabler 17 个，见 §1.3） |
| **S4** | vendor Prism + 替换 `highlightCode` + 样式改类名 | 无 | 中 | ✅ 完成：实测 65 个语言键，`ts`/`tsx`/`json` 均出 token |

**S1 先做**：它是其余三项的载体；且 CSS 变量改造完成后，字号/字体调整（第 4 点）自动具备。

## 6 风险

| 风险 | 缓解 |
| --- | --- |
| Prism 替换后叠层错位 | 自检机制不变，失败即降级纯文本 |
| 图标 sprite 体积失控 | 只裁 25 个，超出用 `file` 兜底 |
| 设置项增多后面板难找 | 顶部搜索过滤（按 label + key） |
| CSS 变量改动遗漏 | 统一用 `--fs-editor` / `--fs-chat` / `--fs-tree` 三组，grep 校验旧硬编码 |
| 字体不存在时布局跳变 | `document.fonts.check()` 预检，回退 `var(--mono)` |
