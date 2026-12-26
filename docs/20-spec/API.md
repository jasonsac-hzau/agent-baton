# Baton 接口规范

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-001 |
| 版本 | V1.9 |
| 状态 | 生效（2026-12-23 模型思考过程/中间步骤事件与过程流渲染） |
| 最后更新 | 2026-12-23 |
| 依赖文档 | `../10-architecture/ARCHITECTURE.md`、`../20-spec/EVENT-MODEL.md` |

本文件是**当前实现**的契约，不是设计稿。与 `src/server/**`（Node 版）或迁移后的 `apps/desktop-go/internal/server/**` 冲突时，以本文件为准；需要偏离先改本文件。

> **V1.0 的变更**：V0.1 里的事实层端点（`/projects` `/facts` `/stats` `/stream/:agent` `/events`）与 Adapter 接口从未在生产路径使用，随事实层一并作废，见 §4。旧文档只登记了 `/messages` 一条，其余 13 条处于「代码有、文档无」状态，这正是迁移期最大的风险来源。
>
> **V1.1 的变更**：新增本软件 Harness 会话接口 `/harness/sessions*`（ADR-033）与外部工作区摘要接口 `/external/workspaces`（ADR-034）；既有端点契约不变。前端不再单设时间线/轮次页面，但 `/timeline`、`/turns` 保留。
>
> **V1.2 的变更**：新增 Harness agent 运行接口 `/harness/sessions/run|events|cancel|input|usage` 与 `/harness/approvals`（ADR-035～038，§2.21）；旧 `/harness/sessions*` 语义不变；事件日志 `events.jsonl` 为事实来源，桌面端新接口由 AssetHandler 同源分发。
>
> **V1.3 的变更**：新增 `GET/PUT /harness/config`（多来源 key 自动检测、提供商/模型选择）与 `GET /harness/account`（API key 余额、订阅下次刷新时间）；`/sessions/run` 增加可选 `provider` 字段，事件增加 `provider/durationMs/tokensPerSecond/rateLimits/resetAt`（ADR-040，§2.22）。
>
> **V1.4 的变更**：新增 `POST /harness/memory/dream`、`memory_save` 工具、turn 后记忆提取（rules/hybrid）与自动 dream（ADR-041，§2.23）；事件新增 `memory.saved` / `memory.dreamed`。
>
> **V1.5 的变更**：按 Codex 风格重构模型设置（ADR-042，§2.22）：`providers.json` v2 只保存传输/模型配置（`envKey`、请求头、超时、`modelMeta`），凭据独立保存到 `auth.json`（旧版 `apiKey` 自动迁移）；`PUT /harness/config` 新增独立 `credential` 块；模型目录与上下文窗口/最大输出参与 turn 启动快照。
>
> **V1.6 的变更**：新增 `POST /harness/config/discover`（模型目录自动探测 + 连通测试）；新增 `opencode-go` 预设与 OpenCode Go `/usage` 订阅额度（`subscription.quotas`）；设置页改为弹窗并统一自定义下拉/多选控件，主界面新增订阅额度/余额与底部 token 速率展示（ADR-043）。
>
> **V1.7 的变更**：Harness 工作区使用独立注册表 `~/.baton/harness/workspaces.json`，与外部工作区注册表 `~/.baton/workspaces.json` 完全分离；新增 `GET/POST /harness/workspaces` 与 `POST /harness/workspaces/pick`（桌面端原生文件夹选择器）；`POST /harness/sessions` 接受任意已存在的本地目录；Wails Windows 资产处理器无法流式 flush，桌面端 `harness-agent` 改为短轮询事件 JSON（浏览器 `baton serve` 仍用 SSE）；`ask_user` 工具消息渲染为可见的 Harness 提问消息（ADR-045）。
>
> **V1.8 的变更**：桌面端 Harness 事件流由短轮询改为 `127.0.0.1` 随机端口的本地 WebSocket（`/api/v1/harness/events/ws`，token 经 subprotocol、Host/Origin 校验、`subscribe{sessionId,since}` 重放 + 实时推送）；新增桌面同源 `GET /api/v1/harness/stream-info` 返回 WS 地址与临时 token；浏览器 `baton serve` 保持 SSE 不变（ADR-046）。
>
> **V1.9 的变更**：模型全流程事件补齐——`model.request` 发出后前端显示“模型正在响应…”占位；新增 `model.reasoning.delta` 流式思考过程事件；`model.response` 增加 `reasoning`（完整思考过程）与 `reasoningStreamed`，并保留 `toolCalls` 标记中间步骤；Provider 解析 OpenAI-compatible `reasoning_content`/`reasoning` 与 Anthropic `thinking`/`thinking_delta`；会话投影消息增加 `reasoning` / `intermediate`；前端结论前过程流（思考/工具调用/中间回复）默认展开、可手动折叠。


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

17 条路径、21 个方法-路由对，全部在 `/api/v1` 下。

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
| GET | `/harness/sessions` | 本软件 Harness：按注册表工作区分组的会话摘要 |
| POST | `/harness/sessions` | 本软件 Harness：新建会话 |
| GET | `/harness/sessions/messages` | 本软件 Harness：读取会话消息 |
| POST | `/harness/sessions/messages` | 本软件 Harness：追加用户消息（只落库，不调用模型） |
| GET | `/external/workspaces` | 外部工作区：按 Harness 分组的工作区与会话摘要 |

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
>
> 前端当前不单列「时间线」「轮次」模块（相关信息在「消息传递 · 群聊」中体现）；这两个端点保留给 CLI / 调试与后续页面，契约不变。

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

### 2.17 GET /harness/sessions

本软件 Harness 的会话列表，按 **Harness 独立工作区注册表**（`~/.baton/harness/workspaces.json`）与历史会话所属目录分组合并（包含没有会话的工作区）：

```jsonc
{
  "ok": true,
  "active": "C:/sac/sac/sheep",
  "groups": [{
    "workspace": "C:/sac/sac/sheep",
    "alias": "sheep",
    "sessions": [{
      "id": "hs-1766...-a1b2", "workspace": "C:/sac/sac/sheep",
      "title": "排查三工具当前状态与待办", "createdAt": "...", "updatedAt": "...",
      "preview": "把还没解决的并发修改…", "messageCount": 2
    }]
  }]
}
```

**契约**：`groups` 覆盖 Harness 独立注册表工作区与存在历史会话的工作区（无会话时 `sessions: []`）；**不读取外部工作区注册表**，外部模块纳管不产生 Harness 分组；会话按 `updatedAt` 倒序；`active` 为 Harness 注册表 active（可为 null）。存储位于 `~/.baton/harness/sessions/<id>.json`（ADR-033/045）。

### 2.18 POST /harness/sessions

Body：`{ "workspace": "C:/sac/sac/x" }`（可空，空则取最近使用的 Harness 工作区，再退到进程启动目录）。`workspace` 只需是**任意已存在的本地目录**（不要求先加入外部工作区注册表）；目录不存在 → 400 `BATON_E_USAGE`。创建时把工作区登记到 `~/.baton/harness/workspaces.json` 并设为 active。成功 → `{ "ok": true, "session": { ...摘要字段..., "messages": [] } }`；新建会话默认标题「新会话」、`messageCount: 0`。

### 2.19 GET/POST /harness/sessions/messages

```
GET  /api/v1/harness/sessions/messages?id=<sessionId>
POST /api/v1/harness/sessions/messages   { "id": "<sessionId>", "text": "..." }
```

- GET：`{ "ok": true, "session": { ...摘要字段..., "messages": [{ "id", "role", "agent", "ts", "text", "tools": [] }] } }`；会话不存在 → 404 `BATON_E_USAGE`（缺 `id` → 400）。
- POST：追加一条 `role: "user"` 消息并落库；首条用户消息会把标题从「新会话」更新为文本前 24 个字符，并更新 `preview` / `updatedAt` / `messageCount`；**不调用模型、不生成助手回复**。成功返回与 GET 同结构的最新会话详情；`text` 为空 → 400，会话不存在 → 404。
- `id` 只接受 `[A-Za-z0-9_-]`，非法值按不存在/参数错误处理，禁止路径穿越。

### 2.20 GET /external/workspaces

```
GET /api/v1/external/workspaces?harness=workbuddy[&workspace=C:/sac/agent-baton]
```

```jsonc
{
  "ok": true,
  "harness": "workbuddy",
  "groups": [{
    "workspace": "C:/sac/sac/sheep",
    "alias": "sheep",
    "registered": true,
    "active": true,
    "sessions": [{ "id": "session-fixture-01", "title": "把服务拉起来，前后端同源", "updatedAt": "2026-12-18T..." }]
  }]
}
```

**契约**：

1. `harness` 只接受 `workbuddy` / `dsh` / `datalens`，其余 400 `BATON_E_USAGE`。
2. 工作区 = 注册表 `items` ∪ `workspace.Discover()` 候选，仅输出该 harness 有痕迹或会话的工作区；`workspace` 参数用于可选过滤。
3. `sessions` 按 mtime 倒序，单工作区最多 50 条；标题取会话首条用户提问（截断），datalens 优先 meta `title`；解析失败回退 sessionId，不返回 500。
4. 条目只读展示用，不提供指定会话的消息解析；消息仍通过 `/messages` 读取最新会话。

## 2.21 Harness agent 运行接口（V1.2）

> 旧 `/harness/sessions*`（§2.17–2.19）保持兼容：`/sessions/messages` 仍只记录用户消息（剪贴板语义）。
> 真实 agent 执行走下列新接口；事件日志 `~/.baton/harness/sessions/<id>.events.jsonl` 为事实来源。
> 浏览器模式需 Bearer token；桌面端由 `server.NewAssetHandler` 同源分发 `/api/v1/harness/*` 新端点（与 `/fs/*` 同级，无 token）。
> Harness 需要配置模型环境变量（`BATON_HARNESS_MODEL` + `BATON_HARNESS_API_KEY`，本地 base URL 可免 key）才可运行；未配置时 `/run` 返回 400 `BATON_E_USAGE`。

### GET/POST /api/v1/harness/sessions/run

`POST` 启动一轮 turn 并立即返回（执行在后台，事件通过 events 读取）。

请求体：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `sessionId` | string | 可选；为空时按 `workspace` 新建会话 |
| `workspace` | string | 新建会话时必填，须已纳管（桌面端为纳管工作区）；已有会话可省略 |
| `text` | string | 必填，用户消息 |
| `mode` | string | 可选：`plan` / `guarded` / `yolo`，默认会话运行时 `guarded` |
| `model` | string | 可选，覆盖默认模型 |

响应：`{ ok, sessionId, turnId, workspace, mode, model }`。同会话已有活动 turn → 409；会话/工作区不存在 → 404/400。

### GET /api/v1/harness/sessions/events

查询参数：`sessionId`（必填）、`since`（int64，默认 0）、`follow`（`1`/`true` 时为 SSE）。

- 普通响应：`{ ok, sessionId, events: [...], lastSeq, active, activeTurnId?, usage }`（`events` 仅返回 `seq > since`）。
- `follow=1`：`Content-Type: text/event-stream`，每帧 `id: <seq>\nevent: <type>\ndata: <Event JSON>\n\n`；已存在事件先补发，随后实时推送，15s 发 `: ping` 注释帧。
- **桌面端说明（V1.8，ADR-046）**：Wails v3 Windows 的 WebView AssetHandler 将整个响应缓冲到 `Finish` 才交给 WebView2，SSE 无法增量到达前端；桌面端改走本地 loopback WebSocket 事件流（见下方「桌面端事件 WebSocket」），不再轮询 events JSON。浏览器 `baton serve` 仍使用 `follow=1` SSE；两种传输事件均源自同一 `events.jsonl`，客户端以 `since=lastSeq` 续传与缺口补拉。
- `Event = { v: 1, seq, ts, type, turnId?, data? }`；事件类型见 `docs/60-harness/DESIGN.md` §3 与 `internal/agent/event`。模型调用各阶段均产生事件：`model.request`（首 token 前，前端显示“模型正在响应…”）、`model.reasoning.delta`（`data: {step, text}` 思考过程增量）、`model.delta`（正文增量）、`model.response`（`reasoning` 完整思考过程、`reasoningStreamed`、`text` 正文、`toolCalls` 工具调用；`text` 为空且 `reasoning` 非空时前端保留思考消息）；`tool.call` / `tool.result` 推送工具流程。`model.response` 仅含 `toolCalls`（如 `ask_user`）且 `text` 为空时，前端将 `ask_user` 的 `question/target` 渲染为可见的 Harness 消息。
- `usage` 字段：`{ requests, inputTokens, cachedInputTokens, outputTokens, totalTokens, compactions, compactionSavedTokens, toolCalls, toolFailures, turnCount }`。

### GET /api/v1/harness/stream-info（V1.8，仅桌面模式）

桌面端同源 GET（Wails AssetHandler，无 token；浏览器 `baton serve` 未注入该能力时返回 404）返回本地事件流信息：

```jsonc
{ "ok": true, "url": "ws://127.0.0.1:<port>/api/v1/harness/events/ws", "token": "<64 hex>" }
```

### WebSocket /api/v1/harness/events/ws（V1.8，仅桌面模式）

监听 `127.0.0.1:0` 的随机端口，token 使用 `crypto/rand` 生成 32 字节 hex。

- **握手**：只接受 GET；Host 只允许回环且端口与监听端口一致（`127.0.0.1` / `localhost` / `::1`）；Origin 只允许为空（非浏览器客户端）或 `http://wails.localhost` / `https://wails.localhost` / 同端口 `http://127.0.0.1:<port>` / `http://localhost:<port>`；`Sec-WebSocket-Protocol` 必须同时包含 `baton.v1` 与 `baton.token.<token>`（常量时间比较）。校验失败依次返回 400/401/403；成功后协商子协议 `baton.v1`。
- **客户端 → 服务端 JSON**：
  - `{ "op": "subscribe", "sessionId": "<id>", "since": <seq> }`：先 `Runner.Subscribe` 订阅，再读取 `events.jsonl` 按序重放 `seq > since`，随后推送实时事件；同一会话重复 subscribe 会替换旧订阅并从新 `since` 重放（用于重连/缺口修复）。
  - `{ "op": "unsubscribe", "sessionId": "<id>" }`：取消该会话订阅。
- **服务端 → 客户端 JSON**：
  - `{ "type": "event", "sessionId": "<id>", "event": <Event> }`
  - `{ "type": "error", "sessionId"?: "<id>", "message": "..." }`（会话不存在、非法消息等）
- **生命周期与背压**：每连接 reader + writer goroutine，20s 服务端 ping 帧；每连接出站队列上限 256 帧，队列满或写失败即断开连接，前端带最新 `since` 重连并由 subscribe 重放补齐；单连接最多 16 个活动连接。
- **失效/删除**：`stream-info` 仅由桌面壳注入；桌面退出/`OnShutdown` 时关闭监听与所有连接（端口释放）。浏览器模式不启动该服务。

### POST /api/v1/harness/sessions/cancel

请求 `{ sessionId, turnId? }`：取消当前 turn（`turnId` 为空或匹配当前 turn）；成功 `{ ok: true }`；空闲/不匹配 → 409。

### POST /api/v1/harness/sessions/input

请求 `{ sessionId, text, kind? }`：`kind ∈ followup|steer|inject`（默认 `followup`）。
空闲时 `followup` 直接启动新 turn；`steer`/`inject` 在活动 turn 的下一步前消费；空闲且非 followup → 409。

### GET /api/v1/harness/sessions/usage?sessionId=

响应 `{ ok, sessionId, usage, active, activeTurnId? }`（从事件日志汇总）。

### POST /api/v1/harness/approvals

请求 `{ sessionId, approvalId, decision }`；`decision ∈ allowed-once|rejected|always`（`always` 写入会话级允许列表，仅对同一工具调用/命令生效）。
成功 `{ ok: true, decision }`；审批不存在、已处理或 session 不匹配 → 409；非法 decision → 400。
审批超时（10 分钟）、取消或没有审批界面时按拒绝处理（fail-closed）；审批请求/结果分别写入 `tool.approval_requested` / `tool.approval_resolved` 事件。


## 2.22 Harness 模型配置、多来源凭据与账户信息（V1.6）

> 重构于 2026-12-22（ADR-042/043）：采用 Codex 风格将**提供商传输配置**与**凭据**分离；新增模型发现与订阅额度。
> 浏览器模式需 Bearer token；桌面端由 `server.NewAssetHandler` 同源分发 `/api/v1/harness/*`（与 `/fs/*` 同级）。

### 配置与凭据模型

- **内置预设**（id）：`baton`（`BATON_HARNESS_*` 兼容环境变量）、`openai`、`anthropic`、`deepseek`、`zai`、`bigmodel`、`kimi`、`minimax`、`qwen`、`openrouter`、`opencode-go`（baseUrl `https://opencode.ai/zen/go/v1`）、`gemini`、`siliconflow`、`xai`；另可在本地配置自定义提供商（`openai-compatible` 或 `anthropic` 协议）。
- **传输配置**（`~/.baton/harness/providers.json`，版本 2，原子写 0600，**不含明文 key**）：每个提供商可配置 `label`、`kind`、`baseUrl`、`models`、`model`、`envKey`、`envKeyInstructions`、`headers`（静态请求头）、`envHeaders`（请求头名 → 环境变量名，请求时解析，环境变量缺失/为空则不发送）、`timeoutMs`（0 表示默认，最大 600000）、`modelMeta`（按模型的 `displayName/contextWindow/maxOutputTokens` 覆盖）。
- **凭据**（`~/.baton/harness/auth.json`，版本 1，原子写 0600）：`credentials[providerId].apiKey`。HTTP 响应只返回 `keyConfigured/keySource/keyMasked/credentialSaved`，不返回明文 key。旧版 `providers.json` 中的 `apiKey` 在读取时仍兼容，下一次 `PUT` 自动迁移到 `auth.json` 并从配置文件清除。
- **Key 来源优先级**：`auth.json` 保存的 key（`keySource=settings`）> 显式 `envKey`（若配置则替代预设环境变量列表）> 预设环境变量（`keySource=env:<NAME>`）> 外部 CLI 配置（`openai` 读取 `~/.codex/auth.json` 的 `OPENAI_API_KEY`，`keySource=codex-auth`；`anthropic` 读取 `~/.claude/settings.json` 的 `env.ANTHROPIC_AUTH_TOKEN`/`ANTHROPIC_API_KEY`/`ANTHROPIC_BASE_URL`，`keySource=claude-settings`）。
- **模型目录**：每个提供商的 `models` 归一化为 `modelCatalog: [{ slug, displayName?, contextWindow?, maxOutputTokens?, source: preset|config|discovered|synthetic }]`；`modelMeta` 覆盖项标记 `source=config`，模型发现结果标记 `source=discovered`。设置页输入 Key 后可调用 `POST /harness/config/discover` 自动探索模型目录并勾选启用。启动 turn 时按模型目录解析并固化本次的 `contextWindow/maxOutputTokens`（用于上下文可用窗口、压缩阈值与请求 `max_tokens`）；运行中的配置修改只影响之后的 turn。
- **活动选择**：本地配置 `activeProvider/activeModel` 优先；未配置时自动选择第一个已检测到 key 的提供商（按预设顺序）；模型未指定时取该提供商已保存模型 / 预设默认模型 / 首个模型。
- **路由**：`POST /harness/sessions/run` 的 `provider` / `model` 可选；`model` 支持 `provider::model` 形式；解析后的 `provider/model` 回填进响应与事件。适配器按解析后的 `headers/envHeaders/timeoutMs` 发送请求。

### GET /api/v1/harness/config

响应：

```json
{
  "ok": true,
  "config": {
    "activeProvider": "deepseek",
    "activeModel": "deepseek-chat",
    "providers": [{
      "id": "deepseek", "label": "DeepSeek", "kind": "openai-compatible", "baseUrl": "https://api.deepseek.com/v1",
      "models": ["deepseek-chat", "deepseek-reasoner"], "selectedModel": "deepseek-chat",
      "envKey": "", "defaultEnvKey": "DEEPSEEK_API_KEY", "envKeyInstructions": "",
      "headers": {}, "envHeaders": {}, "timeoutMs": 0,
      "credentialSaved": false, "keyConfigured": true, "keySource": "env:DEEPSEEK_API_KEY", "keyMasked": "sk-…9876",
      "modelCatalog": [{ "slug": "deepseek-chat", "source": "preset" }],
      "isCustom": false, "active": true
    }],
    "warnings": []
  }
}
```

### PUT /api/v1/harness/config

请求体（字段均可选；传输配置与凭据分开）：

```json
{
  "activeProvider": "openai", "activeModel": "gpt-4.1",
  "provider": {
    "id": "openai", "label": "OpenAI（可选）", "kind": "openai-compatible|anthropic（仅自定义/与预设一致时生效）",
    "baseUrl": "https://api.openai.com/v1",
    "envKey": "OPENAI_API_KEY", "envKeyInstructions": "可选提示",
    "headers": { "X-Team": "core" }, "envHeaders": { "X-Trace": "TRACE_ENV" },
    "timeoutMs": 0,
    "models": ["gpt-4.1"], "model": "gpt-4.1",
    "modelMeta": { "gpt-4.1": { "displayName": "GPT-4.1", "contextWindow": 100000, "maxOutputTokens": 2048 } }
  },
  "credential": { "providerId": "openai", "apiKey": "sk-...", "clear": false }
}
```

- `credential.providerId` 可省略（取 `provider.id`）；`credential.apiKey` 非空写入 `auth.json`，`credential.clear: true` 只清本地保存的 key（环境变量仍会被检测）。
- 兼容旧字段 `provider.apiKey` / `provider.clearKey`，服务端会归一化为 `credential`；不再写入 `providers.json`。
- `provider.headers` / `provider.envHeaders` 传空对象可清除；`envKeyInstructions` 传空串可清除；`modelMeta` 按模型合并，传 `{ "model": {} }` 清除该模型覆盖；`baseUrl` 传 `""` 可清除覆盖回退 env/预设默认；`timeoutMs` 需在 0–600000 之间。
- 新增自定义提供商：`id` 需匹配 `^[a-z0-9][a-z0-9._-]{0,47}$` 且必须提供合法 `baseUrl`；`kind` 默认 `openai-compatible`。
- 切换 `activeProvider` 且未同时给 `activeModel`/`provider.model` 时，活动模型回退该提供商默认/首个模型。
- 成功返回同 GET 的 `{ ok, config }`；非法 id/baseUrl/kind/envKey/headers/timeoutMs/modelMeta/未知 activeProvider/凭据目标 → 400 `BATON_E_USAGE`。

### POST /api/v1/harness/config/discover

探测提供商模型目录并顺带完成连通测试（GET `{baseUrl}/models` 或兼容路径）。请求字段均可选，可携带尚未保存的表单值；省略时回退到已保存配置/环境检测：

```json
{
  "providerId": "opencode-go",
  "baseUrl": "https://opencode.ai/zen/go/v1",
  "kind": "openai-compatible",
  "envKey": "OPENCODE_API_KEY",
  "apiKey": "oc_sk_...",
  "headers": { "X-Team": "core" },
  "envHeaders": { "X-Trace": "TRACE_ENV" },
  "timeoutMs": 15000
}
```

响应 `{ ok, result }`；`result = { providerId?, endpoint, connected, latencyMs, models?, error? }`：

- `models` 为 `ModelInfo` 数组（`slug/displayName/contextWindow/maxOutputTokens/source=discovered`）；OpenCode Go 自动过滤 `decision`/`embedding` 等非聊天模型（当前返回 32 个 chat 模型）。
- 网络/HTTP 鉴权失败时 HTTP 200 且 `connected=false`、`error` 为错误说明；缺少 baseUrl/key、非法 kind/headers/超时 → 400 `BATON_E_USAGE`。

### GET /api/v1/harness/account?providerId=

查询当前/指定提供商的账户信息。响应 `{ ok, account }`；无 key 或未知 provider → 400。

```json
{
  "ok": true,
  "account": {
    "providerId": "deepseek", "providerLabel": "DeepSeek", "kind": "api-key",
    "balance": { "display": "CNY 12.34", "amount": 12.34, "currency": "CNY", "updatedAt": "2026-12-21T10:00:00Z" },
    "subscription": { "planType": "plus", "nextResetAt": "2026-12-21T11:00:00Z", "note": "额度重置时间（来自最近一次额度限制提示）" },
    "note": "已用 $2.50", "error": "", "updatedAt": "2026-12-21T10:00:00Z"
  }
}
```

- `kind=api-key`：按提供商探测余额——`deepseek`：`GET https://api.deepseek.com/user/balance`；`openrouter`：`GET https://openrouter.ai/api/v1/key`；自定义提供商尝试 one-api/new-api 兼容的 `/v1/dashboard/billing/subscription` + `/usage`；其它提供商返回 `note="该提供商未提供 API key 余额查询接口"`，不视为错误。
- `kind=subscription`：包含各额度窗口 `subscription.quotas: [{ id, label?, status?, usedPercent, remainingPercent, windowMinutes?, resetsAt? }]`。
  - `opencode-go` 调用 `GET {baseUrl}/usage`（如 `https://opencode.ai/zen/go/v1/usage`），映射 `rolling`（5 小时）、`weekly`（每周）、`monthly`（每月）三个窗口；`planType="OpenCode Go"`，`nextResetAt` 取最早未到期窗口的重置时间。
  - 其它订阅账号从模型响应头 `x-codex-*`（`x-codex-plan-type`、`x-codex-primary/secondary-used-percent/window-minutes/resets-in-seconds|resets-at`、`x-codex-credits-*`）识别，返回 `planType`、`nextResetAt` 与 primary/secondary 额度窗口。
- 额度错误（`429`/`insufficient_quota` 等）中的 `Retry-After` 或“限额将在 YYYY-MM-DD HH:MM:SS 重置”会解析为 `resetAt`（合理窗口：过去 1 天 ~ 未来 35 天），并进入 `turn.failed.resetAt`、`model.response.rateLimits` 与账户信息的 `subscription.nextResetAt`。
- 模型事件扩展：`model.request` 增加 `provider`；`model.response` 增加 `provider`、`durationMs`、`tokensPerSecond`（输出 tokens / 耗时）与可选 `rateLimits`；`turn.failed` 增加可选 `resetAt`/`retryAfterMs`/`providerCode`。前端在主界面输入区左侧显示余额或订阅剩余额度摘要，上下文圆环面板显示完整额度窗口，底部显示最近一次模型 token 速率。


## 2.23 Harness 记忆提取与 dream 整理（V1.4）

### 自动提取（turn 完成后，非阻塞）

- 配置：`BATON_HARNESS_MEMORY_EXTRACT=off|rules|hybrid`（默认 `rules`）；`BATON_HARNESS_MEMORY_DREAM_INTERVAL=24h`（默认 24h，`off`/`0` 关闭自动 dream）。
- 触发：仅当用户消息命中长期记忆提示词（`记住/remember/以后/今后/从今以后/偏好/习惯/prefer/always/never/from now on` 等）才启动后台 goroutine，普通任务不产生额外 I/O 或模型调用。
- `rules`：确定性规则按句子提取（最多 3 条），来源 `source=rule`；明确长期提示的条目 `pinned=true`；`project` 类自动落入 `workspace` 作用域，其余落入 `user` 作用域；含密钥/密码/令牌的候选跳过并记录 warning；问句、一次性任务（“这次/暂时”）跳过。
- `hybrid`：规则未提取到任何条目时，调用当前 turn 的模型做补充提取（严格 JSON、最多 3 条、confidence <0.7 丢弃、含密钥丢弃、`source=model`、默认 `pinned=false`）；模型调用失败不影响主流程，只记 `warning(code=memory_extract)`。
- 提取结果经与现有记忆、`AGENTS.md` 去重后写入；新增/更新写入事件 `memory.saved { id, name, type, scope, action, source }`；满足间隔时自动执行 dream 并写入 `memory.dreamed { before, after, archived, updated, merged, modelUsed }`。
- 落盘限制：单条正文 ≤4000 字符；单作用域 active 上限 200 条；疑似密钥内容拒绝（`ErrMemorySecret`）。

### `memory_save` 工具

- 工具参数：`content`（必填）、`name`、`description`、`type ∈ user|feedback|project|reference`、`pinned`、`scope ∈ user|workspace`。
- 权限：非只读工具——`plan` 模式拒绝，`guarded` 需要用户审批，`yolo` 允许；写入成功/更新后发出 `memory.saved`。
- 去重：与已有记忆规范化标点后相同/被包含视为 `duplicate`（返回“已存在”）；新内容更长且覆盖已有非 pinned 条目时更新（`updated`）；与工作区 `AGENTS.md`/override 重复时 `skipped`（`duplicate-of-workspace-instruction`）；含密钥返回工具错误 `memory_rejected`。

### POST /api/v1/harness/memory/dream

请求体（可选）：`{ "workspace": "<路径，默认当前工作区>", "useModel": false }`。

响应：`{ "ok": true, "report": { "before": 9, "after": 4, "archivedIds": ["user:dup-pin"], "updatedIds": [], "mergedIds": ["user:dup-pin"], "warnings": [], "modelUsed": false, "indexRebuilt": true } }`。

Dream 规则：

1. **pinned 保护**：`pinned=true` 记忆永不自动归档或改写；与 pinned 重复的非 pinned 条目会被归档。
2. **确定性去重**：规范化正文后相同，或同类型下较短内容被较长内容包含（短内容 ≥8 字符）→ 保留更长/更新的一条，归档其余。
3. **过期归档**：带 `expiresAt` 且已过期的非 pinned 条目归档。
4. **跨作用域去重**：`workspace` 记忆优先于 `user` 记忆，归档 user 侧重复的非 pinned 条目。
5. **数量上限**：每作用域 active 超过上限（默认 200，可传 `MaxEntries`）时，按 `reference < project < feedback < user`、更旧优先归档非 pinned 条目。
6. **模型整理（`useModel=true` 且当前有活动 provider/model）**：模型只看到非 pinned 的 active 条目（最多 60 条、正文截断 500 字符/条），返回 `archiveIds` 与 `updates`；服务端只接受存在且非 pinned 的 active 条目，校验正文非空/≤4000/不含密钥，更新记为 `source=dream`；模型不能新增条目、不能触碰 pinned。
7. **索引重建**：整理后重写 `~/.baton/memory/MEMORY.md` 与 `<workspace>/.baton/memory/MEMORY.md`（仅 active，pinned 带 `[pinned]` 标记，加载器忽略该文件）。
8. **自动 dream 节流**：`MaybeDream` 记录 `~/.baton/memory/.dream-state.json` 中按工作区的上次整理时间；未到间隔或已有整理在运行时跳过（`TryLock`）；`interval <= 0` 关闭。

### 记忆文件扩展字段

记忆 Markdown frontmatter 新增：`status`（`active|candidate|archived`，默认 active；非 active 不参与注入/selector/recall，但保留在文件与 dream 管理范围）、`confidence`、`createdAt`、`source`（`manual|tool|rule|model|dream`）、`sourceSession`、`sourceTurn`、`expiresAt`、`supersedes`。列表加载（`Load`）只返回 active 条目；dream 读取原始文件（含 archived）以保证幂等与可恢复。


## 2.24 Harness 工作区（独立于外部工作区，V1.7）

存储：`~/.baton/harness/workspaces.json`（`{ version: 1, activePath, items: [{ path, alias, addedAt, lastOpenedAt }] }`），与外部工作区注册表 `~/.baton/workspaces.json` 分离。`GET /harness/sessions` 与下列接口均不使用外部注册表；外部模块的 `POST/DELETE /workspaces` 只影响 `~/.baton/workspaces.json`。

### GET /api/v1/harness/workspaces

返回 Harness 工作区（注册表 + 历史会话工作区合并，按最近活动倒序）：
`{ "ok": true, "active": "C:/...", "items": [{ "path", "alias", "addedAt", "lastOpenedAt", "exists" }] }`。

### POST /api/v1/harness/workspaces

Body：`{ "path": "C:/local/folder", "alias?": "..." }`。`path` 必须是已存在目录（规范化后写入 Harness 注册表并设为 active）；成功返回与 GET 同结构；路径为空/目录不存在 → 400。

### POST /api/v1/harness/workspaces/pick

调用桌面壳注入的原生目录选择对话框（Wails `Dialog.OpenFile`，仅目录、可新建目录）。成功：
`{ "ok": true, "path": "C:/local/folder" }`；用户取消返回 `{ "ok": true, "path": "" }`；浏览器 `baton serve` 没有原生选择器时 → 400 `BATON_E_USAGE`（前端退化为手动输入路径再调用 POST `/harness/workspaces`）。本接口只返回规范化路径，不落盘；前端随后调用 POST 登记。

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
