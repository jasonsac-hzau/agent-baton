# Baton 技术栈与工程基线

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-ARC-003 |
| 版本 | V0.1 |
| 状态 | 待评审 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../README.md`（§3.2 运行时基线）、`ARCHITECTURE.md` |

## 1 运行时

| 项 | 选择 | 理由 |
| --- | --- | --- |
| Node.js | **22.5.0 及以上**（推荐 22 LTS 最新） | `zlib.zstdDecompress` 解析 dsh 会话；`node:sqlite` 免原生依赖 |
| 包管理 | npm 10+ | 不额外安装 pnpm；M0–M1 用单包分层，不需要 workspace |
| 模块格式 | ESM（`"type": "module"`） | 与 Node 生态一致，避免 CJS/ESM 双份 |
| TypeScript | 5.6+，`strict: true` | 见 §4，承担全部业务逻辑 |
| Go | 1.22+ | **仅**用于 Windows 原生能力（UIA/窗口/剪贴板），编译单文件插件，见 §3.2 |
| Rust | 1.77+（Tauri 2 要求） | 仅用于桌面壳：窗口、托盘、快捷键、sidecar 生命周期 |

已验证（本机 Node v22.23.4）：`node:sqlite` 的 `DatabaseSync` 与 `zlib.zstdDecompress` 均为 function 类型。`node:sqlite` 会输出 `ExperimentalWarning`，属预期行为，见 ADR-008。

## 2 零依赖原则

core、server、cli、adapters 四个包**不引入任何第三方运行时依赖**，只用 Node 内置模块。理由：

1. 单文件分发是 M1.5b 的前提，原生模块（如 better-sqlite3、node-pty）会破坏这个形态。
2. CLI 工具装到用户机器上，依赖越少，供应链与升级风险越低。
3. 这些包的逻辑量不大，内置模块够用。

前端（`apps/ui`）不受此约束，但仍有明确白名单，见 §6。

### 2.1 内置模块替代表

| 需求 | 不用 | 用 | 说明 |
| --- | --- | --- | --- |
| 参数解析 | commander / yargs | `node:util` 的 `parseArgs` | 官方实现，支持 `--x=y` 与 `--no-x` |
| HTTP 服务 | express / fastify（解包 3MB） | `node:http` + 30 行路由表 | 端点仅 12 个，无中间件需求 |
| SSE | 第三方 | `node:http` 手写响应流 | 设置 4 个响应头 + 定时 write |
| SQLite | better-sqlite3（原生） | `node:sqlite` | 见 ADR-008 |
| zstd | zstd-codec / node-zstd | `node:zlib` | 22.5+ 内置 |
| 日志 | pino / winston | 自写 JSONL 写入 | 12 行代码，字段固定 |
| UUID | uuid 包 | 自写 ULID（40 行） | 需要单调递增，标准 UUID 不满足 |
| 测试 | jest / vitest | `node:test` + `node:assert` | 内置，零配置 |
| 静态文件 | serve-static | `node:fs` + MIME 表 | 只服务 `apps/ui/dist`，路径白名单 |

引入任何第三方依赖需开 ADR，说明体积、传递依赖数、维护状态、替代方案。

## 3 代码结构

三进程架构（见 `../01-plan/PROJECT-PLAN.md` §4）：Tauri 壳（Rust）+ Node 主进程（TS）+ 适配器插件（Go/任意语言）。

沿用**单包分层**，不拆 npm workspace：Node 侧所有代码在一个包里按目录分层，插件作为独立可执行文件单独编译。

```
agent-baton/
├── src/
│   ├── shared/          # 类型、常量、错误码。只有 type/const，无逻辑
│   ├── domain/          # 纯函数：状态机、key 生成、注入裁剪、路径、id、clock
│   ├── db/              # driver、migrate、schema、repository
│   │   └── repository/  # 唯一允许出现 SQL 的位置
│   ├── usecases/        # 用例，CLI 与 HTTP 共用同一实现
│   ├── ports/           # Adapter / StreamSource 接口（待补）
│   ├── adapters/        # 三个工具的注入、采集、会话解析（待补）
│   └── cli/             # 命令行入口与子命令（待补）
├── test/                # 与被测文件同名的 .test.ts
├── apps/
│   ├── ui/              # 前端：原生 HTML/CSS/JS，无构建步骤
│   └── desktop/         # Tauri 2 壳（Rust），打包 sidecar 与插件
├── plugins/
│   └── workbuddy-uia/   # Go 适配器，编译为 workbuddy-uia.exe
├── scripts/             # 体量检查、插件编译、发布辅助
├── prototype/           # 已完成的静态原型，作为视觉基准
├── dist/                # 编译产物，不提交
└── docs/
```

**层间依赖方向**（单包靠目录约束，评审时人工核对）：

```
shared  ←  domain  ←  db  ←  usecases  ←  cli
                              ↑
                        server / adapters
```

四条铁律：

1. `shared` 不 import 任何其他目录。
2. `domain` 不 import `db`、`usecases`、`cli`，保持纯函数可测。
3. SQL 只出现在 `db/repository/`，其他位置出现即违规。
4. `usecases` 不 import `cli`、`adapters`，依赖通过 `ports` 注入。

拆包时机：当 `adapters` 需要独立版本号、或前端需要复用 `shared` 类型时，再按 `packages/*` 拆分，目录名直接映射包名，无需重构代码。

## 4 TypeScript 规范

```jsonc
{
  "strict": true,
  "noUncheckedIndexedAccess": true,
  "exactOptionalPropertyTypes": true,
  "noImplicitOverride": true,
  "verbatimModuleSyntax": true,
  "moduleResolution": "bundler",
  "target": "ES2023"
}
```

四条硬规矩：

1. **禁 `any`**，边界用 `unknown` + 类型守卫。`as` 断言必须跟注释说明为何安全。
2. **导出类型一律 `export type`**，与值导出分开，配合 `verbatimModuleSyntax`。
3. **不使用 `enum`**，用 `as const` 对象 + 联合类型，避免运行时产物。
4. **不写 `namespace`**，用模块。

## 5 数据访问约束

所有 SQL 只允许出现在 `packages/core/src/db/repository/` 下，其他位置不得出现 SQL 字符串。

`core/db/driver.ts` 封装 `node:sqlite` 的 `DatabaseSync`，对外暴露极简接口：

```ts
interface DbDriver {
  query<T>(sql: string, params?: unknown[]): T[];
  execute(sql: string, params?: unknown[]): { changes: number };
  transaction<T>(fn: () => T): T;
  close(): void;
}
```

目的：`node:sqlite` 是实验特性，API 若变更，只改这一个文件就能切到 better-sqlite3。CI 加一条检查：`grep -r "DatabaseSync" packages/ | grep -v driver.ts` 必须为空。

## 6 前端：原生，零构建

**不用框架、不用打包器。** 浏览器直接加载 ES modules，`apps/ui` 下的源码即产物。

| 项 | 做法 |
| --- | --- |
| 渲染 | 原生 DOM + 模板字符串，`innerHTML` 仅用于受控静态片段 |
| 状态 | 一个 30 行的 store（发布订阅），不引入状态库 |
| 请求 | `fetch` + `EventSource`（SSE） |
| 样式 | 手写 CSS 变量，token 见 `../50-design/FRONTEND.md` §4 |
| 路由 | 无，单页多面板 |
| 类型 | `.js` + JSDoc，`tsc --checkJs` 做检查（可选） |

理由：界面是密集列表 + 详情 + 输入框，组件化收益低；原型已验证 **720 行**可覆盖完整交互。引入 React 会多 140KB 与一条构建链，换不到对等收益。

**禁止**：UI 组件库、CSS 框架、状态管理库、日期库（用 `Intl`）。

## 7 测试策略

| 层 | 工具 | 覆盖要求 |
| --- | --- | --- |
| core 领域逻辑 | `node:test` | 状态机全路径、key 生成、注入裁剪排序、去重与冲突判定，覆盖率 ≥ 85% |
| adapters | `node:test` + 真实样本 | 用 `90-research` 里提到的真实会话文件做 fixture，样本需脱敏后放 `packages/adapters/__fixtures__/` |
| server | `node:test` + `fetch` | 每个端点至少一条正常 + 一条错误路径 |
| ui | vitest + @testing-library/react | 关键交互（筛选、选中、撤销、面板切换） |
| e2e | 不做 | 原型阶段用浏览器手动验证，M1.5b 后引入 Playwright |

fixture 规则：真实会话文件含隐私，入库前必须脱敏——替换所有文件路径为用户目录占位符、删除所有 `content` 正文只保留长度与 type、保留结构与字段名。脱敏脚本放 `scripts/anonymize-fixture.mjs`。

## 8 代码质量工具

| 工具 | 作用 | 说明 |
| --- | --- | --- |
| biome | lint + format | 单一工具替代 eslint + prettier，Rust 实现，速度快 |
| `tsc --noEmit` | 类型检查 | 构建前必跑 |
| dependency-cruiser | 依赖方向检查 | 拦截 §ARCHITECTURE §3 的违规 import |
| CI 一致性脚本 | 见 `../README.md` §6 | 文档与代码对齐检查 |

biome 规则集：推荐集 + 禁用 `any`、禁用 `console.log`（用 logger）、强制 `import type`。

## 9 构建与产物

| 阶段 | 产物 | 方式 |
| --- | --- | --- |
| 开发 | 直接跑 TS | `tsx`（dev only） |
| Node 侧 | ESM 输出 | `tsc` → `dist/` |
| Go 插件 | 单文件 exe | `go build -o bin/workbuddy-uia.exe`，无 CGO 依赖除外（UIA 需 CGO on Windows） |
| 前端 | 源码即产物 | `apps/ui` 由 server 直接托管，不构建 |
| 桌面 | 三平台安装包 | `tauri build`，把 Node 单文件 sidecar 与插件打进 resources |

**发布顺序**：先出 Node + 前端（浏览器可跑），再套 Tauri。壳是最后一步，不阻塞功能验证。

构建产物不得提交仓库。`dist/`、`apps/ui/dist`、`target/` 全部 gitignore。

## 10 版本与发布

| 项 | 规则 |
| --- | --- |
| 版本号 | 语义化版本，三项各自独立（见 `../README.md` §3.4） |
| 变更日志 | `CHANGELOG.md`，按 Keep a Changelog 格式，只记用户可感知的变化 |
| 发布分支 | 无长期分支，trunk-based + tag |
| 兼容承诺 | 0.x 阶段不承诺向后兼容，但 schema 迁移必须向上兼容 |

## 11 明确不用的技术

写在这里是为了避免以后重复讨论：

| 技术 | 不用的原因 |
| --- | --- |
| Electron | 包体 130MB，Tauri 用系统 WebView 只要 8MB |
| better-sqlite3 | 原生模块破坏单文件分发；除非 `node:sqlite` 出问题（ADR-008 有回退方案） |
| node-pty | 见 ADR-007，Baton 不做终端 |
| ORM（Prisma / Drizzle） | 表只有五张，手写 SQL + 类型映射更可控，也避免生成步骤 |
| GraphQL | 端点少，REST 足够 |
| Docker | 本地 CLI 工具，无部署形态 |
| 云数据库 | 本地优先是产品前提，上云等于推翻定位 |
