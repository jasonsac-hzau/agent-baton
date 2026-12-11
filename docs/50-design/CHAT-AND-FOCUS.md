# 聊天区可读性与智能体跳转

| 项 | 内容 |
| --- | --- |
| 文档编号 | D-005 |
| 版本 | V1.0 |
| 状态 | 待决策 |
| 日期 | 2026-12-10 |
| 依赖 | `WORKBENCH-PANEL.md`、`apps/ui/js/messages.js`、`plugins/workbuddy-uia/main.py` |

## 1 聊天可读性

### 1.1 问题量化

四栏布局下聊天区只有 240–420px，当前每条消息的横向开销：

| 项 | 数值 | 占 240px 的比例 |
| --- | --- | --- |
| `.bubble` 左右 padding | 24px | 10% |
| `.col` max-width 78%（已改 90%） | 26px | 11% |
| `.stream` 右侧留白 | 26px | 11% |

**结论**：气泡的圆角 + 双侧 padding 在窄区里是纯损耗——它表达的是「IM 对话感」，但 Baton 是多智能体的**信息流**，更接近日志而非微信。

### 1.2 四个优化方向

| 方向 | 做法 | 收益 | 成本 | 副作用 |
| --- | --- | --- | --- | --- |
| **A 排版微调** | 字号 12.5→13、行高 1.6→1.7、消息间距 10→8 | 中 | 低 | 无 |
| **B 去气泡** | 扁平块 + 左侧 2px 作者色条，作者名与时间同行 | **高**（横向多出 24px，每行多 2–3 字） | 中 | 失去「对话感」 |
| **C 连续消息合并** | 同 agent 连续消息不再重复头像/名字，间距压到 4px | 中（纵向省 30%） | 低 | 无明显 |
| **D 长消息折叠** | 超过 12 行折叠，点击展开 | 中 | 中 | 需要状态管理 |

### 1.3 推荐组合：A + B + C

**A** 是无风险的基本功；**C** 只改 `messageNode` 的 `sameAuthor` 分支，成本极低；**B** 是效果最明显的，但需要接受视觉语言的变化：

```
现状（气泡）                      推荐（扁平）
┌────────────────────┐            │ 群聊  14:32
│ 为什么这个顺序反直觉  │            为什么这个顺序反直觉但正确
│ 但正确              │            
│                    │            多数人做 AI 会从「聊天机器人」
│ 多数人做 AI 会从...   │            开始，因为听起来高级。但那需要：
└────────────────────┘            • ASR 全链路
                                    • 持久化
                                   ─────────────────────────
                                   │ 群聊  14:33
                                    四个前置条件，任何一个没做好
                                    都出不来效果。
```

左侧色条按 agent 着色（复用 `.avatar[data-agent]` 的色板），**一眼能看出谁说的**，比气泡的圆角方向更有效。

### 1.4 决策点

| # | 决策 | 推荐 | 备选 | 代价 |
| --- | --- | --- | --- | --- |
| 1 | 是否去气泡 | **去**（扁平 + 色条） | 保留气泡只调排版 | 去气泡视觉语言变化大 |
| 2 | 正文字号 | **13px** | 12.5 / 13.5 | 13 是窄区可读性拐点 |
| 3 | 连续消息合并 | **做** | 不做 | 合并会让「同一 agent 多轮次」边界变模糊 |
| 4 | 长消息折叠阈值 | **12 行** | 8 / 15 | 太低会频繁折叠打断阅读 |
| 5 | 代码块处理 | **横向滚动**（不折行） | 自动折行 | 折行会破坏代码缩进 |

## 2 智能体双击跳转

### 2.1 目标

双击左侧好友列表里的 workbuddy / dsh / datalens，切到该工具的实际窗口。

### 2.2 各智能体的形态（决定实现路径）

| agent | 形态 | 跳转方式 |
| --- | --- | --- |
| **workbuddy** | Electron 桌面应用 | 激活已有窗口（UIA） |
| **datalens** | 跑在 WorkBuddy 内的插件页面 | 激活 WorkBuddy 窗口 + 切到对应页 |
| **dsh** | 本地 Web UI（`127.0.0.1:3080`） | 打开 URL 或激活浏览器窗口 |

### 2.3 架构

```
前端 contacts 双击
   ↓ POST /api/v1/focus { agent }
后端按 agent 分发
   ├─ workbuddy / datalens → UIA 插件 focus 动作（activate 已现成）
   └─ dsh → 拼 URL 交给系统默认浏览器
```

**UIA 插件已有 `resolve_target()` / `activate(win)` / `current_windows()`**（`main.py` 第 131–175 行），只需加一个 `focus` 动作，`main()` 的 `handlers` 表加一行。

**安全边界**：接口只接受已知 agent 枚举，不接受任意进程名或路径——否则这等于给了一个「激活任意窗口」的远程接口。

### 2.4 dsh 的特殊问题

dsh 是网页，跳转要带 token，而 token 每次 `dsh web` 启动都变。三种处理：

| 方案 | 行为 | 问题 |
| --- | --- | --- |
| **A 开首页** | `start http://127.0.0.1:3080` | 大概率 401，用户看到「unauthorized」 |
| **B 用 Baton 自己起的实例** | 若 `dsh-web` 通道在跑，用它的 token 拼 URL | 只对 Baton 自管的 3081 有效 |
| **C 不跳 dsh** | 双击 dsh 只显示提示「dsh 是网页，请用浏览器打开」 | 体验割裂但诚实 |

**推荐 B + A 兜底**：有自管实例就用它的 token，否则开首页并提示可能需要重新登录。

### 2.5 决策点

| # | 决策 | 推荐 | 备选 | 代价 |
| --- | --- | --- | --- | --- |
| 6 | 触发方式 | **双击**（按需求） | 单击选中 + 双击跳转 | 双击与单击选中会冲突，需 250ms 判定 |
| 7 | 窗口定位策略 | **先按进程名，再按标题模糊匹配** | 只按标题 | 进程名在多实例时不准 |
| 8 | 找不到窗口时 | **提示 + 提供启动按钮** | 自动启动 | 自动启动可能拉起第二个实例 |
| 9 | dsh 处理 | **B + A 兜底** | 只有 C（不跳） | 带 token 失败时用户会看到 401 页 |
| 10 | 接口鉴权 | **沿用 Bearer**，参数限定 agent 枚举 | 开放 | 开放等于远程激活任意窗口 |

### 2.6 实现清单

| 层 | 改动 | 预估 |
| --- | --- | --- |
| `plugins/workbuddy-uia/main.py` | 加 `handle_focus(params)` + `handlers["focus"]` | 30 行 |
| `src/server/routes/focus.ts` | 新增，校验 agent 枚举 → 调插件 | 60 行 |
| `src/server/index.ts` | 挂路由 | 3 行 |
| `apps/ui/js/contacts.js` | `dblclick` 绑定 + 250ms 单击延迟判定 | 25 行 |
| `apps/ui/style.css` | 色条、扁平消息、双击态 | 40 行 |

**已知限制**：UIA 激活依赖 `SetActive()` 的权限，部分场景（Baton 在浏览器里、WorkBuddy 最小化到托盘）可能失败，需要 `activate()` 的 10 次重试之外再给用户一个「已尝试，未切到前台」的提示。

## 3 实现状态（2026-12-10）

**已落地**（决策 6 单击切换 + 双击跳转；9 dsh/workbuddy 跳桌面端；其余按推荐）：

| 文件 | 改动 |
| --- | --- |
| `plugins/workbuddy-uia/main.py` | `AGENTS` 加 `dsh: DeepSeek Harness.exe`；`focus` 动作已存在并接入 `handlers` |
| `src/server/routes/focus.ts` | 新增。白名单校验 → spawn 插件一次 → 200/400/404 |
| `src/server/index.ts` | 挂载 `/api/v1/focus` |
| `apps/ui/js/app.js` | 加 `dblclick` → `focusAgent()`；单击行为不变 |
| `apps/ui/js/messages.js` | `.col` 加 `data-agent`，供色条着色 |
| `apps/ui/style.css` | `.bubble` 去气泡改扁平 + 色条；字号 13；`max-width` 90%；目录图标改 CSS 画 |

**三个桌面端的 exe**：

| agent | exe |
| --- | --- |
| workbuddy | `WorkBuddy-app.exe` |
| dsh | `DeepSeek Harness.exe`（`~/AppData/Local/Programs/DeepSeek Harness/`） |
| datalens | `datalens.exe`（`~/AppData/Local/Programs/CaDt-DataLens/`） |

**验收**：

- `POST /api/v1/focus {agent:"workbuddy"}` → `200 {ok:true, title:"WorkBuddy"}`
- 非法 agent → **400**；dsh 未运行 → **404**（前端据此提示「未打开」）
- 插件单测：`{"ok":true,"result":{"activated":true,"pid":18308}}`
- 聊天扁平化生效：消息无气泡背景，工具卡片保持边框
- 171 tests pass

**踩坑**：`wait_cleared` 的 docstring 被挤到 `def` 同一行，导致 `IndentationError`——`def f(): """doc"""` 后面不能再跟缩进块。改回两行。

**未做**：决策 4（长消息 12 行折叠）需要 JS 状态，本轮未实现；代码块横向滚动沿用现有样式。
