# Baton 接口规范

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-001 |
| 版本 | V0.1 |
| 状态 | 待评审 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../10-architecture/ARCHITECTURE.md`、`DATA-MODEL.md`、`EVENT-MODEL.md` |

本文件同时定义三类契约：HTTP 接口（桌面端与浏览器用）、Adapter 接口（工具接入用）、CLI 契约（命令行用）。三者的错误码共用一套。

## 1 通用约定

| 项 | 约定 |
| --- | --- |
| Base path | `/api/v1`，版本号进路径，不兼容变更时升版本 |
| 传输 | 仅 `127.0.0.1`，端口由系统分配（`--port 0`），不接受外部连接 |
| 鉴权 | `Authorization: Bearer <token>`，token 32 字节 hex，进程启动生成，退出即失效 |
| Host 校验 | 请求 `Host` 必须为 `127.0.0.1:<port>`，否则 403（防 DNS rebinding） |
| 请求体 | `application/json; charset=utf-8`，上限 64KB |
| 响应体 | `application/json; charset=utf-8`，字段名为 camelCase |
| 时间 | 入参与出参均为 ISO 8601 UTC 字符串 |
| 分页 | `?limit=<1-200>&cursor=<opaque>`，默认 50。cursor 由服务端编码，客户端不得解析 |
| 幂等 | 所有 `POST` 天然幂等（重复调用返回同样的终态），不需要 Idempotency-Key |

### 1.1 错误响应

```json
{
  "error": {
    "code": "BATON_E_STATE_INVALID",
    "message": "该事实当前状态为 retracted，不能确认",
    "detail": { "factId": "01JC...", "status": "retracted" }
  }
}
```

`message` 面向用户，`detail` 面向调试。两者都不得包含事实正文或会话原文。

### 1.2 错误码表

| 错误码 | HTTP | CLI 退出码 | 含义 |
| --- | --- | --- | --- |
| `BATON_E_USAGE` | 400 | 2 | 参数缺失或格式错误 |
| `BATON_E_AUTH` | 401 | 1 | token 缺失或无效 |
| `BATON_E_NOT_INITIALIZED` | 409 | 1 | 当前项目未执行 `baton init` |
| `BATON_E_PROJECT_NOT_FOUND` | 404 | 1 | 项目不存在 |
| `BATON_E_FACT_NOT_FOUND` | 404 | 1 | 事实不存在 |
| `BATON_E_STATE_INVALID` | 409 | 1 | 当前状态不允许该操作 |
| `BATON_E_SCOPE_INVALID` | 400 | 2 | scope 或 scope_ref 不合法 |
| `BATON_E_CONFLICT_EXISTS` | 409 | 1 | 同 key 已存在冲突事实 |
| `BATON_E_DB_BUSY` | 503 | 1 | 写锁等待超时，通常因另一进程正在写 |
| `BATON_E_DB_CORRUPT` | 500 | 3 | 数据库损坏或 schema 版本无法识别 |
| `BATON_E_ADAPTER_UNAVAILABLE` | 503 | 1 | 目标工具不可用或未接入 |
| `BATON_E_ADAPTER_PROTOCOL` | 500 | 3 | Adapter 协议版本与核心不匹配 |
| `BATON_E_ADAPTER_TARGET` | 409 | 1 | 目标窗口在运行，但找不到对话输入框 |
| `BATON_E_ADAPTER_WRITE` | 502 | 1 | 已定位输入框但写入或提交失败 |
| `BATON_E_STREAM_UNREADABLE` | 422 | 1 | 会话文件缺失或格式不符 |
| `BATON_E_STREAM_CURSOR_STALE` | 409 | 1 | 游标对应文件已被替换 |
| `BATON_E_INTERNAL` | 500 | 3 | 未分类内部错误 |

新增错误码必须同时更新本表与 CLI 映射表，CI 会扫描代码中的 `BATON_E_` 字面量做一致性校验。

## 2 端点清单

> **状态说明（2026-12-07）**：下表是**设计稿**，其中事实层（facts / projects / stats / promote / SSE）在当前定位下尚未实现。**已实现并可用的是 `/health`、`/turns`、`/send` 三个**，见 §2.9。按 `docs/README.md §6` 的一致性要求，实现与设计稿的差异应尽快收敛，二选一：补代码或删设计稿。

13 个端点，全部在 `/api/v1` 下。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/health` | 探活与版本信息，不需鉴权 |
| GET | `/projects` | 项目列表 |
| GET | `/projects/current` | 当前绑定项目 |
| GET | `/facts` | 事实列表，服务端筛选与分页 |
| GET | `/facts/:id` | 单条事实 |
| GET | `/facts/:id/events` | 单条事件流 |
| POST | `/facts/:id/confirm` | 确认候选 |
| POST | `/facts/:id/retract` | 撤销 |
| POST | `/facts/:id/resolve` | 冲突裁决 |
| GET | `/stats` | 计数，供顶栏与折叠态 |
| GET | `/stream/:agent` | 信息流事件，增量 |
| POST | `/stream/:agent/promote` | 事件提升为候选事实 |
| GET | `/events` | SSE，Board 变更推送 |

### 2.1 GET /health

```json
{ "ok": true, "version": "0.1.0", "schemaVersion": 1, "adapters": ["workbuddy","dsh"] }
```

### 2.2 GET /facts

Query：`scope`、`scopeRef`、`kind`、`status`（逗号分隔多值）、`q`（全文前缀匹配）、`limit`、`cursor`。

```json
{
  "items": [
    {
      "id": "01JC8Z...",
      "scope": "file",
      "scopeRef": "src/board/db.ts",
      "kind": "约束",
      "key": "db:no-orm-helper",
      "value": "禁用 ORM helper，直接用 query builder",
      "confidence": 1.0,
      "status": "active",
      "sourceTool": "workbuddy",
      "createdAt": "2026-12-03T06:20:00.000Z",
      "updatedAt": "2026-12-03T06:22:00.000Z"
    }
  ],
  "nextCursor": null,
  "total": 15
}
```

`total` 仅在 `limit` 生效时返回，用于前端显示「共 N 条」。筛选必须在 SQL 层完成，不允许全量返回后前端过滤。

### 2.3 POST /facts/:id/confirm

请求体为空。行为：`pending` → `active`；`conflicted` → 返回 `BATON_E_STATE_INVALID`（冲突必须走 resolve）。

响应为更新后的事实对象。重复调用返回 200 且不产生新事件。

### 2.4 POST /facts/:id/retract

```json
{ "reason": "已过时" }
```

`reason` 可选，上限 200 字符。除 `retracted` 外任何状态都可撤销。重复调用返回 200。

### 2.5 POST /facts/:id/resolve

```json
{ "choice": "keep", "counterpartId": "01JC9A..." }
```

`choice` 取值 `keep`（保留本条，对方 superseded）、`replace`（本条 superseded，保留对方）、`both`（本条改为 active，对方保持 active，但 key 加后缀 `#2` 区分）。

`both` 只允许在两条事实语义确属不同场景时使用，服务端不做语义判断，由用户负责。

### 2.6 GET /stream/:agent

Query：`since`（cursor）、`limit`（默认 50，上限 200）。

```json
{
  "agent": "workbuddy",
  "session": "109bdba0-...",
  "events": [
    {
      "seq": 42,
      "ts": "2026-12-04T07:32:10.000Z",
      "kind": "mod",
      "target": "src/board/db.ts",
      "summary": "新增 WAL 初始化与 busy_timeout",
      "ref": "line:318"
    }
  ],
  "nextCursor": "djE6NDI=",
  "hasMore": false,
  "degraded": null
}
```

`degraded` 非空时表示数据不完整，取值 `unreadable` / `cursor_stale` / `adapter_unavailable`，前端据此显示提示而不是空列表。

### 2.7 POST /stream/:agent/promote

```json
{ "seq": 42, "asKind": "决策" }
```

复用 `capture` 的去重逻辑：若与已有 `active` 事实 key 相同，新事实标 `conflicted`，响应中返回 `status: "conflicted"` 与 `counterpartId`。

### 2.8 GET /events（SSE）

事件类型：`fact.created`、`fact.updated`、`fact.deleted`、`stats.changed`。

```
event: fact.updated
data: {"id":"01JC...","status":"active","updatedAt":"..."}

```

断线由客户端重连，重连后调用列表接口做一次全量对齐，不做事件补发。心跳每 15 秒发送注释行 `: ping`。

### 2.9 已实现端点（P1/P2）

| 方法 | 路径 | 鉴权 | 说明 |
| --- | --- | --- | --- |
| GET | `/health` | 否 | `{ ok, version }` |
| GET | `/turns?agent=&limit=&detail=` | 是 | 按轮返回会话内容；`detail` 指定的轮带 `reply` 全文 |
| POST | `/dispatch` | 是 | **已暂时废弃**：默认 410，需 `BATON_ENABLE_DISPATCH=1` |
| GET | `/route?task=` | 是 | 按历史表现给出工具推荐与依据 |
| GET | `/route/backtest` | 是 | 用历史任务文本回测打分器的区分度 |
| GET | `/workspaces` | 是 | 已纳管工作区 + 发现未纳管（含痕迹与会话数） |
| POST | `/workspaces` | 是 | 纳管目录并设为当前 |
| POST | `/workspaces/active` | 是 | 切换当前工作区（须已纳管） |
| DELETE | `/workspaces?path=` | 是 | 只从注册表移除，不动磁盘 |
| GET | `/timeline?workspace=&limit=` | 是 | 三工具合并时间线 + 活跃度 + 并发冲突 |
| GET | `/messages?workspace=&agent=&limit=&before=&since=` | 是 | 聊天视图：消息 + 活跃度 + 冲突；`since` 走增量 |
| POST | `/send` | 是 | 把文本送到目标工具，**按适配器能力降级** |

`/send` 请求体与响应：

```jsonc
// 请求
{ "agent": "workbuddy", "text": "把 WAL 那段补完", "submit": true }

// 响应（目标不支持程序写入，当前 WorkBuddy 走这条）
{ "ok": true, "mode": "clipboard", "chars": 12 }

// 响应（目标可写时）
{ "ok": true, "mode": "inject", "submitted": true, "chars": 12 }
```

**`mode` 是契约的一部分**：客户端必须按 `mode` 决定后续动作——`clipboard` 时自行复制并提示用户粘贴，`inject` 时视为已送达。**不得把 `clipboard` 当成成功送达**。

> **`/dispatch` 现状（ADR-020）**：默认返回 `410 BATON_E_USAGE`，响应体说明如何启用。设置 `BATON_ENABLE_DISPATCH=1` 后行为如下。

`/dispatch` 请求与响应：

```jsonc
// 请求（allowTools 默认 false，只做文本往返）
{ "text": "把 WAL 那段补完", "taskId": "T-1", "allowTools": false }

// 响应
{
  "ok": true,
  "mode": "dispatch",
  "reply": "派发成功",
  "sessionId": "baton-T-1",      // 同 taskId 命中同一会话
  "usage": { "input": 6062, "output": 35 },
  "durationMs": 10186
}
```

**约束**：`taskId` 相同的调用共享会话上下文；并发调用必须用不同 `taskId`（实测共用会导致上下文串扰）。`allowTools: true` 会放开文件与命令权限，属高风险选项，前端不得默认开启。

`/route` 响应：

```jsonc
{
  "ok": true,
  "recommendation": "workbuddy",
  "scores": [
    { "agent": "workbuddy", "score": 63,
      "reasons": ["71 轮 / 820 步，每轮改 2.01 个文件", "失败率 2.7%"] }
  ],
  "skipped": [{ "agent": "dsh", "reason": "未找到该项目在 dsh 下的会话" }],
  "note": "基于本地历史会话的启发式打分，样本不足时仅供参考"
}
```

### 2.10 工作区与并行视图

\`workspace\` 是通用查询参数，适用于 \`/turns\`、\`/timeline\`、\`/route\`：缺省取注册表 \`activePath\`，再退到启动目录。传了但不存在的目录返回 400。

\`\`\`jsonc
// GET /workspaces
{
  "ok": true,
  "active": "C:/sac/sac/sheep",
  "items": [{ "path": "...", "alias": "sheep", "registered": true, "exists": true,
              "markers": { "managed": false, "tools": ["workbuddy","claude"], "conventions": ["AGENTS.md"] },
              "traces": [{ "tool": "dsh", "sessions": 2315 }], "sessions": 8 }],
  "candidates": [{ "path": "...", "alias": "...", "registered": false, "sessions": 1 }]
}

// GET /timeline
{
  "ok": true,
  "workspace": "C:/sac/sac/sheep",
  "timeline": {
    "events": [{ "agent": "dsh", "kind": "cmd", "ts": "...", "target": "...", "summary": "..." }],
    "activity": [{ "agent": "dsh", "events": 2315, "lastEventAt": "...", "running": false }],
    "conflicts": [{ "target": "src/a.ts", "agents": ["workbuddy","dsh"], "firstAt": "...", "lastAt": "..." }]
  },
  "skipped": [{ "agent": "datalens", "reason": "未找到该项目在 CaDt-DataLens 下的会话" }]
}
\`\`\`

**契约**：
1. \`activity.running\` 的窗口固定 90 秒，由服务端计算，前端不得自行推断。
2. \`conflicts\` 只统计 \`mod\` 事件，且要求不同 agent、同 \`target\`、10 分钟内；不得把 \`cmd\`/\`read\` 计入。
3. 单个工具读不到不返回错误，写入 \`skipped\`——并行时某个工具没动过属于正常状态。

`/route/backtest` 的**可评估性守卫**：候选工具少于 2 个时不得返回「命中率」，否则恒为 1.0 会误导。此时返回：

```jsonc
{ "ok": true, "evaluable": false, "reason": "只有 1 个工具具备历史数据，无法评估区分度", "agents": ["workbuddy"] }
```

**契约**：`scores` 必须带 `reasons`，且 `reasons` 内含具体数字；数据不足时要显式写「样本偏少」，不得只给分数。

`/health` 的 `dispatch` 字段用于前端判断是否显示派发入口：

```jsonc
{ "ok": true, "dispatch": { "available": true, "kind": "npm", "scriptPath": "..." } }
```

`/turns` 的性能要求：会话文件可达 10MB 以上，服务端必须增量解析（见 `../10-architecture/ARCHITECTURE.md` §6.1），暖态响应应在 10ms 内。

### 2.11 消息视图（聊天界面）

```
GET /api/v1/messages?agent=all&limit=120&workspace=C:/sac/sac/sheep
```

```jsonc
{
  "ok": true,
  "workspace": "C:/sac/sac/sheep",
  "agent": "all",
  "messages": [
    { "id": "u-workbuddy-42", "role": "user", "agent": "workbuddy", "ts": "...",
      "text": "把服务拉起来，前后端同源", "tools": [] },
    { "id": "t-dsh-...", "role": "tool", "agent": "dsh", "ts": "...", "text": "",
      "tools": [{ "kind": "mod", "target": "src/a.ts", "summary": "", "failed": false }] },
    { "id": "a-workbuddy-43", "role": "assistant", "agent": "workbuddy", "ts": "...",
      "text": "服务已拉起，采用前后端同源方式：...", "tools": [] }
  ],
  "hasMore": true,
  "activity": [{ "agent": "dsh", "events": 2315, "lastEventAt": "...", "running": false }],
  "conflicts": [],
  "skipped": []
}
```

**契约**：

1. `role` 只有 `user` / `assistant` / `tool`。连续工具事件合并为**一条** `tool` 消息，单卡上限 40 项——真实会话有 172 次写入，逐条铺开无法阅读。
2. `user` 与 `assistant` 的 `text` 是**全文**（`ask` 不再只截 60 字）；`summary` 仅用于列表与搜索。
3. `before` 是排他游标（只返回更早的），配合 `hasMore` 做向上翻页。
4. **`since` 是增量游标**（只返回更新的）。响应带 `mode: full | incremental` 与 `cursor`；客户端把 `cursor` 原样回传即可。增量模式下 `hasMore` 恒为 false，客户端按 `id` 去重合并，**不得覆盖已有历史**。
4. `activity` / `conflicts` 与 `/timeline` 同源同义；放在同一响应里，避免前端为同一批会话请求三次。
5. 单个工具读不到不报错，写入 `skipped`。

**实测成本**（`limit=120`，三工具合并）：

| 场景 | 体积 | 耗时 |
| --- | --- | --- |
| 首次全量 | 190,648 B | 72 ms |
| 稳态增量（无新消息） | **454 B** | 8 ms |
| 单聊全量 / 增量 | 77,289 B / 282 B | 18 ms / 2 ms |

前端每 3 秒轮询；有 `cursor` 后只拉增量，体积下降 **99.8%**，并靠「响应签名未变则跳过重绘」控制 DOM 成本。
增量一次最多返回 `limit` 条新消息——两次轮询之间新增超过 120 条会丢中间部分，本地场景不现实，未做补偿。

## 3 CLI 契约

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 业务错误（错误码可读，用户可处理） |
| 2 | 用法错误（参数不对） |
| 3 | 内部错误（不可恢复，需报 bug） |

`--json` 时错误也以 JSON 输出到 stdout，格式与 HTTP 错误体一致；否则输出人类可读文本到 stderr。

命令集合（固定，新增需 ADR）：

```
baton init
baton capture [--tool <name>] [--since <cursor>]
baton derive [--scope <s>]
baton inject --tool <name> [--budget <n>]
baton list [--status <s>] [--kind <k>] [--json]
baton confirm <id>
baton retract <id> [--reason <s>]
baton resolve <id> --choice <keep|replace|both> [--counterpart <id>]
baton verify
baton doctor
baton serve [--port <n>]
baton ui [--port <n>]
```

## 4 Adapter 接口

```ts
export interface Adapter {
  readonly name: 'workbuddy' | 'dsh' | 'claude-code' | string;
  readonly version: string;
  /** 必须等于核心的 ADAPTER_PROTOCOL_VERSION，否则加载失败 */
  readonly protocol: number;

  detect(ctx: ProjectContext): Promise<DetectResult>;
  pull(ctx: ProjectContext): Promise<PulledBlock | null>;
  inject(ctx: ProjectContext, input: InjectInput): Promise<InjectResult>;
  capture(ctx: ProjectContext, opts: CaptureOptions): Promise<CandidateFact[]>;

  /** 可选。不实现则信息流面板显示「该工具未接入」 */
  watch?(ctx: ProjectContext, cursor?: string): Promise<StreamPage>;
}

export interface ProjectContext {
  rootPath: string;      // 规范化后的绝对路径，POSIX 分隔
  encodedName: string;   // 按 README §3 规则编码后的项目名
  batonDir: string;      // <root>/.baton
}

export interface DetectResult {
  available: boolean;
  capabilities: { inject: boolean; capture: boolean; watch: boolean };
  reason?: string;       // 不可用时的原因，面向用户
}

export interface PulledBlock {
  path: string;          // 托管区块所在文件
  content: string;       // 区块内现有内容
  hash: string;          // sha256，用于幂等判断
}

export interface InjectInput {
  facts: Fact[];
  budget: { maxTokens: number };
  blockStart: string;    // 例如 "<!-- baton:start -->"
  blockEnd: string;
}

export interface InjectResult {
  path: string;
  written: number;       // 实际写入条数
  truncated: string[];   // 因预算被截断的事实 id
  bytes: number;
}

export interface CaptureOptions {
  since?: string;
  sessionId?: string;
  maxItems: number;      // 单次采集上限，防止一次拉爆
}

export interface CandidateFact {
  scope: 'project' | 'module' | 'file';
  scopeRef: string;
  kind: '约束' | '决策' | '接口' | '结构' | '陷阱';
  key: string;
  value: string;
  confidence: number;
  sourceSession: string;
  evidence: { ref: string; excerptLength: number };  // 不存原文
}

export interface StreamPage {
  events: StreamEvent[];
  nextCursor: string;
  hasMore: boolean;
  degraded: null | 'unreadable' | 'cursor_stale' | 'adapter_unavailable';
}
```

`StreamEvent` 定义见 `EVENT-MODEL.md`，字段必须完全一致。

### 4.1 实现约束

1. `inject` 必须幂等：相同事实集与预算，两次调用产生字节级一致的区块内容。
2. `pull` 与 `inject` 只能操作托管区块，区块外文本一个字节都不能改。
3. `capture` 返回的是候选，**不得直接写 Board**。
4. `watch` 只读，不得写入或修改会话文件。
5. 任何方法失败都返回 `Result.fail(code)`，不抛业务异常。

## 5 版本兼容

| 变更 | 处理 |
| --- | --- |
| 新增可选请求字段 | 兼容，不升版本 |
| 新增响应字段 | 兼容，客户端必须忽略未知字段 |
| 新增端点 | 兼容 |
| 修改字段语义 / 删除字段 | 不兼容，升 `/api/v2` |
| Adapter 协议变更 | 升 `ADAPTER_PROTOCOL_VERSION`，核心拒绝加载旧协议的 adapter，并给出 `BATON_E_ADAPTER_PROTOCOL` |
