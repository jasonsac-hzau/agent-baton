# 桌面端通信与输入输出同步

| 项 | 内容 |
| --- | --- |
| 文档编号 | R-004 |
| 版本 | V1.0 |
| 状态 | 已实测，结论明确 |
| 日期 | 2026-12-08 |
| 依赖 | `SEND-PATH.md`、`../40-decisions/DECISIONS.md` ADR-016 / ADR-026 |

**问题**：Baton 能不能和桌面端（WorkBuddy / dsh / DataLens）直接通信，做到**输入输出双向同步**——在 Baton 里发的消息桌面端能看到，桌面端发的 Baton 也能看到。

## 0 结论

| 目标 | 能同步吗 | 依据 |
| --- | --- | --- |
| **WorkBuddy** | ❌ **不能** | 已打通它的 wbipc 通道并拿到方法清单，全是插件能力，**没有会话通道** |
| **dsh** | ✅ **能** | 它本身就是 Web App（`127.0.0.1:3080`），输入输出天然走 HTTP/WS |
| **DataLens** | ⚠️ 未测 | 需单独探测其本地接口 |

## 1 WorkBuddy：通道存在，但不开放会话（实测）

### 1.1 发现

`~/.workbuddy/wbipc/endpoint.json`：

```json
{"endpoint":"\\\\.\\pipe\\wbipc-96f43d4331abb3b5","ticket":"<256bit>"}
```

Windows 命名管道 + 一次性 ticket，与业界三种桌面↔本地服务架构同构（LobeHub 的 `SOCK_INFO_FILE`、agent-fleet 的 unix socket + JSON lines、Hermes Desktop 的 ready 文件 + WebSocket）。

### 1.2 协议（按官方 `workbuddy_ipc` 复刻，已跑通）

握手三帧，**双向证明、服务端先自证**：

```
C → {"type":"session_hello","protocol_min":1,"protocol_max":1,
     "client_nonce":"<b64url 16B>","ticket_id":"sha256(ticket)[:16]"}
S → {"type":"session_challenge","server_nonce":"...","server_proof":"..."}
C → {"type":"session_prove","client_proof":"..."}
S → {"type":"session_hello_ack","pipes":[...],"connection_epoch":"..."}
```

证明算法：

```
transcript = concat( lenPrefixed(domain), lenPrefixed("1"), lenPrefixed(endpoint),
                     lenPrefixed(clientNonce), lenPrefixed(serverNonce) )
domain     = "wbipc-c"（client） / "wbipc-s"（server）
proof      = base64url( HMAC-SHA256(key=ticket, msg=transcript) )
```

> 踩坑：字段名是 `protocol_min` / `protocol_max`，不是 `protocolVersion`。用错字段会返回 `session_hello_error: protocol_mismatch`，而不是 `bad_request`——后者表示结构就错了。这个区分很有用。

### 1.3 实测结果

握手成功，`connection_epoch=ce-a38bd7b41b3b992a`，随后调 `broker/GetPipe` 拿到**全部可调方法**：

| 管道 | methods | 用途 |
| --- | --- | --- |
| `wb.entitlement` | `subscription.check` | 订阅校验 |
| `wb.request` | `http.fetch` | 替插件代发 HTTP 请求（复用桌面端登录态） |
| `wb.slidep-telemetry` | `command.finished` | 遥测上报 |
| `wb.wecom-a2a` | `authorize` | 企业微信 A2A 授权 |

**没有 `session/*`、`message/*`、`conversation/*` 这类方法。**

### 1.4 判定

wbipc 的定位是**插件宿主能力代理**（腾讯文档插件用它调 `http.fetch`），不是**会话总线**。所以：

- ✅ 可以连、可以握手、可以调方法
- ❌ **不能**用它把消息送进桌面端会话，也不能订阅桌面端会话事件
- ⚠️ `http.fetch` 有潜在价值（借登录态发请求），但与「会话同步」无关

**WorkBuddy 桌面端没有对外暴露会话同步接口。**

## 2 dsh：实测可同步（WebSocket 已握手成功）

### 2.1 启动

```bash
# 必须 Node >= 24.9.0；本机系统 Node 是 22，改用 dsh 自带运行时：
#   ~/.dsh/dsh-runtimes/dsh-primary-runtime/dependencies/node/bin/node.exe  (v24.21.0)
export PATH="<该目录>:$PATH"
npx --yes @deepseek-ai/dsh@latest web
# 输出：dsh web: http://127.0.0.1:3080/?token=<32位>
```

### 2.2 鉴权链

```
GET /?token=<token>  →  303 See Other, location: ./
                     →  Set-Cookie: dsh-auth-<随机名>=v1.<base64 payload>.signature
                        HttpOnly; SameSite=Strict; Max-Age=30天
```

**注意**：token 只用于首次换取 cookie，之后所有请求靠 cookie。cookie 名带随机后缀，**必须从 jar 里读，不能硬编码**。Netscape 格式里 HttpOnly cookie 带 `#HttpOnly_` 前缀，按 `#` 注释行丢弃会直接 401——这是实测踩到的坑。

### 2.3 接口清单（从 `@deepseek-ai/dsh-api-gateway` 提取）

| 路径 | 用途 |
| --- | --- |
| **`/api/remote.mux`** | **WebSocket 多路复用主通道**（普通 GET 返回 404，只接受 Upgrade） |
| `$events` / `$events/result` | 事件流与结果回传端点 |
| `/api/session.markdown` / `/api/session.export` | 会话导出 |
| `/api/changes.summary` / `.diff` / `.open` | 工作区变更 |
| `/api/file` | 文件读写 |
| `/api/present.host` / `.open` | 展示宿主 |
| `/api/liveshare.owner*` | 协同登录 |
| `/api/plugin-manager/detail-file` | 插件管理 |

### 2.4 多路复用帧格式（从 sourcemap 原始 TS 解出）

一个 WebSocket 上跑多条逻辑流，`streamId` 区分：

```
客户端 → 服务端
  { type:'open',   streamId, endpoint, payload }
  { type:'item',   streamId, value? }
  { type:'end',    streamId }
  { type:'cancel', streamId }

服务端 → 客户端
  { type:'item',  streamId, value? }
  { type:'error', streamId, error:{ code, message, details } }
  { type:'end',   streamId }
```

`open.endpoint` 决定这条流的能力；`$events` 是网关内置的事件转发流（payload 固定 `{args:{}}`），下行帧为 `ready` / `emit` / `waterfall` / `cancel`，上行结果走 HTTP `$events/result`。

客户端侧两种调用形态（`dsh-api-gateway`）：

```ts
rpc.call('/api', endpoint, { args }, signal)   // 一元
rpc.open('/api', endpoint, payload, signal, uplink)  // 流式（走 mux）
```

### 2.5 实测结果（2026-12-08）

| 请求 | 结果 |
| --- | --- |
| `GET /api/remote.mux`（普通） | 404 —— 只接受 Upgrade |
| `GET /api/remote.mux`（Upgrade + cookie） | **HTTP 101**，`sec-websocket-accept` 正常 |
| `GET /api/file?path=<绝对路径>` | **302**（重定向取内容） |
| `GET /api/file?path=相对路径` | 400 `absolute path required` |
| `GET /api/session.markdown?sessionId=<id>` | **200 + 完整会话 Markdown**（含 session 文件路径与消息正文） |
| `GET /api/session.markdown`（缺参数） | 400 `missing or invalid sessionId query parameter` |

**结论**：鉴权链、读接口、实时通道三者全部打通。参数校验会返回有意义的错误（而非统一 404），可据此反推所需参数。

**尚未验证**：写路径——即「把一条消息发给 agent」对应哪个 endpoint。读侧（`session.markdown` / `file`）已确认，写侧需继续从 `dsh-client-*` 或 `dsh-session` 的 contribution 描述符里找 endpoint 名。

### 2.6 一元调用的完整格式（已跑通写侧）

**方法名定义**在 `@deepseek-ai/dsh-api-session-controller/lib/typert.remote-client.d.ts`（由 generator 从 Host FaceModel 生成），共 22 个方法：

| 类型 | 方法 |
| --- | --- |
| **写** | **`session/prompt`**、`session/cancel`、`session/updateQueue`、`session/create`、`session/rename`、`session/selectModel` |
| 读 | `session/list`、`session/state`、`session/events`、`session/page`、`session/projections`、`session/modelCatalog`、`session/attachment`、`session/wait`、`session/search`、`session/fork`、`session/openWorkspacePath`、`session/canOpenWorkspacePath`、`session/workspacePathApplications`、`session/initializeDefaultModel`、`skills/list`、`fileReferences/list` |
| **流式**（走 mux 的 `open`） | `session/control`、`session/follow`、`session/observeEvent`、`session/observeProjections`、`session/observeState` |

**HTTP 调用格式**（实测唯一可行的形式）：

```
POST /api/<endpoint>          endpoint 用斜杠，如 session/state、session/prompt
Content-Type: application/json

{
  "type": "client-request",
  "rpcId": "<任意唯一 id>",
  "method": "<endpoint>",
  "payload": { "args": { "request": { ... } } }
}

→ {"type":"server-response","rpcId":"...","result":{"ok":true,"value":{...}}}
```

**踩坑记录**：

| 尝试 | 结果 | 说明 |
| --- | --- | --- |
| `POST /api` | 404 | `/api` 不是统一入口 |
| `POST /api/session.state` | 404 | 路径用斜杠，不是点号（点号是 `session.markdown` 那类网关自建路由） |
| `POST /api/session/state` + `{args:{sessionId}}` | 200 + `arguments-invalid: missing "request"` | 参数必须包一层 `request` |
| 同上 + `{args:{request:{...}}}` | 200 + `bad-request: invalid client-request message` | 缺 `type` / `method` / `payload` |
| 补齐 `type:"client-request"` + `method` + `payload` | **200 + `ok:true`** | ✅ |

**注意**：一元方法**不能**走 mux 的 `open`（服务端明确返回 `signature-invalid: unary Remote methods cannot be opened through the stream carrier`）。mux 只承载流式方法。

**写侧实测（2026-12-08）**：

```
POST /api/session/prompt
  {"type":"client-request","rpcId":"r2","method":"session/prompt",
   "payload":{"args":{"request":{
     "requestId":"baton-probe-<ts>","sessionId":"<id>",
     "mode":"queue","content":[{"type":"text","text":"只回复 ok，不要使用任何工具"}]}}}}

→ {"ok":true,"value":{"accepted":true}}

前后对比 session/state：
  发送前 {"cursor":34,"active":false,"running":false}
  发送后 {"cursor":38,"active":true,"running":false}
```

`cursor` 前进 4、`active` 翻转、会话文件 `session.v4.jsonl.zstd` 的 mtime 同步更新——**消息确实写入了会话**。

**一个未解释的点**：`/api/session.markdown` 重新拉取时仍是旧内容（3590 字节、不含新消息），但文件 mtime 已变。可能是导出层缓存或导出的是已折叠快照，不影响「写入成功」的判定，接入时**读侧应走 `session/events` 或直接读 jsonl**，不要依赖 markdown 导出。

## 2.7 双向同步闭环结论

| 方向 | 途径 | 状态 |
| --- | --- | --- |
| Baton → dsh（输入） | `POST /api/session/prompt` | ✅ `accepted:true` |
| dsh → Baton（输出） | `session/observeEvent` / `session/follow`（mux 流） 或读 jsonl | ✅ 通道可用（jsonl 读取已实现） |
| 实时事件 | `ws://.../api/remote.mux` + `open{endpoint}` | ✅ 101 + 帧协议已解 |

**这是三个工具里唯一做到「同一会话双端」的**：发出去的消息和桌面端看到的是同一份会话，不是两个独立进程各说各话。

**实现状态（2026-12-08）**：已落地为 `src/channels/dsh-web/`。

- `client.ts`：token→cookie、`POST /api/<endpoint>`、`{type:'client-request',rpcId,method,payload:{args:{request}}}` 封装
- `index.ts`：自管 `dsh web` 实例（端口 3081，读 stdout 的 token）、`session/prompt` 投递、`session/create` 兜底
- 实测：7 秒内返回 `accepted:true`，会话目录确实落盘

**两条必须知道的约束**：

1. **写句柄独占**：桌面端持有的会话，外部写会返回 `session/writer-held`。通道的做法是 `session/create` 开自己的会话——共享存储但不共享写权。
2. **token 不持久化**：每次 `dsh web` 启动都生成新 token。通道因此**自己拉起实例**；若要复用你已经打开的 3080，必须把 token 通过 `BATON_DSH_TOKEN` 传进来。

### 2.5 能力对照

| 能力 | 途径 | 状态 |
| --- | --- | --- |
| 读会话 | `~/.dsh/sessions/<enc>/<id>/session.v4.jsonl.zstd` | ✅ 已实现（读取层） |
| 写消息 / 收流式 | `ws://127.0.0.1:3080/api/remote.mux` | ✅ 通道已实测可连 |
| 鉴权 | URL token → HttpOnly cookie | ✅ 已验证 |

**这是三个工具里唯一能真正做到「输入输出同一份会话」的。**

## 3 三种业界架构对照

| 项目 | 发现方式 | 传输 | 协议 | 对 Baton 的启示 |
| --- | --- | --- | --- | --- |
| LobeHub | `SOCK_INFO_FILE(appId)` 临时文件写 socketPath | Windows 命名管道 / Unix socket | `{id,method,params}` 换行分帧 | **发现文件 + 本地 socket 就是标准做法** |
| agent-fleet | daemon 自启或 Electron attach | Unix socket + JSON lines | 带请求 ID 与协议版本 | daemon 独立于 UI 生命周期，UI 崩溃不影响执行 |
| Hermes Desktop | ready 文件写端口 | WebSocket + JSON-RPC | 渲染进程直连后端，绕过主进程 | 端口 0 启动 + ready 文件回传实际端口 |
| **WorkBuddy** | `wbipc/endpoint.json` | 命名管道 | JSON-RPC + 双问 proof | 通道有，但**方法域不含会话** |

## 4 对方案的修正

原计划的「与桌面端同步输入输出」应拆成两种语义：

| 语义 | 可行性 | 做法 |
| --- | --- | --- |
| **同一会话双端**（Baton 发 → 桌面端看到） | WorkBuddy ❌ / dsh ✅ | WorkBuddy 只能做到「读写各自独立」；dsh 可以真正同会话 |
| **跨端视图同步**（桌面端发 → Baton 看到） | ✅ 全部 | 读取层已实现（读会话文件）；这是当前唯一稳定的同步方向 |

**因此 Baton 的定位应明确为**：

1. **读侧统一**：三工具的会话都能读进来合成一条时间线（已实现）
2. **写侧分流**：ACP 起独立会话（不与桌面端共享），剪贴板兜底
3. **不承诺**「Baton 发的消息会出现在桌面端窗口里」——除 dsh 外做不到

## 5 待验证

1. dsh 的 Web API 具体端点（需读 `packages/host-webserver` 或抓 3080 的请求）
2. DataLens 是否有本地接口
3. WorkBuddy 是否在更高版本开放会话类 wbipc 方法（当前 5.12.3 没有）

## 6 安全备注

- wbipc 的 ticket 是一次性凭据，写在用户目录且仅本人可读；Baton 若接入应**直接读该文件**，不复制、不持久化、不跨机传输
- 服务端先自证的设计是为了防端点抢占——客户端**必须**校验 `server_proof`，否则等于把 ticket 交给冒充者
