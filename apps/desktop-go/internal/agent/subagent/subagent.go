// Package subagent 提供只读 Explore 子代理工具（M7）。
//
// 子代理使用独立上下文与只读工具集（不含写工具/命令/explore 本身），不能递归派生；
// 返回值是压缩后的探索报告，原始轨迹不进入主代理上下文。
package subagent

import (
	"context"
	"strings"

	"baton/internal/agent/tool"
)

// RegisterTool 注册 explore(prompt) 工具；实际执行由 loop 注入的 Env.RunSubagent 完成。
func RegisterTool(reg *tool.Registry) error {
	if _, exists := reg.Get("explore"); exists {
		return nil
	}
	parameters := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt": map[string]any{"type": "string", "description": "只读探索任务：要找什么、关注哪些目录/符号、希望报告什么"},
		},
		"required":             []any{"prompt"},
		"additionalProperties": false,
	}
	return reg.Register(tool.Tool{
		Name:        "explore",
		Description: "启动只读 Explore 子代理探索代码库（只能搜索/读取文件，不能修改、执行命令或再次派生子代理），返回结构化探索报告。适合需要大量搜索阅读的任务，以节省主上下文。",
		Parameters:  parameters,
		ReadOnly:    true, ConcurrencySafe: true, MaxOutputTokens: 2000,
		Handler: func(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
			prompt, _ := args["prompt"].(string)
			prompt = strings.TrimSpace(prompt)
			if prompt == "" {
				return tool.Result{OK: false, Error: &tool.Error{Code: "invalid_args", Message: "prompt 不能为空"}}
			}
			if env.SubagentActive {
				return tool.Result{OK: false, Error: &tool.Error{Code: "subagent_depth", Message: "子代理不能再派生 Explore 子代理（maxDepth=1）"}}
			}
			if env.RunSubagent == nil {
				return tool.Result{OK: false, Error: &tool.Error{Code: "subagent_unavailable", Message: "子代理运行器未配置", Hint: "当前环境未启用 Explore 子代理"}}
			}
			report, err := env.RunSubagent(ctx, prompt)
			if err != nil {
				return tool.Result{OK: false, Error: &tool.Error{Code: "subagent_failed", Message: "Explore 子代理失败: " + err.Error(), Hint: "可缩小探索范围后重试"}}
			}
			return tool.Result{
				OK: true, Data: map[string]any{"prompt": prompt, "report": report},
				Render: report, Target: truncate(prompt, 64), Summary: "Explore 完成", Retain: true,
			}
		},
	})
}

func truncate(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}
