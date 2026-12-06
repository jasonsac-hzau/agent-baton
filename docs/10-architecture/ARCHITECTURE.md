# Baton 架构设计

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-001 |
| 版本 | V0.1 |
| 状态 | 待评审 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../00-charter/PRD.md`、`DATA-MODEL.md`、`TECH-STACK.md`、`../20-spec/API.md` |

## 1 设计目标

| 目标 | 技术含义 |
| --- | --- |
| 不接管执行 | 进程不持有 agent 的 stdin/stdout，不调用模型，只读文件与写托管区块 |
| 单一真相源 | 所有写入收敛到 Board，Artifact 单向派生，禁止反向覆盖 |
| 失败可退化 | 任一 Adapter 不可用时，其余功能正常，且明确告知用户 |
| 本地优先 | 无网络依赖，无遥测，事实不出本机 |
| 可被审计 | 事实的每次变更都留事件，可回放到任意时点 |

## 2 分层

```
┌─────────────────────────────────────────────┐
│  apps/desktop (Tauri)  │  apps/ui (浏览器)   │  表现层
└───────────────┬─────────────────────────────┘
                │ HTTP /api/v1 + SSE
┌───────────────▼─────────────────────────────┐
│  packages/server                             │  接入层：路由、鉴权、序列化
└───────────────┬─────────────────────────────┘
                │ 调用 usecase
┌───────────────▼─────────────────────────────┐
│  packages/core                               │  领域层：事实状态机、注入裁剪、派生
│  ├── db/         SQLite 访问（唯一入口）      │
│  ├── usecases/   用例（CLI 与 HTTP 共用）     │
│  └── ports/      接口定义（Adapter/Db/Clock） │
└───────────────┬─────────────────────────────┘
                │ 实现 ports
┌───────────────▼─────────────────────────────┐
│  packages/adapters/{workbuddy,dsh,claude}    │  适配层：注入、采集、事件解析
└─────────────────────────────────────────────┘

packages/cli  ──▶  packages/core（直接调用 usecase，不经 server）
```

## 3 依赖方向（铁律）

违反即视为架构缺陷，CI 用 `dependency-cruiser` 或 ESLint `no-restricted-imports` 拦截。

| 包 | 允许依赖 | 禁止依赖 |
| --- | --- | --- |
| `core` | 仅 Node 内置模块 | 任何 adapter、server、cli、前端库 |
| `adapters/*` | `core` 的 ports 与类型 | 其他 adapter、server、cli |
| `server` | `core`、Node 内置 | adapter（通过 core 的注册表间接取）、前端代码 |
| `cli` | `core`、`server`（仅 serve 子命令） | 前端代码 |
| `ui` | 无（只发 HTTP 请求） | `core`、`adapters`（跨进程，不得直接 import） |

两条最容易破的：

1. **ui 不得 import core 的类型**。共享类型放在独立的 `packages/shared`，只含纯类型与常量，不含逻辑。
2. **core 不得 import adapter**。adapter 通过启动时注册进 core 的 `AdapterRegistry`，方向是 adapter → core 注册，不是 core → adapter 查找。

## 4 关键流程

### 4.1 初始化

```
baton init
  → 校验当前目录是否 git 仓库（警告但不阻断）
  → 创建 .baton/board.db，执行 schema DDL
  → 写入 projects 表（root_path 规范化后的小写绝对路径）
  → 生成 .baton/artifact.yaml 与 BATON.md（空集）
  → 追加 .gitignore 规则：.baton/board.db、.baton/stream/、.baton/logs/
  → 幂等：重复执行不报错，不覆盖已有数据
```

### 4.2 采集

```
baton capture [--since <cursor>]
  → Adapter.detect() 判断工具可用性
  → Adapter.capture() 读会话产物，产出候选事实（未入库）
  → 去重：按 (project, scope, kind, normalized_key) 查找已有事实
      · 完全相同 → 丢弃
      · 内容不同但 key 相同 → 标 conflicted
      · 无匹配 → 插入，status = pending
  → 每条写入 fact_events（action = capture）
```

### 4.3 派生

```
baton derive [--scope <s>]
  → 读取 status ∈ {active} 的事实（conflicted / pending / stale 一律排除）
  → 按 scope 分组，同组内按 kind 权重与 updated_at 排序
  → 渲染 artifact.yaml（稳定排序：scope → kind → key）与 BATON.md
  → 写文件头：schema 版本、生成时间、禁止手改提示
  → 不写 Board，派生是纯函数
```

### 4.4 注入

```
baton inject --tool workbuddy
  → 计算 token 预算（默认 10k，可配置）
  → 取 active 事实，按「约束 > 决策 > 接口 > 结构 > 陷阱」+ 新鲜度排序
  → 超预算时截断，记录被截断的条数与 id 到日志
  → Adapter.pull() 读现有托管区块
  → 替换区块内容，保留区块外文本
  → 幂等：相同输入产生字节级一致的输出
```

### 4.5 信息流

```
GET /api/v1/stream/:agent?since=<cursor>
  → 定位会话文件（按项目根推导编码目录，取 mtime 最新）
  → 从 cursor 处增量读取（jsonl 按字节偏移；zstd 整个解压后按 seq）
  → 解析为统一事件（映射规则见 EVENT-MODEL）
  → 过滤：命中密钥模式跳过；超出项目根路径跳过
  → 返回事件列表 + 新 cursor
```

信息流是**只读旁路**，不写 Board，不参与注入。唯一例外是 `promote`：把某条事件提升为候选事实，走 4.2 的去重逻辑。

## 5 进程模型

| 形态 | 进程 | 数据访问 |
| --- | --- | --- |
| CLI | `baton` 单进程 | 直接打开 board.db |
| 浏览器模式 | `baton ui` 起 server 子进程 + 用户浏览器 | server 独占打开 db |
| 桌面模式 | Tauri 壳 + sidecar（`baton serve`）+ WebView | sidecar 独占打开 db |

**并发写约束**：SQLite 用 WAL 模式，支持多读单写。Baton 允许 CLI 与 UI 同时存在，但不保证多写进程安全。

缓解措施（三条同时生效）：

1. 所有写操作包在短事务内，单事务耗时目标 < 10ms。
2. `PRAGMA busy_timeout = 5000`，写锁等待上限 5 秒。
3. 写冲突返回 `BATON_E_DB_BUSY`，CLI 提示用户关闭 UI 后重试，不自动重试。

## 6 错误处理

**统一结果类型**，core 不向上抛业务异常：

```ts
type Result<T> =
  | { ok: true; data: T }
  | { ok: false; error: { code: ErrorCode; message: string; detail?: unknown } };
```

三层映射，错误码是唯一跨层标识：

| 层 | 行为 |
| --- | --- |
| core | 返回 `Result.fail(code)`，不构造用户文案 |
| cli | 按码映射退出码（0 成功 / 1 业务错 / 2 用法错 / 3 内部错），文案走 i18n 表 |
| server | 按码映射 HTTP 状态（见 API.md），响应体固定 `{error:{code,message,detail}}` |

只有两类可以抛：编程错误（断言失败）与不可恢复的 IO 错误（磁盘满），二者都归档到 `BATON_E_INTERNAL`。

## 7 可观测性

| 项 | 方案 |
| --- | --- |
| 日志 | 结构化 JSONL，写入 `~/.baton/logs/<date>.jsonl`，字段：ts、level、event、code、dur_ms、ctx |
| 级别 | `error` / `warn` / `info`（默认）/ `debug`（`BATON_LOG=debug`） |
| 隐私 | 日志中禁止出现事实正文与会话原文，只记 id 与摘要长度 |
| 指标 | 不引入 metrics 库。关键耗时（注入、解析、查询）以 `dur_ms` 记日志，需要时用 `baton doctor` 汇总 |
| 诊断 | `baton doctor` 输出：db 大小与完整性、schema 版本、adapter 可用性、最近错误码计数、孤儿进程检查 |

## 8 边界（技术表述）

以下四件事架构上明确不做，改动需 ADR：

| 不做 | 原因 |
| --- | --- |
| spawn agent 进程、持有其 stdin | 会把 Baton 变成 launcher，PRD §3.1 定位失效（ADR-007） |
| 调用任何模型 API | 事实提炼靠规则与人工确认，不引入推理成本与不可解释性 |
| 修改业务代码 | 只写托管区块与 `.baton/` 目录，其余文件只读 |
| 上传任何数据 | 含崩溃报告与匿名统计 |

## 9 扩展点

| 扩展点 | 接口 | 新增一个需要做什么 |
| --- | --- | --- |
| 新工具接入 | `Adapter` 五方法（见 API.md §4） | 实现接口 + 注册，不改 core |
| 新事件源 | `StreamSource` | 提供会话文件定位与解析，映射到统一事件 |
| 新 Artifact 格式 | `Deriver` | 实现派生器，注册到 core |
| 新前端形态 | HTTP 契约 | 只要遵守 API.md，任意语言可实现 |

## 10 已知技术债

记录在案，避免遗忘：

| 债务 | 影响 | 计划 |
| --- | --- | --- |
| `node:sqlite` 为实验特性，启动有 ExperimentalWarning | 依赖项可能变更 API | 全部访问收敛在 `core/db/driver.ts`，保留 better-sqlite3 回退实现（ADR-008） |
| dsh 的 zstd 无法按字节偏移增量读 | 大文件需整体解压 | 超过 5MB 时落解压缓存，M2 优化 |
| Artifact 与 Board 可能不一致 | 手工改 Artifact 后 Board 不知情 | `baton verify` 检测（M2），暂只提示 |
| 项目移动后会话目录失效 | 信息流定位失败 | 按 mtime 兜底扫描上一层目录，M2 优化 |
