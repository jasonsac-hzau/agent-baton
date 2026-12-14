# Baton 接口规范

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-001 |
| 版本 | V1.0 |
| 状态 | 生效（2026-12-13 按实际实现重写） |
| 最后更新 | 2026-12-13 |
| 依赖文档 | `../10-architecture/ARCHITECTURE.md`、`../20-spec/EVENT-MODEL.md` |

本文件是**当前实现**的契约，不是设计稿。与 `src/server/**`（Node 版）或迁移后的 `apps/desktop-go/internal/server/**` 冲突时，以本文件为准；需要偏离先改本文件。

> **V1.0 的变更**：V0.1 里的事实层端点（`/projects` `/facts` `/stats` `/stream/:agent` `/events`）与 Adapter 接口从未在生产路径使用，随事实层一并作废，见 §4。旧文档只登记了 `/messages` 一条，其余 13 条处于「代码有、文档无」状态，这正是迁移期最大的风险来源。

## 1 通用约定

| 项 | 约定 |
| --- | --- |
| Base path | `/api/v1`，版本号进路径，不兼容变更时升版本 |
| 传输 | 仅 `127.0.0.1`，端口可固定（`--port 7788`）或系统分配（`--port 0`） |
| 鉴权 | `Authorization: Bearer <token>`；`/health` 免鉴权，其余全部需要 |
| Host 校验 | 请求 `Host` 必须为 `127.0.0.1:<port>` 或 `localhost:<port>`，否则 403（防 DNS rebinding） |
| 响应体 | `application/json; charset=utf-8`，字段名 camelCase |
| 时间 | 入参与出参均为 ISO 8601 UTC 字符串（毫秒精度）；`mtime` 例外，为毫秒时间戳 number |
| 分页 | 读视图用 `limit`（1–200）+ `before` / `since` 游标；游标是不透明字符串，客户端不得解析 |
| 静态资源 | `/api/` 之外的路径一律回落到前端资源；`Cache-Control: no-store` |

**请求体上限**按用途分开，不是统一 64KB：

| 用途 | 上限 |
| --- | --- |
| `/workspaces*`、`/focus` | 8 KB |
| `/fs/write` | 4 MB（另受 4MB 内容上限约束） |
| 其余写接口 | 64 KB |

### 1.1 错误响应

```json
{
  "error": {
    "code": "BATON_E_STREAM_UNREADABLE",
    "message": "未找到该项目在该工具的会话文件",
    "detail": { "rootPath": "C:/sac/agent-baton" }
  }
}
```

`message` 面向用户，`detail` 面向调试。两者都不得包含会话原文。

### 1.2 错误码表

| 错误码 | HTTP | 含义 | 状态 |
| --- | --- | --- | --- |
| `BATON_E_USAGE` | 400 | 参数缺失或格式错误、接口不存在 | 使用中 |
| `BATON_E_AUTH` | 401 / 403 | token 无效或 Host 不被允许 | 使用中 |
| `BATON_E_STREAM_UNREADABLE` | 422 | 会话文件缺失或格式不符 | 使用中 |
| `BATON_E_ADAPTER_UNAVAILABLE` | 503 | 目标工具不可用或未接入 | 使用中 |
| `BATON_E_FILE_STALE` | 409 | 文件已被外部修改，或缺少版本号 | 使用中 |
| `BATON_E_INTERNAL` | 500 | 未分类内部错误 | 使用中 |
| `BATON_E_STREAM_CURSOR_STALE` | 409 | 游标对应文件已被替换 | 预留（当前未触发） |
| `BATON_E_NOT_INITIALIZED` 等事实层错误码 | — | — | **随事实层删除**（§4） |

新增错误码必须同时更新本表与 CLI 映射表（`src/shared/codes.ts` → 迁移后 `internal/shared/codes.go`），CI 会扫描代码里的 `BATON_E_` 字面量做一致性校验。

## 2 端点清单

14 条路径、16 个方法-路由对，全部在 `/api/v1` 下。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/health` | 探活与版本，**免鉴权** |
| GET | `/messages` | 聊天视图：消息 + 活跃度 + 冲突 |
| GET | `/timeline` | 三工具合并时间线（并行视图） |
| GET | `/turns` | 按轮聚合的会话详情 |
| GET | `/workspaces` | 工作区列表（已纳管 + 候选） |
| POST | `/workspaces` | 纳管一个目录 |
| POST | `/workspaces/active` | 切换当前工作区 |
| DELETE | `/workspaces` | 移除纳管 |
| GET | `/fs/list` | 单层列目录 |
| GET | `/fs/read` | 读文本 / 判定二进制与可预览类型 |
| GET | `/fs/raw` | 二进制回流（图片 / PDF / 音视频） |
| GET | `/fs/stat` | 取大小与 mtime |
| PUT | `/fs/write` | 写文本，带 `ifMtime` 冲突检测 |
| POST | `/focus` | 把目标智能体桌面窗口切到前台 |
| GET | `/route` | 按历史表现推荐工具 |
| GET | `/route/backtest` | 回测打分器（可评估性守卫） |

**通用查询参数**：凡涉及文件系统的读视图都接受 `?workspace=<绝对路径>`；缺省时用注册表里的 active，再退到进程启动目录。路径不存在时返回 400。

### 2.1 GET /health

```json
{ "ok": true, "version": "0.1.0", "workspace": "C:/sac/agent-baton" }
```

契约：免鉴权（桌面壳据此判断 sidecar / 内嵌服务是否就绪）。V0.1 的 `dispatch` 字段随 CLI 派发一起删除。

### 2.2 GET /messages

```
GET /api/v1/messages?agent=all&limit=120&workspace=C:/sac/sac/sheep
GET /api/v1/messages?agent=all&since=2026-12-13T02:00:00.000Z
GET /api/v1/messages?agent=workbuddy&before=<cursor>&limit=60
```

Query：`agent`（`all` 表示群聊，否则单聊；默认 `all`）、`limit`（1–200，默认 60）、`before`（排他游标，向上翻页）、`since`（增量游标）、`workspace`。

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
  "mode": "full",
  "cursor": "<opaque>",
  "activity": [{ "agent": "dsh", "events": 2315, "lastEventAt": "...", "running": false }],
  "conflicts": [],
  "skipped": []
}
```

**契约**：

1. `role` 只有 `user` / `assistant` / `tool`。连续工具事件合并为**一条** `tool` 消息，单卡上限 40 项。
2. `user` 与 `assistant` 的 `text` 是全文；`summary` 只用于列表与搜索。
3. `before` 排他，配合 `hasMore` 向上翻页。
4. `since` 是增量游标，响应带 `mode: full | incremental` 与 `cursor`；客户端原样回传 `cursor` 即可。增量模式下 `hasMore` 恒为 false，客户端按 `id` 去重合并，**不得覆盖已有历史**。
5. `activity` / `conflicts` 与 `/timeline` 同源同义，放在同一响应里，避免前端为同一批会话请求三次。
6. 单个工具读不到不报错，写入 `skipped`。

**实测成本**（`limit=120`，三工具合并）：首次全量 190,648 B / 72 ms；稳态增量 **454 B / 8 ms**；单聊全量 77,289 B / 18 ms、增量 282 B / 2 ms。

### 2.3 GET /timeline

```
GET /api/v1/timeline?limit=200
```

```jsonc
{
  "ok": true,
  "workspace": "C:/sac/agent-baton",
  "timeline": {
    "events": [{ "seq": 166, "ts": "...", "kind": "cmd", "target": "run_command",
                 "summary": "running", "ref": "", "agent": "datalens", "session": "session-..." }],
    "activity": [{ "agent": "dsh", "events": 2315, "lastEventAt": "...", "running": false }],
    "conflicts": [{ "target": "src/a.ts", "agents": ["workbuddy","dsh"], "firstAt": "...", "lastAt": "..." }]
  },
  "skipped": [{ "agent": "datalens", "reason": "未找到该项目在 CaDt-DataLens 下的会话" }]
}
```

**契约**：

1. `activity.running` 的窗口固定 90 秒，由服务端计算，前端不得自行推断。
2. `conflicts` 只统计 `mod` 事件，且要求不同 agent、同 `target`、10 分钟内；`cmd` / `read` 不计入。
3. 单个工具读不到不返回错误，写入 `skipped`。

### 2.4 GET /turns

```
GET /api/v1/turns?agent=workbuddy&limit=20&detail=<turnId>
```

```jsonc
{
  "agent": "workbuddy",
  "session": "<sessionId>",
  "sessionPath": "C:/Users/.../session.jsonl",
  "turns": [
    { "id": "<turnId>", "userInput": { "summary": "..." },
      "steps": [{ "kind": "reply", "target": "", "summary": "...", "failed": false, "content": "..." }],
      "fileCount": 3, "failures": 0 }
  ],
  "total": 42,
  "updatedAt": "2026-12-13T..."
}
```

**契约**：

1. 一轮以用户消息（`ask`）为界，其后的所有事件归为同一轮，直到下一个 `ask`。
2. 只有 `detail` 指定的那一轮保留回复全文，其余剥离 `content` 以控制体积。
3. 读不到会话时返回 422 + `BATON_E_STREAM_UNREADABLE`，`detail.availableWorkspaces` 给出已有会话的工作区（最多 8 个），前端据此提示换项目。
4. 会话文件可达 10MB 以上，服务端必须增量解析（按字节游标），暖态响应应在 10ms 内。

> `Turn` 的完整字段定义见 `src/domain/turns.ts`（迁移后 `internal/domain/turns.go`），上面只列接口契约保证存在的字段。

### 2.5 GET /workspaces

```jsonc
{
  "ok": true,
  "active": "C:/sac/agent-baton",
  "items": [{
    "path": "C:/sac/sac/sheep", "alias": "sheep",
    "addedAt": "...", "lastOpenedAt": "...",
    "registered": true, "exists": true,
    "markers": { "managed": false, "tools": ["workbuddy"], "conventions": ["AGENTS.md"] },
    "traces": [{ "tool": "workbuddy", "sessions": 3, "lastActiveMs": 1765... }],
    "sessions": 3, "lastActiveMs": 1765...
  }],
  "candidates": [ /* 同结构，registered: false，路径来自自动发现 */ ]
}
```

**契约**：`items` 来自注册表（`~/.baton/workspaces.json`），`candidates` 来自扫描三工具会话产物反查出的目录；自动发现结果缓存 60 秒，最多 200 条。

### 2.6 POST /workspaces

Body：`{ "path": "C:/sac/x", "alias": "可选" }`。目录不存在 / 不是目录 → 400。成功返回与 GET 相同的完整 payload（含新的 `active`）。

### 2.7 POST /workspaces/active

Body：`{ "path": "C:/sac/x" }`。未纳管的路径 → 404。成功返回 `{ "ok": true, "active": "..." }`。

### 2.8 DELETE /workspaces?path=…

移除纳管（不删磁盘文件）。移除当前 active 后回退到列表第一个。返回与 GET 相同的 payload。

### 2.9 GET /fs/list

```
GET /api/v1/fs/list?path=apps/ui
```

```jsonc
{
  "ok": true, "root": "C:/sac/agent-baton", "path": "apps/ui",
  "entries": [{ "name": "js", "path": "apps/ui/js", "type": "dir", "size": 0,
                "mtime": 1765..., "ext": "" }]
}
```

**契约**：

1. 单层，不递归、不建索引。
2. 目录在前，同类按名称不区分大小写排序（与 VSCode 一致）。
3. `.git` `node_modules` `dist` `build` `.next` `target` `.cache` `.turbo` 不展示。
4. 路径越界（`..`、符号链接、盘符切换）→ **403**。

### 2.10 GET /fs/read

```
GET /api/v1/fs/read?path=README.md
```

按内容分流，`kind` 有五种：

```jsonc
// 文本（≤ 2MB，UTF-8）
{ "ok": true, "kind": "text", "root": "...", "path": "README.md",
  "size": 3825, "mtime": 1765..., "text": "# Baton\n...", "lines": 120, "eol": "lf" }

// 过大
{ "ok": true, "kind": "too-large", "size": 2097153, "mtime": 1765... }

// 二进制（NUL 探测命中，或非 UTF-8）
{ "ok": true, "kind": "binary", "size": 1024, "mtime": 1765..., "reason": "非 UTF-8 编码" }

// 可按二进制预览：image / pdf / media
{ "ok": true, "kind": "image", "size": 2048, "mtime": 1765..., "mime": "image/png", "ext": ".png" }
```

**契约**：

1. 判定顺序：大小上限（2MB）→ 扩展名 → NUL 探测 → UTF-8 校验。扩展名优先，因为图片/PDF 必然是二进制但「可预览」。
2. 出现 `U+FFFD` 视为非 UTF-8：能看不能改，避免把编码问题带进保存链路。
3. 目标是目录 → 400。

### 2.11 GET /fs/raw

同一个 `path` 参数，直接回流字节：`Content-Type` 按扩展名，`Content-Length` 精确，`Cache-Control: no-store`，`X-Content-Type-Options: nosniff`，`Content-Security-Policy: default-src 'none'`（SVG 可能内嵌脚本）。

上限 32MB，超出 → 413。前端必须用 `fetch` + blob URL 加载（鉴权走 `Authorization` 头，`<img src>` 带不了头）。

### 2.12 GET /fs/stat

```json
{ "ok": true, "size": 3825, "mtime": 1765..., "dir": false }
```

### 2.13 PUT /fs/write

```jsonc
// 请求
{ "text": "...", "ifMtime": 1765... }
// 成功
{ "ok": true, "root": "...", "mtime": 1766..., "size": 3830 }
// 冲突
{ "ok": false,
  "error": { "code": "BATON_E_FILE_STALE", "message": "文件已被外部修改或缺少版本号，未写入" },
  "current": { "text": "...", "mtime": 1765... } }
```

**契约**（三条都是硬的）：

1. **已存在的文件必须带 `ifMtime`**，缺失也返回 409——不带就等于留了静默覆盖 agent 改动的后门。
2. mtime 比较容差 ±1ms（文件系统精度）。
3. 内容上限 4MB，超出 → 413。目标不存在时允许创建（走父目录越界校验）。

### 2.14 POST /focus

```jsonc
// 请求
{ "agent": "workbuddy" }   // 只接受 workbuddy / dsh / datalens
// 成功
{ "ok": true, "agent": "workbuddy", "title": "<窗口标题>", "activated": true }
// 窗口找到了但系统拒绝前台化（任务栏已闪动提示）
{ "ok": true, "agent": "workbuddy", "title": "<窗口标题>", "activated": false }
// 目标未打开 → 404；非白名单 agent / 非 POST → 400
{ "ok": false, "error": { "code": "BATON_E_USAGE", "message": "未找到 workbuddy 的窗口" } }
```

**契约**：

1. 只接受白名单 agent，不接受任意进程名或路径——否则这就是个「远程激活任意窗口」的接口。
2. 匹配顺序：精确 exe 名优先，窗口标题兜底（且排除 chrome / msedge 进程，浏览器标签页标题里也可能出现同名）。
3. 只做激活，**不注入任何输入**。
4. `activated: false` 不是失败：`SetForegroundWindow` 被系统拒绝很常见（前台化限制），此时已用 `FlashWindowEx` 闪动任务栏，前端应提示「已复制，窗口已闪动」而不是报错。
5. 剪贴板投递依赖它：复制后双击好友切窗口，再 Ctrl+V。

### 2.15 GET /route

```
GET /api/v1/route?task=实现一个导出功能
```

```jsonc
{
  "ok": true, "task": "实现一个导出功能",
  "recommendation": "workbuddy",
  "scores": [{ "agent": "workbuddy", "score": 0.62, "reasons": ["近 20 轮失败 1 次", "..."] }],
  "skipped": [{ "agent": "dsh", "reason": "未找到该项目在 dsh 下的会话" }],
  "note": "基于本地历史会话的启发式打分，样本不足时仅供参考"
}
```

**契约**：`scores` 必须带 `reasons`，且 `reasons` 内含具体数字；数据不足时显式写「样本偏少」，不得只给分数。

### 2.16 GET /route/backtest

候选工具少于 2 个时**不得**返回命中率（恒为 1.0 会误导）：

```jsonc
{ "ok": true, "evaluable": false, "reason": "只有 1 个工具具备历史数据，无法评估区分度", "agents": ["workbuddy"] }
```

可评估时返回 `{ ok, evaluable: true, overall, sample, perAgent: [{ agent, total, matched, rate }], note }`，`note` 必须声明这是样本内评估、偏乐观。

## 3 CLI 契约

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 业务错误（错误码可读，用户可处理） |
| 2 | 用法错误（参数不对） |
| 3 | 内部错误（不可恢复，需报 bug） |

`--json` 时错误也以 JSON 输出到 stdout，格式与 HTTP 错误体一致；否则输出人类可读文本到 stderr。

保留的命令（其余随事实层删除）：

```
baton workspace [scan|add|use|remove]
baton serve [--port 7788|0] [--json]
baton stream [--stats] [--limit 50]
```

## 4 已作废

以下内容在 V0.1 里存在，但从未进入生产路径，随事实层一并删除，仅保留记录：

| 作废对象 | 原因 |
| --- | --- |
| `/projects` `/facts` `/facts/:id/**` `/stats` `/stream/:agent` `/stream/:agent/promote` `/events` | 事实同步层（V1 定位）已由 V3「双向控制台」取代；控制台从未调用 |
| Adapter 接口（`detect` / `pull` / `inject` / `capture` / `watch`） | 插件协议只用于已废弃的 UIA 写入；读取走会话产物，不经过 Adapter |
| `/send` `/channels` `/dispatch` | 跨智能体投递不做；发送退化为前端剪贴板（复制 → `/focus` 切窗口 → Ctrl+V） |

Adapter 协议本身另见 `ADAPTER-PROTOCOL.md`（同样归档）。

## 5 版本兼容

| 变更 | 处理 |
| --- | --- |
| 新增可选请求字段 | 兼容，不升版本 |
| 新增响应字段 | 兼容，客户端必须忽略未知字段 |
| 新增端点 | 兼容 |
| 修改字段语义 / 删除字段 | 不兼容，升 `/api/v2` |
| 删除端点 | 不兼容，需在本文件 §4 留记录并同步 ADR |
