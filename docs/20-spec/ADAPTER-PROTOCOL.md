# Baton 适配器插件协议

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-007 |
| 版本 | V1.0 |
| 协议版本 | `1`（插件握手必须返回此值） |
| 状态 | 生效 |
| 最后更新 | 2026-12-07 |
| 依赖文档 | `../01-plan/PROJECT-PLAN.md` §4、§6 |

## 1 为什么用进程隔离而不是动态库

| 维度 | 独立进程 | 动态库（.node / .dll） |
| --- | --- | --- |
| 语言自由 | Go / Node / Python / Rust 任意 | 必须与主程序 ABI 兼容 |
| 崩溃隔离 | 插件挂了主进程不受影响 | 插件崩 = 主程序崩 |
| 独立发布 | 单独更新，不影响核心 | 必须随主程序一起发 |
| 权限控制 | 可按插件授予能力 | 共享主进程全部权限 |
| 调试 | 可单独跑、单独测 | 要加载宿主 |
| 开销 | 每插件一个进程（约 5–15MB） | 零 |

人类交互场景下，进程开销可忽略，**隔离收益远大于成本**。

## 2 传输层

- 主进程 `spawn` 插件可执行文件，使用 **stdin / stdout**，不监听任何端口。
- 编码：**UTF-8**，每行一个 JSON 对象（JSON Lines），`\n` 结尾。
- stderr 用于插件日志，主进程原样转发到自己的日志文件，不解析。
- 单条消息上限 **1 MB**，超出视为协议错误。

**不选 HTTP/gRPC 的理由**：需要额外端口与依赖，且进程生命周期与连接不复用。stdio 天然随进程生死，零配置。

## 3 消息格式

三类消息靠字段区分，不靠位置：

**请求（主 → 插件）**
```json
{ "id": "r-1", "method": "write", "params": { "text": "继续", "submit": true } }
```

**成功响应（插件 → 主）**
```json
{ "id": "r-1", "ok": true, "result": { "submitted": true } }
```

**失败响应**
```json
{ "id": "r-1", "ok": false, "error": { "code": "ADAPTER_TARGET_NOT_FOUND", "message": "未找到对话输入框", "detail": { "hint": "目标窗口可能未打开" } } }
```

**事件（插件 → 主，无 id）**
```json
{ "event": "state", "data": { "available": false } }
```

判定规则：含 `id` → 响应；含 `event` → 事件；两者都无 → 协议错误。

## 4 方法集（只有三个）

插件职责被严格限定为「**探测可用性**」和「**写入输入**」。读取一律走会话产物，不经过插件。

### 4.1 `probe`

握手与能力声明。主进程启动插件后**必须**先调用它。

```json
// 请求
{ "id": "r-0", "method": "probe", "params": { "target": "workbuddy" } }

// 响应
{
  "id": "r-0",
  "ok": true,
  "result": {
    "available": true,
    "protocol": 1,
    "version": "0.2.0",
    "capabilities": { "write": true, "focus": true },
    "targetWindow": "WorkBuddy",
    "composer": { "left": 313, "top": 877, "width": 740, "height": 64 },
    "detail": { "windows": 1, "documents": ["Baton 控制台", "WorkBuddy"], "edits": 48, "excluded": 1 }
  }
}
```

`composer` 是定位到的输入框屏幕坐标，`detail` 是定位过程的诊断信息（窗口数、文档名、编辑控件数、被排除数）。**`detail` 必须始终返回**——面板定位失败时它是唯一能远程判断原因的东西。

**`protocol` 必须等于 `1`**，否则主进程拒绝加载并返回 `ADAPTER_PROTOCOL` 错误。

### 4.1.1 目标定位规则（Windows UIA 参考实现）

Electron 应用的控件树有三类坑，插件必须按顺序处理：

1. **同名窗口**：浏览器标签页标题也可能含目标应用名（如「WorkBuddy - … - Google Chrome」）。**先按进程可执行文件名匹配**（`WorkBuddy-app.exe`），窗口名只作兜底。
2. **自引用**：WorkBuddy 内嵌的预览面板会渲染 Baton 控制台，它本身也是一个 `DocumentControl`，里面有我们自己的输入框。**必须按文档名排除**（`Baton 控制台`），否则会定位到自己的界面。
3. **多输入框**：页面里可见 `EditControl` 可达数十个（搜索框、设置项）。按 **宽度 ≥ 400、高度 ≥ 40、非 offscreen、面积最大** 筛选——对话输入框通常是面积最大的那个。

树是懒构建的，首次查询可能为空，`probe` 需重试 3 次（间隔 0.35s）。

### 4.2 `write`

把文本写入目标输入框并可选提交。

```json
// 请求
{ "id": "r-1", "method": "write", "params": { "text": "把 WAL 那段补完", "submit": true } }

// 响应
{ "id": "r-1", "ok": true, "result": { "submitted": true, "chars": 11 } }
```

**先看能力**：`probe` 声明 `capabilities.write=false` 时，主进程**不得调用** `write`，直接走剪贴板降级。能力必须如实——声明可写却破坏目标编辑器状态，比声明不可写严重得多（ADR-016）。

约束：

1. `text` 最大 32 KB，超限返回 `ADAPTER_WRITE_FAILED`。
2. `submit=true` 时插件负责触发发送（点按钮或回车），并**确认输入框不再是刚写入的文本**后才返回成功；空输入框可能返回占位文案，不能用「等于空串」判断。
3. **提交前必须把目标窗口切到前台并校验前台进程**。`SendKeys` 是全局按键，前台若不是目标应用，按键会落到别的窗口——在 Baton 自身场景里，那等于把回车打进控制台的输入框，触发递归发送。校验不通时直接返回 `ADAPTER_WRITE_FAILED`，不盲目按键。
4. 写入失败**不得重试**——重试会导致重复发送。由主进程决定是否提示用户。
5. 插件不得修改除输入框以外的任何 UI 状态。

### 4.3 `shutdown`

```json
{ "id": "r-9", "method": "shutdown", "params": {} }
```

插件应在 3 秒内退出。超时主进程发 SIGTERM，再超时 SIGKILL。

## 5 生命周期

```
主进程启动
   │
   ├─ 首次需要写入时：spawn 插件（懒加载）
   │      │
   │      ├─ 发送 probe（超时 5s）
   │      │     ├─ protocol != 1 → 拒绝加载，禁用该适配器
   │      │     └─ available=false → 标记不可用，不重试
   │      │
   │      └─ 就绪
   │
   ├─ 运行期：请求-响应，单请求超时 10s
   │      └─ 超时 → 终止进程，标记 ADAPTER_TIMEOUT
   │
   ├─ 进程退出（crash）：标记不可用
   │      └─ 指数退避重启（1s / 2s / 4s），连续 3 次失败则禁用至下次会话
   │
   └─ 主进程退出：shutdown → 3s → SIGTERM → 3s → SIGKILL
```

**关键约束**：插件必须无状态。主进程重启后能重新 spawn 并恢复工作，不依赖插件的内存。

## 6 错误码

| 插件错误码 | 含义 | 主进程映射 |
| --- | --- | --- |
| `ADAPTER_UNAVAILABLE` | 目标应用未运行 | `BATON_E_ADAPTER_UNAVAILABLE` |
| `ADAPTER_TARGET_NOT_FOUND` | 找不到输入控件 | `BATON_E_ADAPTER_TARGET`（附 detail） |
| `ADAPTER_WRITE_FAILED` | 写入或提交失败 | `BATON_E_ADAPTER_WRITE`（附 detail） |
| `ADAPTER_WRITE_UNSUPPORTED` | 目标忽略合成输入，不支持程序写入 | `BATON_E_ADAPTER_WRITE`；主进程据此降级剪贴板 |
| `ADAPTER_TIMEOUT` | 操作超时 | `BATON_E_ADAPTER_UNAVAILABLE` |
| `ADAPTER_PROTOCOL` | 协议版本不匹配 | `BATON_E_ADAPTER_PROTOCOL` |
| `ADAPTER_BAD_REQUEST` | 参数不合法 | `BATON_E_USAGE` |

**错误必须带 `message`（面向用户）和 `detail`（面向调试）**，主进程不得吞掉 `detail`。

## 7 安全约束

插件是本地可执行文件，风险等级等同于主程序本身，因此：

1. 插件**不得监听任何网络端口**。
2. 插件**不得读写目标应用数据目录以外的文件**（自身日志除外）。
3. 插件**不得修改目标应用的文件**（包括 `app.asar`、配置、数据库）。
4. 插件若使用调试端口（CDP 路径），必须由主进程在启动参数中显式传入，且**不得硬编码端口号**。
5. 插件只允许由主进程 spawn，不接受外部连接。

## 8 参考实现骨架

**主进程侧（TypeScript）**

```ts
const proc = spawn(pluginPath, [], { stdio: ['pipe', 'pipe', 'pipe'] });
const pending = new Map<string, (r: Response) => void>();

createInterface({ input: proc.stdout, crlfDelay: Infinity }).on('line', (line) => {
  const msg = JSON.parse(line) as Response | AdapterEvent;
  if ('event' in msg) return handleEvent(msg);
  const resolve = pending.get(msg.id);
  if (resolve) { pending.delete(msg.id); resolve(msg); }
});

function call<T>(method: string, params: unknown): Promise<T> {
  const id = `r-${++seq}`;
  proc.stdin.write(`${JSON.stringify({ id, method, params })}\n`);
  return new Promise((resolve, reject) => {
    pending.set(id, (r) => (r.ok ? resolve(r.result as T) : reject(r.error)));
    setTimeout(() => { pending.delete(id); reject({ code: 'ADAPTER_TIMEOUT' }); }, 10_000);
  });
}
```

**插件侧（Go）**

```go
scanner := bufio.NewScanner(os.Stdin)
scanner.Buffer(make([]byte, 64*1024), 1024*1024)
enc := json.NewEncoder(os.Stdout)
for scanner.Scan() {
    var req Request
    if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
        enc.Encode(errorResp("", "ADAPTER_BAD_REQUEST", err.Error(), nil))
        continue
    }
    enc.Encode(handle(req))
}
```

## 9 插件清单（当前）

| 插件 | 语言 | 目标 | 能力 | 状态 |
| --- | --- | --- | --- | --- |
| `workbuddy-uia` | Go | WorkBuddy 输入框 | write, focus | P2 实现 |
| `dsh-uia` | Go | dsh 输入框 | write, focus | P2 后 |
| `workbuddy-cdp` | Go/TS | WorkBuddy 页面 | write（高级，默认关） | P4 可选 |
| `clipboard` | TS | 系统剪贴板 | write（降级兜底） | P2 一并做 |
