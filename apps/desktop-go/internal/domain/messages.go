package domain

import (
	"regexp"
	"sort"
	"strconv"
)

// 消息级投影：把事件流压成聊天记录。
//
// 与 turns.go 的区别：轮次用于复盘（一轮 = 一个 ask 起），消息用于聊天界面
// （一条提问 / 一条回复 / 一张工具卡片）。两者都从同一份事件派生，互不依赖。

const maxToolsPerCard = 40

var toolKinds = map[Kind]bool{KindMod: true, KindCmd: true, KindRead: true}

// failureRe 是「失败」的弱信号：命令摘要里出现失败字样。
// 精确判定要回读 function_call_result，但那违反「不持久化内容」的约定。
var failureRe = regexp.MustCompile(`(?i)失败|错误|error|failed|✗|exit code [1-9]`)

func failureHint(text string) bool { return failureRe.MatchString(text) }

func itoa(value int) string { return strconv.Itoa(value) }

// ChatTool 是工具卡片里的一项。
type ChatTool struct {
	Kind    Kind   `json:"kind"`
	Target  string `json:"target"`
	Summary string `json:"summary"`
	Failed  bool   `json:"failed"`
}

// ChatMessage 是聊天流里的一条。
type ChatMessage struct {
	ID    string     `json:"id"`
	Role  string     `json:"role"`
	Agent string     `json:"agent"`
	TS    string     `json:"ts"`
	Text  string     `json:"text"`
	Tools []ChatTool `json:"tools"`
}

// MessageInput 是一个 agent 的事件集。
type MessageInput struct {
	Agent  string
	Events []Event
}

// MessageResult 是投影结果；Cursor 供下次 since 使用。
type MessageResult struct {
	Messages []ChatMessage
	HasMore  bool
	Cursor   string
}

func toTool(event Event) ChatTool {
	return ChatTool{
		Kind:    event.Kind,
		Target:  event.Target,
		Summary: event.Summary,
		Failed:  event.Kind == KindCmd && failureHint(event.Summary),
	}
}

// projectAgent 把单个 agent 的事件映射成消息；连续工具事件合并成一张卡片。
func projectAgent(input MessageInput) []ChatMessage {
	out := make([]ChatMessage, 0, len(input.Events))
	pending := make([]ChatTool, 0, 8)
	pendingTS := ""

	flush := func() {
		if len(pending) == 0 {
			return
		}
		limit := len(pending)
		if limit > maxToolsPerCard {
			limit = maxToolsPerCard
		}
		out = append(out, ChatMessage{
			ID:    "t-" + input.Agent + "-" + pendingTS + "-" + itoa(len(out)),
			Role:  "tool",
			Agent: input.Agent,
			TS:    pendingTS,
			Text:  "",
			Tools: pending[:limit],
		})
		pending = pending[:0]
	}

	for _, event := range input.Events {
		if toolKinds[event.Kind] {
			if len(pending) == 0 {
				pendingTS = event.TS
			}
			pending = append(pending, toTool(event))
			continue
		}
		flush()

		switch event.Kind {
		case KindAsk:
			out = append(out, ChatMessage{
				ID: "u-" + input.Agent + "-" + itoa(event.Seq), Role: "user",
				Agent: input.Agent, TS: event.TS, Text: textOf(event), Tools: []ChatTool{},
			})
		case KindReply:
			out = append(out, ChatMessage{
				ID: "a-" + input.Agent + "-" + itoa(event.Seq), Role: "assistant",
				Agent: input.Agent, TS: event.TS, Text: textOf(event), Tools: []ChatTool{},
			})
		}
	}
	flush()
	return out
}

func textOf(event Event) string {
	if event.Content != "" {
		return event.Content
	}
	return event.Summary
}

// BuildMessages 合并多个 agent，按时间排序，支持 before 游标与 limit 截断。
//
// `Tools` 用空切片而不是 nil：JSON 里必须是 `[]`，前端直接 map/filter，
// null 会让它当场抛 TypeError。
func BuildMessages(inputs []MessageInput, limit int, before, since string) MessageResult {
	merged := make([]ChatMessage, 0, 64)
	for _, input := range inputs {
		merged = append(merged, projectAgent(input)...)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].TS == merged[j].TS {
			return merged[i].ID < merged[j].ID
		}
		return merged[i].TS < merged[j].TS
	})

	scoped := merged
	if before != "" {
		scoped = scoped[:0:0]
		for _, message := range merged {
			if message.TS < before {
				scoped = append(scoped, message)
			}
		}
	}

	fresh := scoped
	if since != "" {
		fresh = make([]ChatMessage, 0, len(scoped))
		for _, message := range scoped {
			if message.TS > since {
				fresh = append(fresh, message)
			}
		}
	}

	hasMore := since == "" && len(fresh) > limit
	messages := fresh
	if hasMore {
		messages = fresh[len(fresh)-limit:]
	}
	cursor := since
	if len(messages) > 0 {
		cursor = messages[len(messages)-1].TS
	}
	return MessageResult{Messages: messages, HasMore: hasMore, Cursor: cursor}
}
