# Baton

在 WorkBuddy、dsh、Claude Code 之间切换时，不丢上下文。

Baton 是一个**不接管执行、只同步项目事实**的外挂层：把在 A 工具里确立的模块结构、方案决策、项目约束，交给 B 工具。

## 当前状态

| 阶段 | 状态 |
| --- | --- |
| 需求与架构文档 | 完成，待评审 |
| 会话产物可行性验证 | 完成，三工具均可直读 |
| 可交互原型（mock 数据） | 完成，`prototype/index.html` |
| 数据层 / 领域层 / 5 个用例 | 完成，68 项测试 |
| CLI（init / add / list / confirm / retract） | 完成，可实际使用 |
| Adapter（采集、注入、信息流） | **未开始** |
| Artifact 派生 | **未开始** |
| 前端接真数据 | **未开始** |

## 文档入口

从 [`docs/README.md`](docs/README.md) 开始，那里有文档地图、全局约定与变更流程。

关键三份：

- [`docs/00-charter/PRD.md`](docs/00-charter/PRD.md) — 做什么、不做什么、为什么
- [`docs/10-architecture/ARCHITECTURE.md`](docs/10-architecture/ARCHITECTURE.md) — 怎么分层、模块边界、关键流程
- [`docs/30-engineering/CONVENTIONS.md`](docs/30-engineering/CONVENTIONS.md) — 代码怎么写、怎么提交、怎么评审

## 目录

```
docs/          文档（唯一事实来源）
prototype/     静态原型，视觉与交互基准
apps/          前端与桌面壳（待建）
packages/      core / cli / server / adapters（待建）
```

## 环境要求

- Node.js **22.5.0+**（需内置 `node:sqlite` 与 `zlib.zstdDecompress`）
- pnpm 9+

## 快速开始

```bash
npm install            # 仅 typescript + @types/node
npm run build
npm run verify         # 类型 + 体量 + 68 项测试

# 在任意项目目录
node bin/baton.mjs init
node bin/baton.mjs add "测试文件与源码同目录，不建 tests 目录"
node bin/baton.mjs add "先浏览器后套壳" --kind 决策
node bin/baton.mjs list
node bin/baton.mjs list --status 有效 --json
node bin/baton.mjs retract <id> --reason "已过时"
```

`npm link` 后可直接用 `baton` 命令。

未实现：`capture`（从会话采集）、`derive`（派生 Artifact）、`inject`（注入工具）、`ui`（图形界面）。

## 设计底线

1. Board 是唯一写入口，Artifact 单向派生。
2. 采集只产候选，确认后才参与注入。
3. 冲突不自动合并，交人裁决。
4. 不 spawn agent 进程，不调用模型，不上传数据。

细节与理由见 [`docs/40-decisions/DECISIONS.md`](docs/40-decisions/DECISIONS.md)。
