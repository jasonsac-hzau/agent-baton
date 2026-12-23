package context

import (
	"strings"
	"testing"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
)

func ev(seq int64, t event.Type, data map[string]any) event.Event {
	return event.New(seq, "turn-1", t, data)
}

func TestTokenEstimator(t *testing.T) {
	if EstimateText("") != 0 {
		t.Fatal("空文本应为 0 token")
	}
	if EstimateText("hello world") == 0 || EstimateText("你好世界") == 0 {
		t.Fatal("非空文本应大于 0")
	}
	if EstimateText("你好世界") < EstimateText("hi") {
		t.Fatal("非 ASCII 应占更多 token")
	}
	msgs := []provider.Message{{Role: provider.RoleUser, Content: "hello"}}
	if EstimateMessages(msgs) <= EstimateText("hello") {
		t.Fatal("消息开销应计入")
	}
	if EstimateTools([]provider.ToolSpec{{Name: "read_file", Parameters: map[string]any{"type": "object"}}}) == 0 {
		t.Fatal("工具 schema 应计入 token")
	}
}

func TestBuildHistoryBasic(t *testing.T) {
	events := []event.Event{
		ev(1, event.UserMessage, map[string]any{"text": "你好"}),
		ev(2, event.ModelResponse, map[string]any{
			"text": "",
			"toolCalls": []any{
				map[string]any{"id": "c1", "name": "read_file", "arguments": `{"path":"a.txt"}`},
			},
		}),
		ev(3, event.ToolResult, map[string]any{"toolCallId": "c1", "name": "read_file", "render": "1\talpha", "ok": true}),
		ev(4, event.ModelResponse, map[string]any{"text": "答案是 alpha"}),
		ev(5, event.TodoUpdated, map[string]any{"items": []any{map[string]any{"text": "步骤一", "status": "pending"}}}),
	}
	h := BuildHistory(events)
	if len(h.Messages) != 4 {
		t.Fatalf("应派生 4 条消息，得到 %d: %#v", len(h.Messages), h.Messages)
	}
	if h.Messages[0].Role != provider.RoleUser || h.Messages[0].Content != "你好" {
		t.Fatalf("用户消息不符: %#v", h.Messages[0])
	}
	if h.Messages[1].Role != provider.RoleAssistant || len(h.Messages[1].ToolCalls) != 1 || h.Messages[1].ToolCalls[0].Name != "read_file" {
		t.Fatalf("助手工具调用消息不符: %#v", h.Messages[1])
	}
	if h.Messages[2].Role != provider.RoleTool || h.Messages[2].ToolCallID != "c1" || h.Messages[2].Content != "1\talpha" {
		t.Fatalf("工具结果不符: %#v", h.Messages[2])
	}
	if h.Messages[3].Content != "答案是 alpha" {
		t.Fatalf("最终回复不符: %#v", h.Messages[3])
	}
	if len(h.Todos) != 1 || h.Todos[0].Text != "步骤一" {
		t.Fatalf("todo 不符: %#v", h.Todos)
	}
	if len(h.Items) != 4 || !h.Items[2].IsToolResult || h.Items[2].Seq != 3 {
		t.Fatalf("HistoryItem 不符: %#v", h.Items)
	}
}

func TestBuildHistoryMicrocompactAndPrune(t *testing.T) {
	events := []event.Event{
		ev(1, event.UserMessage, map[string]any{"text": "q"}),
		ev(2, event.ModelResponse, map[string]any{"toolCalls": []any{
			map[string]any{"id": "c1", "name": "run_command", "arguments": "{}"},
			map[string]any{"id": "c2", "name": "read_file", "arguments": "{}"},
		}}),
		ev(3, event.ToolResult, map[string]any{"toolCallId": "c1", "name": "run_command", "render": strings.Repeat("x", 100)}),
		ev(4, event.ToolResult, map[string]any{"toolCallId": "c2", "name": "read_file", "render": strings.Repeat("y", 100)}),
		ev(5, event.ContextMicrocompact, map[string]any{"clearedCallIds": []any{"c1"}}),
		ev(6, event.ContextPruned, map[string]any{"replacements": map[string]any{"c2": "pruned-c2"}}),
	}
	h := BuildHistory(events)
	if len(h.Messages) != 4 {
		t.Fatalf("消息数不符: %d", len(h.Messages))
	}
	if h.Messages[2].Content != "[tool result cleared: run_command]" {
		t.Fatalf("微压缩占位符不符: %q", h.Messages[2].Content)
	}
	if h.Messages[3].Content != "pruned-c2" {
		t.Fatalf("剪枝替换不符: %q", h.Messages[3].Content)
	}
}

func TestBuildHistorySummaryEpoch(t *testing.T) {
	events := []event.Event{
		ev(1, event.UserMessage, map[string]any{"text": "旧问题"}),
		ev(2, event.ModelResponse, map[string]any{"text": "旧回答"}),
		ev(3, event.ContextSummary, map[string]any{
			"fromEpoch": 0, "toEpoch": 1, "keptSeq": 3,
			"summary": "之前讨论了旧问题", "retainedText": "测试结果：通过",
		}),
		ev(4, event.UserMessage, map[string]any{"text": "新问题"}),
		ev(5, event.ContextMicrocompact, map[string]any{"clearedCallIds": []any{"old-call"}}),
	}
	h := BuildHistory(events)
	if h.Epoch != 1 || h.KeptSeq != 3 || !h.HasSummary {
		t.Fatalf("epoch 信息不符: %#v", h)
	}
	if len(h.Messages) != 2 {
		t.Fatalf("摘要 + 保留尾部应 2 条消息，得到 %d: %#v", len(h.Messages), h.Messages)
	}
	first := h.Messages[0]
	if first.Role != provider.RoleUser || !strings.Contains(first.Content, "之前讨论了旧问题") ||
		!strings.Contains(first.Content, "测试结果：通过") || !strings.Contains(first.Content, "<compacted-summary>") {
		t.Fatalf("摘要消息不符: %#v", first)
	}
	if h.Messages[1].Content != "新问题" {
		t.Fatalf("保留尾部消息不符: %#v", h.Messages[1])
	}

	// reset 无新摘要时应保留既有摘要并切换 epoch
	events2 := append(events, ev(6, event.UserMessage, map[string]any{"text": "再问"}),
		ev(7, event.ContextReset, map[string]any{"fromEpoch": 1, "toEpoch": 2, "keptSeq": 6, "summary": "之前讨论了旧问题", "reason": "overflow_fresh_window"}))
	h2 := BuildHistory(events2)
	if h2.Epoch != 2 || h2.KeptSeq != 6 || len(h2.Messages) != 2 || h2.Messages[1].Content != "再问" {
		t.Fatalf("reset 后历史不符: %#v", h2)
	}
}

func TestAssemblerBasic(t *testing.T) {
	a := NewAssembler()
	events := []event.Event{
		ev(1, event.UserMessage, map[string]any{"text": "hi"}),
		ev(2, event.ModelResponse, map[string]any{"text": "hello"}),
	}
	prompt, err := a.Build(BuildInput{
		Workspace: "/tmp/ws", Events: events,
		Tools: []provider.ToolSpec{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
		Now:   time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if prompt.System != CoreSystemPrompt || len(prompt.Messages) != 3 || len(prompt.Tools) != 1 {
		t.Fatalf("装配结果不符: %#v", prompt)
	}
	if prompt.Messages[0].Role != provider.RoleUser || !strings.Contains(prompt.Messages[0].Content, "<system-reminder>") {
		t.Fatalf("动态状态应插入最后一条 user 消息前: %#v", prompt.Messages)
	}
	if prompt.Messages[1].Content != "hi" || prompt.Messages[2].Content != "hello" {
		t.Fatalf("历史消息顺序不符: %#v", prompt.Messages)
	}
	if prompt.EstimatedTokens <= 0 || len(prompt.Breakdown) != 8 {
		t.Fatalf("token 分解不符: %#v", prompt)
	}
	sum := 0
	for _, part := range prompt.Breakdown {
		sum += part.Tokens
	}
	if sum != prompt.EstimatedTokens {
		t.Fatalf("分项之和 %d 应等于总计 %d", sum, prompt.EstimatedTokens)
	}
}
