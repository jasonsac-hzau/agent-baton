package harness

import (
	"strings"

	"baton/internal/agent/event"
)

// ProjectMessages 从事件日志派生 UI 消息（用户 / 助手 / 工具卡片）。
//
// 现有 /sessions 与 /sessions/messages 接口仍读写 Session.Messages；接入 agent loop 后，
// 事件日志是事实来源，本函数把日志投影回同一 Message 结构，保持旧接口与前端兼容。
func ProjectMessages(events []event.Event) []Message {
	out := make([]Message, 0, len(events))
	for _, item := range events {
		switch item.Type {
		case event.UserMessage:
			text := event.String(item.Data, "text")
			id := event.String(item.Data, "id")
			if id == "" {
				id = "m-" + itoa(item.Seq)
			}
			out = append(out, Message{
				ID: id, Role: "user", Agent: "user", TS: item.TS, Text: text, Tools: []ToolEntry{},
			})
		case event.ModelResponse:
			text := event.String(item.Data, "text")
			reasoning := event.String(item.Data, "reasoning")
			if strings.TrimSpace(text) == "" && strings.TrimSpace(reasoning) == "" {
				continue
			}
			id := event.String(item.Data, "id")
			if id == "" {
				id = "a-" + itoa(item.Seq)
			}
			out = append(out, Message{
				ID: id, Role: "assistant", Agent: "harness", TS: item.TS, Text: text,
				Reasoning: reasoning, Intermediate: hasToolCallsData(item.Data), Tools: []ToolEntry{},
			})
		case event.ToolResult:
			entry := toolEntryFromEvent(item)
			out = append(out, Message{
				ID: "t-" + itoa(item.Seq), Role: "tool", Agent: "harness", TS: item.TS,
				Text: "", Tools: []ToolEntry{entry},
			})
		}
	}
	return out
}

// hasToolCallsData 判断 model.response 是否带工具调用（该步为中间步骤，
// 其文本/思考过程属于结论前的过程流）。
func hasToolCallsData(data map[string]any) bool {
	if data == nil {
		return false
	}
	switch calls := data["toolCalls"].(type) {
	case []any:
		return len(calls) > 0
	case []map[string]any:
		return len(calls) > 0
	default:
		return false
	}
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	buf := make([]byte, 0, 20)
	for value > 0 {
		buf = append(buf, byte('0'+value%10))
		value /= 10
	}
	if negative {
		buf = append(buf, '-')
	}
	for left, right := 0, len(buf)-1; left < right; left, right = left+1, right-1 {
		buf[left], buf[right] = buf[right], buf[left]
	}
	return string(buf)
}

func toolEntryFromEvent(item event.Event) ToolEntry {
	tool := event.String(item.Data, "name")
	target := event.String(item.Data, "target")
	if target == "" {
		target = event.String(item.Data, "summary")
	}
	summary := event.String(item.Data, "summary")
	if summary == "" {
		if event.BoolDefault(item.Data, "ok", true) {
			summary = "完成"
		} else {
			summary = event.String(item.Data, "error")
			if summary == "" {
				summary = "失败"
			}
		}
	}
	kind := toolKind(tool)
	failed := !event.BoolDefault(item.Data, "ok", true)
	return ToolEntry{Kind: kind, Target: truncateRunes(collapse(target), 64), Summary: truncateRunes(collapse(summary), 60), Failed: failed}
}

func toolKind(tool string) string {
	switch tool {
	case "run_command":
		return "cmd"
	case "read_file", "list_files", "search_files", "search_content":
		return "read"
	case "edit_file", "apply_patch", "write_file":
		return "mod"
	default:
		return tool
	}
}

// SyncProjection 根据事件日志重建会话投影并落盘；保留标题/预览等已有字段，
// 若日志里出现用户消息则同步更新标题与预览。
func SyncProjection(store *event.Store, id string) (*Session, error) {
	session, err := Load(id)
	if err != nil {
		return nil, err
	}
	events, err := store.Read(id)
	if err != nil {
		return nil, err
	}
	updateProjection(session, events)
	if err := Save(session); err != nil {
		return nil, err
	}
	return session, nil
}

func updateProjection(session *Session, events []event.Event) {
	messages := ProjectMessages(events)
	session.Messages = messages
	if session.Messages == nil {
		session.Messages = []Message{}
	}
	for _, item := range events {
		if item.Type != event.UserMessage {
			continue
		}
		text := event.String(item.Data, "text")
		if collapsed := collapse(text); collapsed != "" {
			if session.Title == "" || session.Title == "新会话" {
				session.Title = titleFrom(text)
			}
			session.Preview = previewFrom(text)
		}
	}
	if len(events) > 0 {
		session.UpdatedAt = events[len(events)-1].TS
	}
}
