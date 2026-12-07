# Baton 架构设计

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-001 |
| 版本 | **V2.0**（三进程架构） |
| 状态 | 待评审 |
| 最后更新 | 2026-12-07 |
| 依赖文档 | `../01-plan/PROJECT-PLAN.md`、`DATA-MODEL.md`、`../20-spec/ADAPTER-PROTOCOL.md` |

> V2 重写：定位由「只读事实同步层」改为「双向控制台」，架构从单进程改为三进程。V1 内容已作废。

## 1 设计目标

| 目标 | 技术含义 |
| --- | --- |
| 统一读写 | 读各工具输出到一处，写回目标工具的输入框 |
| 不接管执行逻辑 | 不决定 agent 怎么做，只传话与展示 |
| 崩溃隔离 | 任一插件或渲染进程崩溃不影响其余功能 |
| 默认安全 | 默认配置不引入可利用的本地攻击面 |
| 可降级 | 写入失败时退回剪贴板，只读始终可用 |

## 2 三进程架构

```
┌─────────────────────────────────────────┐
│ Tauri 壳（Rust）                          │
│   窗口 · 托盘 · 全局快捷键 · sidecar 生命周期  │
│   └── WebView：原生 HTML/CSS/JS（零构建）    │
└──────────────────┬──────────────────────┘
                   │ HTTP + SSE（127.0.0.1，Bearer token）
┌──────────────────▼──────────────────────┐
│ Node 主进程（Tauri sidecar）              │
│   ├── 读取器：jsonl / zstd 增量 tail        │
│   ├── 聚合器：事件 → 「一轮」                │
│   ├── 写入调度：选插件 → 调用 → 降级         │
│   ├── 路由器：历史表现 + 配额（P3）           │
│   └── 插件监督：spawn / 探活 / 重启          │
└──────────────────┬──────────────────────┘
                   │ stdio JSON Lines（见 ADAPTER-PROTOCOL.md）
┌──────────────────▼──────────────────────┐
│ 适配器插件（独立可执行文件）                  │
│   workbuddy-uia.exe（Go）                 │
│   dsh-uia.exe（Go）                       │
│   clipboard（TS 内置，非独立进程）           │
└─────────────────────────────────────────┘
```

## 3 语言与职责边界（铁律）

| 语言 | 只负责 | 不得触碰 |
| --- | --- | --- |
| TypeScript | 读取、聚合、存储、路由、HTTP/SSE、插件管理 | Windows 原生 API |
| Go | UIA 写入、窗口枚举、剪贴板 | 解析、存储、路由、任何业务逻辑 |
| Rust | Tauri 窗口/托盘/快捷键/sidecar 生命周期 | 业务逻辑、文件解析 |
| JS（WebView） | 渲染与交互 | 直接读写文件、直接调插件 |

违反即架构缺陷。评审逐条对照。

## 4 读取流程

### 4.1 定位会话

按项目根路径编码出工具目录（`../90-research/SESSION-ARTIFACTS.md` §5 已验证）：

```
WorkBuddy  ~/.workbuddy/projects/<enc>/*.jsonl           未压缩，按字节偏移 tail
dsh        ~/.dsh/sessions/<enc>/<session>/v4.jsonl.zstd  zstd，按 seq 增量
```

取 `mtime` 最新的文件为「当前会话」。

### 4.2 增量读取

| 格式 | 游标 | 失效判定 |
| --- | --- | --- |
| JSONL | 字节偏移 | 文件大小小于偏移，或首行 hash 变化 |
| zstd | `seq` 值 | seq 不连续，或文件被替换 |

游标存 `sessions` 表，**存位置不存内容**。

### 4.3 「一轮」的聚合

这是面板正确性的核心，规则如下：

```
一轮 = 一个 ask 事件（用户输入）起，到下一个 ask 事件前止
```

```ts
interface Turn {
  readonly id: string;
  readonly sessionId: string;
  readonly startedAt: string;
  readonly endedAt: string | null;    // null = 进行中
  readonly userInput: StreamEvent;    // kind = ask
  readonly steps: StreamEvent[];      // mod / cmd / read / dec，按时间序
  readonly toolCalls: number;
  readonly failures: number;
  readonly tokenDelta: number | null;
}
```

**已知风险**：一轮可能包含上百个步骤，UI 必须支持折叠；聚合准确率由 P0 验证。

### 4.4 推送

主进程把新事件通过 SSE 推给 WebView，**不落库**。

> **实现现状（P1）**：前端用 3 秒轮询 `GET /api/v1/turns` 代替 SSE——本地服务下流量可忽略，实现简单。P2 接入 SSE，届时改为「事件到达 → 拉取一次」。
>
> **传输优化**：`detail` 参数指定某一轮，只有该轮保留 `reply` 的全文（`StreamEvent.content`），其余剥离，避免每轮几百字全文撑大响应。

**决定不持久化事件内容**：会话文件已是事实来源，再存一份会造成双写、隐私面扩大、库体积膨胀。数据库只存游标与统计（见 `DATA-MODEL.md`）。

## 5 写入流程

### 5.1 三级降级

```
用户输入 → 主进程
   │
   ├─ L1 UIA 插件可用？ → write（超时 10s）
   │       └─ 失败 → 记 adapter_runs，降 L2
   │
   ├─ L2 CDP（仅当用户显式开启）→ 注入 → 失败降 L3
   │
   └─ L3 剪贴板 → 写剪贴板 + 提示「请手动粘贴」
```

**CDP 默认关闭**（ADR-012）。开启前展示风险说明，每次会话重新确认。

### 5.2 写入幂等

`write` **不得自动重试**——重试造成重复发送。失败即降级，由用户决定是否重发。

### 5.3 发送确认

插件返回成功的前提是**输入框已清空**。文本仍在框内视为未提交，返回 `ADAPTER_WRITE_FAILED`。

## 6 插件监督

| 场景 | 行为 |
| --- | --- |
| 首次写入 | 懒加载 spawn，probe 握手（超时 5s） |
| `protocol != 1` | 拒绝加载，标记需更新 |
| `available = false` | 标记不可用，不重试（等下次会话） |
| 单次调用超时 | 终止进程，标记 `ADAPTER_TIMEOUT` |
| 进程崩溃 | 指数退避重启（1s/2s/4s），连续 3 次失败禁用 |
| 主进程退出 | shutdown → 3s → SIGTERM → 3s → SIGKILL |

**插件必须无状态**：主进程重启后能重新 spawn 恢复。

## 7 进程模型

| 形态 | 进程 | 数据库 |
| --- | --- | --- |
| 开发（`baton serve`） | Node + 浏览器 | 主进程独占 |
| 桌面（Tauri） | Rust 壳 + Node sidecar + N 个插件 + WebView | sidecar 独占 |
| CLI | Node 单进程 | 直接打开 |

**并发写**：SQLite WAL + `busy_timeout=5000`，短事务。冲突返回 `BATON_E_DB_BUSY`，不自动重试。

## 8 错误处理

统一 `Result` 类型，三层映射（码 → CLI 退出码 / HTTP 状态），与 `../20-spec/API.md` §1.2 共用错误码表。

**插件错误必须原样保留 `detail`**，否则诊断时分不清「应用没开」和「控件找不到」。

## 9 可观测性

| 项 | 方案 |
| --- | --- |
| 日志 | 结构化 JSONL → `~/.baton/logs/` |
| 插件调用 | 全部落 `adapter_runs`，含耗时与错误 |
| 隐私 | 日志不记消息正文、不记会话原文 |
| 诊断 | `baton doctor`：插件可用性、游标有效性、库完整性 |

## 10 边界（不做的四件事）

| 不做 | 原因 |
| --- | --- |
| spawn agent 进程、持其 stdin | 串行场景无收益，且与「不接管执行逻辑」冲突 |
| 内嵌终端 / 渲染 TUI | 窄栏显示 TUI 会崩，且丢失结构化事件能力 |
| 修改目标应用文件 | 含 `app.asar`、配置、数据库 |
| 默认开启调试端口 | 未认证本地后门（ADR-012） |

## 11 技术债（已知）

| 债务 | 影响 | 计划 |
| --- | --- | --- |
| ~~UIA 在 Electron 上暴露不全~~ | **已验证可用（2026-12-07）**：全树唯一 EditControl，ValuePattern 可读可写，IsReadOnly=false | 已消解 |
| 「一轮」聚合规则未经真实数据检验 | 面板可能混轮 | P0 验证 |
| `node:sqlite` 实验特性 | API 可能变更 | 收敛在 `db/driver.ts` |
| zstd 无法按字节偏移 | 大文件需整体解压 | 超 5MB 落解压缓存 |
| 双语言构建链 | CI 复杂度上升 | Go 严格限 3 项能力 |
