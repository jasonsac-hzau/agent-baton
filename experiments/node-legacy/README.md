# node-legacy — 已退役的 Node 版实现

**这里不是产品代码，不要在上面加功能。** 它保留下来只为两件事：

1. **生成 golden 快照**（`npm run golden`）。Go 版迁移期的唯一验收口径是
   `testdata/golden/` 逐字段对拍，而生成快照要跑这份实现——它是「行为基准」。
2. **ACP / dsh Web 通道的参考实现**。将来做多智能体编排时，`src/channels/acp/`
   是已经实测通过握手、流式回复、权限拒绝的 ACP client（ADR-026 记录），
   写 Go 版或复用其协议细节都能少走弯路。

发送通道已按 ADR-030 退化为剪贴板，所以 `src/channels/**` 与
`src/adapters/codebuddy-cli/**` 在主流程里**默认关闭**（`BATON_ENABLE_ACP=1` 才开）。

## 怎么跑

```bash
# 仓库根目录
npm run build          # tsc -p experiments/node-legacy/tsconfig.json
npm test               # 171 个用例（迁移期基线）
npm run golden         # 重新导出 testdata/golden/

# 直接起服务（端口 0 = 系统分配）
node experiments/node-legacy/bin/baton.mjs serve --port 0
```

## 与 Go 版的关系

| 能力 | Node（本目录） | Go（`apps/desktop-go`） |
| --- | --- | --- |
| 读三工具会话 | ✅ 基准 | ✅ 已对拍一致 |
| 工作区 / 文件面 / 聚焦 / 推荐 | ✅ | ✅ |
| 端点 | 16 个方法-路由对 | 同 16 个，去掉 `/send` `/channels` `/dispatch` |
| 发送 | 剪贴板（ACP 默认关） | 无（纯前端剪贴板） |
| 桌面壳 | Tauri + Rust + sidecar | Wails v3 单进程 |

退役的还有 `apps/desktop/`（Tauri 壳）与 `plugins/workbuddy-uia/`（Python UIA，
写入早已证伪，聚焦已用 Go 原生 Win32 重写）。两者都只在 git 历史里，见
`docs/40-decisions/DECISIONS.md` ADR-029 / ADR-030。
