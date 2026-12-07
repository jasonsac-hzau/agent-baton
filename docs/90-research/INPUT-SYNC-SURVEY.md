# 输入同步方案调研

| 项 | 内容 |
| --- | --- |
| 文档编号 | R-002 |
| 版本 | V1.0 |
| 状态 | 待决策 |
| 日期 | 2026-12-07 |
| 依赖 | `../10-architecture/ARCHITECTURE.md` §5、`../40-decisions/DECISIONS.md` ADR-016 |

**问题**：如何把一段文本「送进」另一个已运行的桌面应用（本文以 WorkBuddy 为主要目标）。

## 0 结论

**注入是错的方向。** 四类做法在 GitHub 上都有成熟实现，但只有一类能同时满足「不破坏目标编辑器状态」「不要求管理员/驱动」「可长期维护」——**官方程序接口**。而 WorkBuddy 恰好自带一个：`codebuddy` CLI 2.181.0，支持 `-p`、`--resume`、`--session-id`、`--serve`、`--acp`。

> **更正**：此前（P1 阶段）判断「WorkBuddy 无 CLI，只能半自动」是错的。当时只查了 PATH 与 `~/.workbuddy/binaries`，没查 `resources/app.asar.unpacked/cli/bin/`。CLI 一直在，只是不在 PATH 里。

## 1 四类方案全景

| # | 方案 | 代表实现 | 适用前提 | 对本项目的结论 |
| --- | --- | --- | --- | --- |
| A | 合成键鼠注入 | AutoHotkey、pywinauto、pyautogui、pydirectinput | 目标不检查注入标记 | ❌ 目标过滤，实测失效 |
| B | 驱动级 / 硬件级注入 | oblitum/Interception、ms-iot/HIDInjector、PyHardwareKeyboardAndMouse | 管理员 + 驱动签名（或测试模式） | ❌ 产品不可接受 |
| C | CDP 浏览器层输入 | Playwright `_electron`、electron-test-mcp、browser-harness | 目标启动时带调试端口 | ⚠️ 可行但前置重 |
| D | 剪贴板 + 用户粘贴 | 各类「复制到」工具 | 无 | ✅ 保底 |
| E | **官方程序接口（CLI/ACP/REST）** | `claude -p`、`codebuddy -p`、ACP | 工具提供接口 | ✅ **首选** |

## 2 逐类证据

### 2.1 A 合成键鼠注入

`SendInput` / `keybd_event` / `mouse_event` 产生的消息带 `LLKHF_INJECTED` 标记。应用挂 `WH_KEYBOARD_LL` 钩子即可丢弃全部注入事件（`KBDLLHOOKSTRUCT.flags`）。

- `pydirectinput` 改用 `KEYEVENTF_SCANCODE` 模拟扫描码，能骗过部分只查虚拟键码的实现，但**注入标记仍在**，对按标记过滤的应用无效。
- 这类方案的成功案例集中在**不设防的应用**（微信、QQ、记事本的自动化脚本）。

**我们的实测（2026-12-07）**：同一段注入代码

| 目标 | 结果 |
| --- | --- |
| Edge 地址栏 | ✅ 出现 `zztest77` |
| WorkBuddy 输入框 | ❌ 字符不出现（焦点、前台、`SendInput` 返回值全部正常） |

结论：WorkBuddy 在应用层过滤合成输入。A 类对它无效。

### 2.2 B 驱动级 / 硬件级注入

绕过过滤的唯一彻底办法是让事件「看起来来自硬件」：

| 实现 | 做法 | 代价 |
| --- | --- | --- |
| `oblitum/Interception` | 内核过滤驱动，可注入无标记事件 | 驱动需签名；Win10+ 常需测试模式 |
| `ms-iot/HIDInjector` | 虚拟 HID 设备 | 需驱动开发与签名 |
| `PyHardwareKeyboardAndMouse` | Arduino 当真实键盘 | 需硬件；单机可用不可分发 |

**结论**：个人自用可行，做成产品不可行（签名、管理员、杀软误报、企业环境禁用驱动安装）。

### 2.3 C CDP（浏览器层真实输入）

Electron 应用基于 Chromium，可通过 `--remote-debugging-port` 暴露 CDP，然后：

```js
// 关键：必须用 Input.insertText，而不是给 .value 赋值
await client.send('Input.insertText', { text: '要发送的内容' })
```

**为什么必须是 `insertText`**：`browser-use/browser-harness` 仓库在 Shopify Polaris 上记录了完全一样的问题——用原生 setter + `dispatchEvent('input')` 会让「值看起来对，但提交按钮仍然禁用」，因为 React 的 onChange 读的是内部状态；`Input.insertText` 走可信输入管线，携带 `inputType: 'insertText'`，框架才认。CodeMirror 6 的实测结论相同（`innerText` 赋值 / `execCommand` 均只改视图不改 state）。**这与我们 `ValuePattern.SetValue` 破坏 WorkBuddy 编辑器的现象是同一机理。**

已知前置与坑：

| 事实 | 来源 |
| --- | --- |
| 调试端口必须在**启动时**给出，运行中无法附加 | Electron CDP 各类实践 |
| `--remote-debugging-pipe` 在 Electron **不工作** | electron/electron#27287 |
| Electron 30+ 拒绝把 `--remote-debugging-port` 当 CLI 参数（需 `app.commandLine.appendSwitch`） | microsoft/playwright#39008 |
| 端口无认证，本机任意进程可连 | 同 ADR-012 |

代表实现：Playwright `_electron.launch` / `chromium.connectOverCDP`、`electron-test-mcp`（CDP 模式连运行中的应用，提供 fill/type/press）、`browser-harness`。

**结论**：技术可行，但要求「由 Baton 拉起目标应用」或用户改启动方式；且 WorkBuddy 的 Electron 版本未知，是否接受该参数需实测。

### 2.4 D 剪贴板桥

零风险、零前置，代价是一次 Ctrl+V。**当前实现即此方案。**

### 2.5 E 官方程序接口（关键发现）

`C:\Users\admin\AppData\Local\Programs\WorkBuddy\versions\5.12.3\resources\app.asar.unpacked\cli\bin\codebuddy`

```
codebuddy --version → 2.181.0
```

`--help` 中与本问题直接相关的能力：

| 参数 | 用途 |
| --- | --- |
| `-p, --print` | 非交互执行，打印结果即退出 |
| `--output-format json\|stream-json` | 结构化输出，可解析 |
| `-c, --continue` / `-r, --resume [sessionId]` / `--session-id <uuid>` | **接续既有会话**，不必新开 |
| `--serve` + `--port` / `--host` / `--auth` | HTTP 服务（Web UI、REST API、ACP over SSE） |
| `--acp` / `--acp-transport stdio\|streamable-http` | 按 Agent Client Protocol 通信 |
| `--tools ""` | 禁用全部内置工具（安全测试用） |

**当前状态**：CLI 可用，但**未登录**——`-p` 返回 `Authentication required. Please use /login`。需在 CLI 内登录一次（与桌面端登录态不共享）。

**待验证**：`--resume` 与桌面端同时操作同一会话是否安全（可能撞会话锁或写冲突）。

## 3 决策建议

| 优先级 | 方案 | 前置条件 | 风险 | 工期 |
| --- | --- | --- | --- | --- |
| **P0** | CLI `-p --resume` 派发 | CLI 登录一次 | 并发写同一会话未知 | 2–3 天 |
| **P1** | CLI `--serve` + REST | 同上 | 常驻进程、端口 | 3–5 天 |
| P2 | CDP 插话到当前窗口 | 目标带端口启动 | 端口安全、版本兼容 | 5–7 天 |
| P3 | 剪贴板桥（现状） | 无 | 一次手动粘贴 | 已实现 |

**推荐 P0 先行**：它不碰 UI、不需要驱动、不依赖应用版本，且 `--resume` 直接命中「接着刚才那个会话说一句」的真实场景。P2 只在「必须往已打开的窗口里插话、且不接受新进程」时才值得做。

## 4 下一步验证（各 10 分钟）

1. `codebuddy` → `/login` 登录，然后 `-p "只回复 ok" --tools ""` 跑通。
2. 用 `--resume <当前会话 id>` 在 CLI 里发一句，观察桌面端是否同步显示（判断共享存储与并发安全）。
3. 若 2 失败，再评估 `--serve` 或 CDP。

## 5 需要拍板

1. 是否接受「为 CLI 单独登录一次」这个前置？
2. 若 `--resume` 与桌面端并发不安全，退到 `--serve`（常驻）还是 CDP（改启动方式）？
3. 驱动级注入（B）是否明确排除？——建议排除。

## 6 实测结果（2026-12-07 23:10）

环境：`@tencent-ai/codebuddy-code@2.190.0` 已全局安装，OAuth 登录完成（国内站，账号与 WorkBuddy 同一体系）。

| # | 验证项 | 结果 | 数据 |
| --- | --- | --- | --- |
| 1 | `codebuddy -p` 非交互派发 | ✅ | 返回 `result` + `session_id`；单次约 **8s**、**6.1k input tokens**（`--tools ""`） |
| 2 | 桌面端内置 lite CLI（2.181.0）复用登录态 | ✅ | 同一 `~/.codebuddy` 登录态直接可用，**无需安装 npm 包** |
| 3 | `--resume` 接续桌面端会话 | ❌ | 目录编码不一致（CLI 写 `c-sac-agent-baton`，桌面端写 `C-sac-agent-baton`）；且 resume 重放整份 transcript（当前 11.8MB），成本与上下文均不可接受 |
| 4 | 并发写同一 `session-id` | ⚠️ | 文件不损坏（10 行、0 损坏），但上下文会互相干扰（另一轮测试中进程 1 同时看到两条 prompt） |

### 6.1 必须清空继承的环境变量（关键）

WorkBuddy 宿主会向子进程注入 **188 个 `CODEBUDDY_*` 变量**（含 `CODEBUDDY_DISABLE_USER_STATE=1`、`CODEBUDDY_REMOTE_CONFIG_DISABLED=1` 等）。带着它们执行 `-p` 会直接返回 `Authentication required`，即使已登录。

**实现要求**：Baton 拉起 CLI 时必须清空继承的 `CODEBUDDY_*`，只注入自己需要的（`CODEBUDDY_FORCE_LITE_WB_BUNDLE`、`CODEBUDDY_CONFIG_DIR`）。

### 6.2 CLI 自带会话连续性

`--session-id <id>` 可自定义且落盘为 `<config>/projects/<enc>/<id>.jsonl`。用同一 id 连续调用，第二次能看到上一轮内容（实测两条冲突指令被模型同时识别）。**因此不需要依赖 resume 桌面会话**——改用「任务线程」语义：一个任务一个 session id，Baton 全程持有。

### 6.3 修订后的交付机制

| 场景 | 机制 |
| --- | --- |
| 派发一个任务 | `codebuddy -p --session-id baton-<taskId> --output-format json`，cwd = 项目根 |
| 追问同一任务 | 复用同一 `baton-<taskId>` |
| 往当前打开的会话插话 | 仍走剪贴板（CLI 无法接续桌面会话） |
| 并发多任务 | 每个任务独立 session id，**禁止共用** |

**成本**：每次调用固定约 6.1k input tokens（工具禁用时）。免费档 500 积分/月只够验证链路，不适合跑量；跑量需标准版或第三方模型（`CODEBUDDY_BASE_URL`）。
