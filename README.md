# Baton

把 WorkBuddy、dsh、CaDt-DataLens 三个工具的活动，收进一个聊天式控制台；工作区可选、可以并行看。

Baton **不接管执行**：它只读三个工具已经写下的会话产物，把「谁在什么目录做了什么」整理成一条可读的时间线。

## 当前状态

| 能力 | 状态 |
| --- | --- |
| 读 WorkBuddy / dsh / DataLens 会话 | ✅ 三工具均可直读，增量解析 |
| 工作区（选目录、多工作区并行） | ✅ 自动发现 17 个有痕迹目录，扫描 435ms |
| 聊天式控制台（好友列表 / 群聊 / 定位轨） | ✅ 单聊与群聊共用消息数据 |
| 消息增量拉取（`since`） | ✅ 稳态 454B / 8ms |
| 写入（往工具输入框发消息） | ⚠️ 仅剪贴板（目标应用过滤合成输入，见 ADR-016） |
| CLI 派发（自动起会话执行任务） | ⏸ 已废弃，代码保留（ADR-020） |
| Artifact 派生 / 注入 | ❌ 未做 |

## 环境要求

- Node.js **22.5.0+**（需内置 `node:sqlite` 与 `zlib.zstdDecompress`；实测 22.23.4）
- npm（不需要 pnpm；运行时零第三方依赖，devDependencies 只有 typescript 与 @types/node）
- Python 3 + `uiautomation` **可选**，只影响已废弃的输入框写入插件

## 快速开始

```bash
git clone git@github.com:jasonsac-hzau/agent-baton.git
cd agent-baton
npm install
npm run build

# 看本机哪些目录有会话痕迹（只读）
node bin/baton.mjs workspace scan

# 纳管一个目录为工作区
node bin/baton.mjs workspace add C:/sac/agent-baton

# 启动控制台，打开打印出来的地址（带 token）
node bin/baton.mjs serve --port 7788   # 端口可省略；--port 0 表示自动分配
```

`npm link` 之后可以把 `node bin/baton.mjs` 换成 `baton`。

启动输出形如：

```
Baton 控制台已启动
  地址：http://127.0.0.1:7788/?token=xxxxxxxx
  项目：C:/sac/agent-baton（未初始化，作为默认工作区）
  按 Ctrl+C 停止
```

想固定 token（重启用同一地址）：`BATON_TOKEN=<你的token> node bin/baton.mjs serve`。

## 命令

| 命令 | 作用 |
| --- | --- |
| `baton workspace [scan\|add\|use]` | 管理工作区；`scan` 只读扫描，不落盘 |
| `baton serve [--port 7788]` | 启动本地控制台 |
| `baton stream [--stats] [--limit 50]` | 终端里看信息流 |
| `baton init` / `add` / `list` / `confirm` / `retract` | 事实层 CLI（当前控制台未使用） |

## 数据与隐私

- 只读三个工具的会话文件，**不上传、不调用模型**（唯一例外是显式启用且已废弃的 CLI 派发）
- 本地状态只有两处：`~/.baton/workspaces.json`（工作区注册表）与可选的项目内 `.baton/board.db`
- 两者都不入库：`.baton/`、`.workbuddy/` 已在 `.gitignore` 中

## 文档入口

从 [`docs/README.md`](docs/README.md) 开始，那里有文档地图、全局约定与变更流程。关键几份：

- [`docs/10-architecture/WORKSPACE.md`](docs/10-architecture/WORKSPACE.md) — 工作区三级归属判定、并行模型
- [`docs/10-architecture/ARCHITECTURE.md`](docs/10-architecture/ARCHITECTURE.md) — 分层、进程模型、读取流程
- [`docs/20-spec/API.md`](docs/20-spec/API.md) — HTTP 接口（含 `/messages` 增量契约）
- [`docs/40-decisions/DECISIONS.md`](docs/40-decisions/DECISIONS.md) — 23 条 ADR，含已否决方案

## 目录

```
apps/ui/        前端：原生 ES module，零构建
apps/desktop/   Tauri 2 壳（未实机验证）
src/            shared / domain / db / usecases / adapters / server / cli / workspace
plugins/        UIA 写入插件（已废弃，仅保留定位能力）
prototype/      早期静态原型，视觉基准
docs/           文档（唯一事实来源）
```
