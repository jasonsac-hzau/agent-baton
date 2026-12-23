package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"baton/internal/agent/tool"
)

func todoHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	raw, ok := args["items"].([]any)
	if !ok {
		return errResult("invalid_args", "items 必须是数组", "")
	}
	if len(raw) > 50 {
		return errResult("invalid_args", "items 最多 50 项", "")
	}
	items := make([]map[string]any, 0, len(raw))
	var b strings.Builder
	pending, inProgress, completed := 0, 0, 0
	for _, entry := range raw {
		obj, ok := entry.(map[string]any)
		if !ok {
			return errResult("invalid_args", "items 的每一项必须是对象", "")
		}
		text, _ := obj["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" {
			return errResult("invalid_args", "todo 项 text 不能为空", "")
		}
		status, _ := obj["status"].(string)
		if status == "" {
			status = "pending"
		}
		switch status {
		case "pending":
			pending++
			b.WriteString("[ ] " + text + "\n")
		case "in_progress":
			inProgress++
			b.WriteString("[~] " + text + "\n")
		case "completed":
			completed++
			b.WriteString("[x] " + text + "\n")
		default:
			return errResult("invalid_args", "status 必须是 pending/in_progress/completed", "")
		}
		items = append(items, map[string]any{"text": text, "status": status})
	}
	render := strings.TrimRight(b.String(), "\n")
	if render == "" {
		render = "(empty todo list)"
	}
	return tool.Result{
		OK: true, Data: map[string]any{"items": items, "pending": pending, "inProgress": inProgress, "completed": completed},
		Render: render, Target: "todo list", Summary: fmt.Sprintf("%d 项（完成 %d）", len(items), completed),
	}
}

func askUserHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	question, _ := tool.ArgString(args, "question")
	question = strings.TrimSpace(question)
	if question == "" {
		return errResult("invalid_args", "question 不能为空", "")
	}
	// Pause=true 会被 loop 识别为等待用户回答，本轮结束；用户下一条消息继续。
	return tool.Result{
		OK: true, Pause: true, Data: map[string]any{"question": question, "status": "awaiting_user"},
		Render: "等待用户回答：" + question, Target: question, Summary: "等待用户回答",
	}
}

func registerMisc(reg *tool.Registry) error {
	tools := []tool.Tool{
		{
			Name: "todo", Description: "写入/更新当前任务计划（todo list），用于长任务跟踪进度；每次传入完整列表。",
			Parameters: objectSchema(map[string]any{
				"items": arrayProp("待办列表（完整覆盖）", objectSchema(map[string]any{
					"text":   stringProp("任务描述"),
					"status": enumProp("状态", "pending", "in_progress", "completed"),
				}, "text", "status")),
			}, "items"),
			ReadOnly: false, ConcurrencySafe: false, Timeout: 5 * time.Second,
			Handler: todoHandler,
		},
		{
			Name: "ask_user", Description: "当需求不明确或需要用户决策时向用户提问；提问后本轮暂停，等待用户下一条消息。",
			Parameters: objectSchema(map[string]any{
				"question": stringProp("要向用户提出的问题"),
			}, "question"),
			ReadOnly: true, ConcurrencySafe: true, Timeout: 5 * time.Second,
			Handler: askUserHandler,
		},
	}
	for _, item := range tools {
		if err := reg.Register(item); err != nil {
			return err
		}
	}
	return nil
}
