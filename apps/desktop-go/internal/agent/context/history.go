package context

import (
	"encoding/json"
	"strings"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
)

// HistoryItem 是派生出的单条模型消息及其来源事件（供压缩按 seq 选择区间）。
type HistoryItem struct {
	Seq          int64
	Message      provider.Message
	IsToolResult bool
	ToolCallID   string
	ToolName     string
	Retain       bool
}

// TodoItem 是 todo 工具写入的条目。
type TodoItem struct {
	Text   string `json:"text"`
	Status string `json:"status"`
}

// History 是从事件日志派生的当前 epoch 模型历史。
type History struct {
	Epoch        int
	KeptSeq      int64
	Summary      string
	Retained     string
	SummarySeq   int64
	HasSummary   bool
	Messages     []provider.Message
	Items        []HistoryItem
	Cleared      map[string]bool
	Pruned       map[string]string
	Todos        []TodoItem
	LastEventSeq int64
}

// BuildHistory 根据事件日志构造当前 epoch 的模型消息。
//
// 规则（与 DESIGN §7 一致）：
//   - 最新的 context.summary / context.reset / context.trim 事件定义新 epoch：
//     其 summary 文本进入上下文，keptSeq 之前的历史事件被替换；
//   - seq >= keptSeq 的事件按顺序重建为 user / assistant / tool 消息；
//   - microcompact / pruned 事件按 toolCallId 替换工具结果内容；
//   - 其它控制事件（tool.call、model.request、metrics 等）不进入模型消息。
func BuildHistory(events []event.Event) History {
	history := History{Cleared: map[string]bool{}, Pruned: map[string]string{}}
	if len(events) == 0 {
		return history
	}

	anchorIndex := -1
	carriedSummary := ""
	carriedRetained := ""
	for index, item := range events {
		switch item.Type {
		case event.ContextSummary, event.ContextReset, event.ContextTrim:
			anchorIndex = index
			history.Epoch = int(event.Int64(item.Data, "toEpoch"))
			if history.Epoch == 0 {
				history.Epoch = int(event.Int64(item.Data, "epoch"))
			}
			history.KeptSeq = event.Int64(item.Data, "keptSeq")
			history.SummarySeq = item.Seq
			if _, exists := item.Data["summary"]; exists {
				carriedSummary = event.String(item.Data, "summary")
			}
			if _, exists := item.Data["retainedText"]; exists {
				carriedRetained = event.String(item.Data, "retainedText")
			}
			history.Summary = carriedSummary
			history.Retained = carriedRetained
			history.HasSummary = carriedSummary != "" || carriedRetained != ""
		}
	}

	// eventInEpoch 判断事件是否属于当前 epoch：keptSeq > 0 时按 seq 过滤；
	// 否则只取最新锚点之后的事件。
	eventInEpoch := func(index int, item event.Event) bool {
		if item.Type == event.ContextSummary || item.Type == event.ContextReset || item.Type == event.ContextTrim {
			return false
		}
		if anchorIndex < 0 {
			return true
		}
		if history.KeptSeq > 0 {
			return item.Seq >= history.KeptSeq
		}
		return index > anchorIndex
	}

	// 收集 epoch 起点之后的压缩变换事件。
	for index, item := range events {
		if anchorIndex >= 0 && !eventInEpoch(index, item) {
			continue
		}
		switch item.Type {
		case event.ContextMicrocompact:
			for _, id := range event.Strings(item.Data, "clearedCallIds") {
				history.Cleared[id] = true
			}
		case event.ContextPruned:
			if replacements := event.Map(item.Data, "replacements"); replacements != nil {
				for id, value := range replacements {
					if text, ok := value.(string); ok {
						history.Pruned[id] = text
					}
				}
			}
		}
	}

	if anchorIndex >= 0 && history.HasSummary {
		summary := "<compacted-summary>\n" + history.Summary
		if history.Retained != "" {
			summary += "\n\n<retained-tool-outputs>\n" + history.Retained + "\n</retained-tool-outputs>"
		}
		summary += "\n</compacted-summary>"
		history.Messages = append(history.Messages, provider.Message{Role: provider.RoleUser, Content: summary})
		history.Items = append(history.Items, HistoryItem{
			Seq: history.SummarySeq, Message: provider.Message{Role: provider.RoleUser, Content: summary},
		})
	}

	for index, item := range events {
		if anchorIndex >= 0 && !eventInEpoch(index, item) {
			continue
		}
		history.LastEventSeq = item.Seq
		switch item.Type {
		case event.UserMessage:
			text := event.String(item.Data, "text")
			msg := provider.Message{Role: provider.RoleUser, Content: text}
			history.Messages = append(history.Messages, msg)
			history.Items = append(history.Items, HistoryItem{Seq: item.Seq, Message: msg})
		case event.ModelResponse:
			msg := provider.Message{Role: provider.RoleAssistant, Content: event.String(item.Data, "text")}
			msg.ToolCalls = decodeToolCalls(item.Data["toolCalls"])
			if msg.Content == "" && len(msg.ToolCalls) == 0 {
				continue
			}
			history.Messages = append(history.Messages, msg)
			history.Items = append(history.Items, HistoryItem{Seq: item.Seq, Message: msg})
		case event.ToolResult:
			callID := event.String(item.Data, "toolCallId")
			toolName := event.String(item.Data, "name")
			content := event.String(item.Data, "render")
			if content == "" {
				if raw, ok := item.Data["data"]; ok {
					encoded, _ := json.Marshal(raw)
					content = string(encoded)
				}
			}
			if history.Cleared[callID] {
				content = "[tool result cleared: " + toolName + "]"
			} else if replacement, ok := history.Pruned[callID]; ok {
				content = replacement
			}
			retain := event.Bool(item.Data, "retain")
			msg := provider.Message{Role: provider.RoleTool, Content: content, ToolCallID: callID, Name: toolName}
			history.Messages = append(history.Messages, msg)
			history.Items = append(history.Items, HistoryItem{
				Seq: item.Seq, Message: msg, IsToolResult: true, ToolCallID: callID, ToolName: toolName, Retain: retain,
			})
		case event.TodoUpdated:
			history.Todos = decodeTodos(item.Data["items"])
		default:
			if item.Seq > history.LastEventSeq {
				history.LastEventSeq = item.Seq
			}
		}
	}
	if len(events) > 0 && events[len(events)-1].Seq > history.LastEventSeq {
		history.LastEventSeq = events[len(events)-1].Seq
	}
	return history
}

func decodeToolCalls(raw any) []provider.ToolCall {
	list, ok := raw.([]any)
	if !ok {
		if typed, ok := raw.([]provider.ToolCall); ok {
			return append([]provider.ToolCall(nil), typed...)
		}
		return nil
	}
	out := make([]provider.ToolCall, 0, len(list))
	for _, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		id, _ := obj["id"].(string)
		name, _ := obj["name"].(string)
		args, _ := obj["arguments"].(string)
		if args == "" {
			if value, exists := obj["arguments"]; exists && value != nil {
				encoded, _ := json.Marshal(value)
				args = string(encoded)
			}
		}
		if name == "" {
			continue
		}
		out = append(out, provider.ToolCall{ID: id, Name: name, Arguments: args})
	}
	return out
}

func decodeTodos(raw any) []TodoItem {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]TodoItem, 0, len(list))
	for _, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		text, _ := obj["text"].(string)
		status, _ := obj["status"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, TodoItem{Text: text, Status: status})
	}
	return out
}
