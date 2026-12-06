# Baton

在 WorkBuddy、dsh、Claude Code 之间切换时，不丢上下文。

Baton 是一个**不接管执行、只同步项目事实**的外挂层：把在 A 工具里确立的模块结构、方案决策、项目约束，交给 B 工具。

## 当前状态

| 阶段 | 状态 |
| --- | --- |
| 需求与架构文档 | 完成，待评审 |
| 会话产物可行性验证 | 完成，三工具均可直读 |
| 可交互原型（mock 数据） | 完成，`prototype/index.html` |
| 核心代码（core / cli / adapters） | **未开始** |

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

## 快速开始（待实现）

```bash
baton init                        # 在项目根创建 .baton/board.db
baton capture --tool workbuddy    # 从会话产物采集候选事实
baton list --status pending       # 查看待确认
baton derive                      # 派生 artifact.yaml 与 BATON.md
baton inject --tool dsh           # 注入到目标工具
baton ui                          # 本地 Web 界面
```

## 设计底线

1. Board 是唯一写入口，Artifact 单向派生。
2. 采集只产候选，确认后才参与注入。
3. 冲突不自动合并，交人裁决。
4. 不 spawn agent 进程，不调用模型，不上传数据。

细节与理由见 [`docs/40-decisions/DECISIONS.md`](docs/40-decisions/DECISIONS.md)。
