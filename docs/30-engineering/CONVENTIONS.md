# Baton 工程约定

| 项 | 内容 |
| --- | --- |
| 文档编号 | BATON-SPEC-003 |
| 版本 | V0.1 |
| 状态 | 生效 |
| 最后更新 | 2026-12-04 |
| 依赖文档 | `../README.md`、`../10-architecture/TECH-STACK.md` |

本文档是代码层面的硬约束。评审时逐条对照，不符合即打回，不讨论「下次改」。

## 1 命名

### 1.1 文件与目录

| 对象 | 规则 | 示例 |
| --- | --- | --- |
| 目录 | kebab-case，单数 | `usecases/`、`adapter-workbuddy/` |
| TypeScript 文件 | kebab-case | `fact-repository.ts`、`inject-budget.ts` |
| React 组件文件 | PascalCase | `FactList.tsx`、`LensPanel.tsx` |
| 测试文件 | 与被测文件同名 + `.test.ts` | `inject-budget.test.ts` |
| SQL 迁移 | 三位序号 + 下划线描述 | `001_init.sql` |
| 脚本 | kebab-case + `.mjs` | `anonymize-fixture.mjs` |

不允许出现 `index.ts` 之外的「桶文件」；`index.ts` 只做 re-export，不写逻辑。

### 1.2 代码标识符

| 对象 | 规则 |
| --- | --- |
| 变量 / 函数 | camelCase，动词开头 | `readFactsByStatus` |
| 类型 / 接口 | PascalCase，不加 `I` 前缀 | `StreamEvent`、`Adapter` |
| 常量 | UPPER_SNAKE | `ADAPTER_PROTOCOL_VERSION` |
| 布尔 | `is` / `has` / `can` 开头 | `isStale`、`hasMore` |
| 事件处理器 | `on` + 事件 | `onFactConfirm` |

禁止缩写除以下白名单外：`id`、`db`、`ctx`、`cfg`、`dto`、`api`、`url`、`http`、`ts`（仅作时间戳字段）。

### 1.3 数据库

表名复数、字段 snake_case，与 `DATA-MODEL.md` 完全一致。**代码里的类型字段用 camelCase，映射层负责转换**，转换只能发生在 `db/repository/` 内。

## 2 类型

1. 禁用 `any`。外部输入用 `unknown`，配类型守卫函数。
2. 禁用 `as` 断言，除非紧跟注释说明「为什么这里安全」。CI 统计 `as ` 出现次数，超阈值需说明。
3. 禁用 `enum`，用：
   ```ts
   export const FACT_STATUS = ['pending','active','conflicted','superseded','retracted','stale'] as const;
   export type FactStatus = typeof FACT_STATUS[number];
   ```
4. 公开函数必须写返回类型，不依赖推断。
5. 禁止 `@ts-ignore`。用 `@ts-expect-error` 且必须带原因。

## 3 函数与模块

体量阈值由 `npm run check`（`scripts/check-size.mjs`）自动校验，超限即失败：

| 对象 | 上限 | 超限处理 |
| --- | --- | --- |
| 单文件（`src/`） | 300 行 | 按职责拆分，不按类型硬切 |
| 单文件（`test/`） | 400 行 | 允许略长，便于同类用例集中 |
| 单函数 | 50 行 | 抽出子函数并命名，不靠注释分段 |
| 嵌套深度 | 3 层 | `if` / `for` / `try` 累计，超过用早返回或抽函数 |
| 单文件导出 | 15 个 | 超过说明职责过多 |
| 函数参数 | 4 个 | 超过改对象参数 |

以下为人工判断项：

| 规则 | 说明 |
| --- | --- |
| 导出 ≤ 必要 | 不导出的不加 `export`，便于 tree-shake 与重构 |
| 无副作用优先 | 领域函数（状态机、裁剪、key 生成）必须是纯函数，时间从 `Clock` 注入 |
| 不吞异常 | `catch` 必须处理或转换错误码，禁止空 `catch` |

## 4 Git

### 4.1 分支

trunk-based：主干 `main` 始终可发布，功能在短分支上开发，存活时间 ≤ 2 天，超过则拆分。

分支命名：`feat/fact-conflict`、`fix/cursor-stale`、`docs/api-v1`。

### 4.2 提交

Conventional Commits，一行标题 ≤ 72 字符：

```
<type>(<scope>): <subject>
```

| type | 用途 |
| --- | --- |
| `feat` | 新功能 |
| `fix` | 修缺陷 |
| `refactor` | 不改行为的重构 |
| `perf` | 性能 |
| `test` | 测试 |
| `docs` | 文档 |
| `build` | 构建与依赖 |
| `ci` | CI 配置 |
| `chore` | 杂项 |

scope 取值固定：`core`、`cli`、`server`、`ui`、`desktop`、`adapter-wb`、`adapter-dsh`、`adapter-cc`、`docs`。

示例：`feat(core): 冲突时返回 counterpartId`、`fix(adapter-dsh): zstd 游标在会话切换后失效`

正文说明「为什么」，不写「做了什么」——做了什么看 diff。

### 4.3 PR

必须包含四段：

```markdown
## 动机
为什么改，解决什么问题

## 变更
改了哪些文件与行为

## 验证
跑了什么命令，结果如何（贴关键输出）

## 影响面
是否改接口/数据模型/依赖；是否需要迁移
```

硬要求：

1. 单 PR diff ≤ 400 行（生成代码、fixture 除外）。
2. 至少 1 人 review。
3. CI 全绿才能合并，不允许 `--no-verify`。
4. 涉及 PRD 边界、数据模型、接口的变更，PR 描述必须附 ADR 编号。

## 5 代码审查清单

Reviewer 逐条过，任一条不满足即要求修改：

| # | 检查项 |
| --- | --- |
| 1 | 依赖方向是否合规（core 不 import adapter / server / ui） |
| 2 | SQL 是否只出现在 `core/db/repository/` |
| 3 | 是否出现 `any`、无理由 `as`、`@ts-ignore` |
| 4 | 空值、空数组、超长输入是否处理 |
| 5 | 是否有硬编码绝对路径、端口、密钥 |
| 6 | 新增错误码是否已在 `API.md` 错误码表 |
| 7 | 是否写了测试，测试是否真的会失败（能抓到 bug） |
| 8 | 改接口或数据模型时，文档是否同步更新 |
| 9 | 是否能通过「删掉一半代码还能跑」的自检——即是否存在未被使用的抽象 |
| 10 | 日志里是否出现事实正文或会话原文 |

第 9 条最容易被忽略：宁可少一层抽象，也不要留下没人调用的接口。

## 6 测试

| 要求 | 说明 |
| --- | --- |
| 新功能必须有测试 | 没有测试的 PR 不合并 |
| 修 bug 先写复现测试 | 测试先红后绿，PR 里说明 |
| core 覆盖率 ≥ 85% | 统计口径为语句覆盖 |
| 测试不依赖网络与真实用户目录 | 用临时目录与 fixture |
| 测试名描述行为 | `it('裁剪时优先保留约束类事实')`，不写 `it('test1')` |

fixture 必须脱敏（见 `TECH-STACK.md` §7）。禁止把真实会话文件直接提交。

## 7 日志与错误

1. 用 `logger.info({ event, ...ctx })`，禁止 `console.log`。CI 会扫描。
2. 日志字段固定为 `ts`、`level`、`event`、`code`、`dur_ms`、`ctx`，不随手加字段。
3. 日志中禁止出现：事实 `value`、会话 `content`、文件绝对路径（用相对路径或哈希）。
4. 错误码只能从 `API.md` 表里取，新增必须先改文档。
5. 面向用户的文案不进 core，core 只返回码；文案在 cli / ui 层。

### 4.2.1 前端（TypeScript，ADR-031）

| 项 | 约定 |
| --- | --- |
| 源码 | `apps/ui/js/**/*.ts`；不再有 `.js` 源码 |
| 产出 | `npm run build:ui` → `apps/ui/dist/`（gitignore，禁止手改） |
| 类型检查 | `tsconfig.ui.json`：`strictNullChecks` 开、`noImplicitAny` 关（S0 档）；`noEmit` 检查用 `npm run typecheck:ui` |
| 类型来源 | `types.ts`（API.md V1.0 响应体 + `AppState`）、`dom.ts`（DOM 取用）、`editor/types.ts`（编辑器内核） |
| 断言 | 改动编辑器纯逻辑后跑 `npm run check`（= build:ui + check-editor，138 条，导入 dist） |

### 4.3 Go（后端与桌面壳）

| 项 | 约定 |
| --- | --- |
| 格式化 | 提交前 `gofmt -w .`；CI 用 `gofmt -l .` 断言为空 |
| 静态检查 | `go vet ./...` 必须干净 |
| 测试 | `go test ./...`；解析层改动必须同时跑 `TestGoldenParity`（与 `testdata/golden/` 逐字段对拍） |
| 包边界 | `internal/adapters` 只依赖 `internal/domain`；`internal/workspace` **不得**反向 import adapters（用 `internal/wire` 注册式接线） |
| 错误 | 用 `internal/shared/codes` 的码；HTTP 状态在 handler 里显式给（同一码可能对应多种状态） |
| 平台代码 | Windows 专有逻辑放 `*_windows.go`，其余平台必须提供同签名桩，保证 `./...` 可编译 |
| 注释 | 只写「为什么」。`//go:embed`、build tag、Win32 句柄生命周期这类易错点必须写清 |

## 8 依赖引入

新增任何第三方依赖，必须先在 `DECISIONS.md` 加一条 ADR，说明四项：

1. 解决什么问题，内置模块为何不够
2. 解包体积与压缩后体积
3. 传递依赖数量
4. 替代方案与否决理由

原生模块（含 C++ 扩展）默认拒绝。唯一例外是 ADR-008 记录的 better-sqlite3 回退路径，且需 Tech Lead 签字。

## 9 完成定义（DoD）

一个任务只有同时满足以下六条才算完成：

| # | 条件 |
| --- | --- |
| 1 | 代码已合并到 main |
| 2 | 新增/修改的测试全部通过 |
| 3 | 类型检查与 lint 无错误 |
| 4 | 相关文档已更新（接口、数据模型、约定） |
| 5 | `CHANGELOG.md` 有对应条目（用户可感知的变化才写） |
| 6 | 附一次真实验证：命令输出或界面截图 |

第 6 条不可省略。「我本地跑过了」不算，要有可查看的证据。

## 10 禁止事项

违反以下任何一条，评审直接打回：

1. 提交 `dist/`、`node_modules/`、`apps/ui/dist`、`target/`。
2. 在代码里写死 `C:\Users\...` 或 `/Users/...` 这类绝对路径。
3. 用 `console.log` 代替 logger。
4. 在 `repository/` 之外拼接 SQL 字符串。
5. 跨层 import（`ui` import `core`、`core` import `adapter`）。
6. 提交带 `TODO` 的代码而不写 issue 编号与负责人。
7. 修改已发布的 ADR 正文（只能追加新 ADR 标注 supersedes）。
8. 在 `main` 上直接 push（必须走 PR）。
9. 用 `--no-verify` 跳过钩子。
10. 把事实正文或会话原文写进日志、测试 fixture、提交信息。
