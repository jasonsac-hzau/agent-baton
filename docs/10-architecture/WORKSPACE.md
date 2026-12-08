# 工作区（Workspace）

> 文档编号：BATON-ARCH-004　版本：V1.0　状态：生效　依赖：ARCHITECTURE、DATA-MODEL

## 1 定义

**工作区 = 一个被显式选中的目录**，Baton 在三处使用它：

| 用途 | 含义 |
| --- | --- |
| 读 | 三个工具的会话按该目录过滤，面板只显示这个目录的活动 |
| 写 | 剪贴板投递 / 派发 / 未来注入，目标目录都是它 |
| 告知 | 让别的 agent 知道「这是共同工作目录」（`AGENTS.md` 托管区块，待做） |

它不是「项目」的替代词：`projects` 表存的是事实层的项目实体，工作区是运行期的目录绑定。二者可以一一对应，但工作区允许存在而没有任何事实数据。

## 2 三级归属判定

会话归属哪个工作区，分三层，代价从低到高：

| 层 | 依据 | 成本 | 能回答 | 不能回答 |
| --- | --- | --- | --- | --- |
| **L0 目录标记** | `.baton/`、`.workbuddy/`、`.claude/`、`.dsh/`、`.datalens/`、`AGENTS.md`、`CLAUDE.md` | 微秒（`stat`） | 哪个工具碰过这个目录 | 会话归属；无标记的目录 |
| **L1 会话内 `cwd`** | 读会话文件头 32–160KB | 毫秒 | **会话 → 工作区**，唯一准确来源 | 超出文件头的旧会话 |
| **L2 显式绑定** | 用户点选 | — | 兜底 | — |

### 2.1 为什么不能用路径编码

三个工具各有一套有损规则：

```
WorkBuddy   C:\sac\agent-baton  →  C-sac-agent-baton
dsh         C:\sac\agent-baton  →  --C-sac-agent-baton--
            C:\sac\agent\baton  →  --C-sac-agent-baton--     ← 与上一条完全相同
DataLens    哈希桶 + ws.json（只能精确匹配原字符串）
```

`/` 被压成 `-` 后不可逆，两套规则还不一致。实测 `cwd` 在 WorkBuddy 会话里第 3 行即出现（前 20 行中 18 行带它），成本远低于猜测。

**现行做法**：编码只作快路径，命中后用 `cwd` 校验；不命中直接丢弃，绝不「最近一条兜底」——串项目的日志比没有日志更糟。

### 2.2 L0 的实测边界

| 目录 | 标记 | 会话 |
| --- | --- | --- |
| `C:/sac/sac/sheep` | `.workbuddy/`、`.claude/`、`AGENTS.md` | 8（三工具都有） |
| `C:/Users/admin/Desktop/sheep_d` | **无** | 1 |
| `C:/sac/Catlink` | **无** | 1（DataLens） |

有会话、零标记是常态，所以 L0 只能做展示信号与扫描优先级，不能做判据。

## 3 注册表

```
~/.baton/workspaces.json    { version, activePath, items: [{ path, alias, addedAt, lastOpenedAt, extraDirs }] }
```

| 决策 | 理由 |
| --- | --- |
| 放用户目录，不放工作区 | 注册表要跨工作区存在（最近列表、当前选中），与 VS Code「全局最近 + 目录内配置」同构 |
| `path` 存归一化路径，比较用 `lowercase` | Windows 文件系统大小写不敏感；正则化后同一目录不会出现两条 |
| `extraDirs` 预留但 v1 不启用 | 对应 `claude --add-dir` 的多根语义，等确有需求再开 |
| 目录被删除时标 `exists: false` | 不静默失效，UI 上显式提示重新定位 |

**只从注册表移除，不动磁盘**：`DELETE /workspaces` 不删除任何文件。

## 4 并行模型

一个 `serve` 进程托管多个工作区，每个工作区独立读三个工具：

```
GET /turns?workspace=/a&agent=dsh     只读 /a 的 dsh 会话
GET /timeline?workspace=/a            三个工具合并成一条时间线
GET /workspaces                       已纳管 + 发现未纳管
```

**不做每工作区一进程**：端口管理成本高于收益，且三工具读取都是纯本地 IO，单进程不会互相阻塞（实测暖态 5–7ms）。

### 4.1 活跃度

`lastEventAt` 在 90 秒内视为「运行中」，前端亮绿点。并行时这是唯一可靠的「谁在动」信号——不依赖 UI，也不依赖工具自报。

### 4.2 并发冲突

只统计 `mod` 事件：同一 `target`、**不同 agent**、10 分钟内 → 报冲突。

不统计 `cmd` / `read`：撞同一命令或同一文件读极常见，报警会变成噪音。串行使用下冲突恒为 0，这是并行才成立的能力。

## 5 已知限制

| 限制 | 现状 |
| --- | --- |
| 会话计数是「能反查到 cwd 的会话数」 | 头部无 `cwd` 的旧会话不计入，数字偏小 |
| 目录移动后注册表失效 | 标 `exists: false`，需重新 add；不做自动追踪 |
| 发现缓存 60 秒 | 新增会话要等缓存过期或 `workspace scan` 强制刷新 |
| 剪贴板仍是全局单槽 | 并行下两个工作区会互相覆盖；发件箱未做（本轮暂缓） |
| 消息视图一次只取最近 120 条 | 更早历史需 `before` 游标，前端「加载更多」未接 |
| 轮询每 3 秒拉全量 120 条 | 约 190KB / 8ms（本地），靠签名跳过重绘；增量 `since` 未做 |
| `AGENTS.md` 未自动写 | 需要「让其他工具看到」时再显式触发 |

## 6 相关实现

| 文件 | 职责 |
| --- | --- |
| `src/workspace/paths.ts` | 归一化、比较键、展示名 |
| `src/workspace/markers.ts` | L0 标记扫描 |
| `src/workspace/probe.ts` | L1 `cwd` 反查（WorkBuddy 文件头 / dsh 首帧） |
| `src/workspace/registry.ts` | 注册表读写与增删选 |
| `src/workspace/discover.ts` | 三工具扫描、分组、60 秒缓存 |
| `src/domain/timeline.ts` | 合并、活跃度、冲突（纯函数） |
| `src/server/routes/workspace.ts` | 四个端点与 `workspace` 参数解析 |
