package context

import (
	"encoding/json"
	"math"

	"baton/internal/agent/provider"
)

// EstimateText 是保守的 token 估算：ASCII 约 4 字符/token，非 ASCII 约 1.5 字符/token。
// 若 provider 提供真实 usage，会用于校准误差（见设计文档 §5.1）。
func EstimateText(text string) int {
	if text == "" {
		return 0
	}
	ascii := 0
	other := 0
	for _, r := range text {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	tokens := float64(ascii)/4.0 + float64(other)/1.5
	value := int(math.Ceil(tokens))
	if value < 1 {
		value = 1
	}
	return value
}

// EstimateMessage 估算单条消息（含角色/工具调用开销）的 token。
func EstimateMessage(msg provider.Message) int {
	total := 4 + EstimateText(msg.Content)
	for _, call := range msg.ToolCalls {
		total += 8 + EstimateText(call.Name) + EstimateText(call.Arguments)
	}
	if msg.ToolCallID != "" {
		total += 4
	}
	if msg.Name != "" {
		total += 2
	}
	return total
}

// EstimateMessages 估算一组消息的 token。
func EstimateMessages(messages []provider.Message) int {
	total := 0
	for _, msg := range messages {
		total += EstimateMessage(msg)
	}
	return total
}

// EstimateTools 估算工具 schema 的 token（JSON 序列化后按文本估算）。
func EstimateTools(tools []provider.ToolSpec) int {
	total := 0
	for _, spec := range tools {
		raw, _ := json.Marshal(spec)
		total += 8 + EstimateText(string(raw))
	}
	return total
}
