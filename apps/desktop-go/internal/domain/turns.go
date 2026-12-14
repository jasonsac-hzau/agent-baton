package domain

import "strconv"

// 轮次聚合：一轮 = 一个 ask 起，到下一个 ask 前止（ARCHITECTURE.md §4.3）。
// ask 之前的事件不属于任何轮，丢弃。

// Turn 是一轮会话。
type Turn struct {
	ID        string  `json:"id"`
	SessionID string  `json:"sessionId"`
	Agent     string  `json:"agent"`
	StartedAt string  `json:"startedAt"`
	EndedAt   *string `json:"endedAt"`
	UserInput Event   `json:"userInput"`
	Steps     []Event `json:"steps"`
	ToolCalls int     `json:"toolCalls"`
	FileCount int     `json:"fileCount"`
	Failures  int     `json:"failures"`
}

func countToolCalls(steps []Event) int {
	count := 0
	for _, step := range steps {
		if toolKinds[step.Kind] {
			count++
		}
	}
	return count
}

func countFiles(steps []Event) int {
	files := make(map[string]bool, 8)
	for _, step := range steps {
		if step.Kind == KindMod && step.Target != "" {
			files[step.Target] = true
		}
	}
	return len(files)
}

// countFailures 用弱信号：命令或回复摘要里出现失败字样。
// 精确计数需要回读 function_call_result，但那会破坏「不持久化内容」的约定。
func countFailures(steps []Event) int {
	count := 0
	for _, step := range steps {
		if (step.Kind == KindCmd || step.Kind == KindReply) && failureHint(step.Summary) {
			count++
		}
	}
	return count
}

func finalizeTurn(userInput Event, steps []Event, index int) Turn {
	var endedAt *string
	if len(steps) > 0 {
		ts := steps[len(steps)-1].TS
		endedAt = &ts
	}
	return Turn{
		ID:        userInput.Session + "-" + strconv.Itoa(index),
		SessionID: userInput.Session,
		Agent:     userInput.Agent,
		StartedAt: userInput.TS,
		EndedAt:   endedAt,
		UserInput: userInput,
		Steps:     steps,
		ToolCalls: countToolCalls(steps),
		FileCount: countFiles(steps),
		Failures:  countFailures(steps),
	}
}

// AggregateTurns 按 ask 事件切分轮次。
func AggregateTurns(events []Event) []Turn {
	turns := make([]Turn, 0, 8)
	var currentInput *Event
	var steps []Event

	for _, event := range events {
		if event.Kind == KindAsk {
			if currentInput != nil {
				turns = append(turns, finalizeTurn(*currentInput, steps, len(turns)))
			}
			input := event
			currentInput = &input
			steps = nil
			continue
		}
		if currentInput == nil {
			continue
		}
		steps = append(steps, event)
	}
	if currentInput != nil {
		turns = append(turns, finalizeTurn(*currentInput, steps, len(turns)))
	}
	return turns
}

// RecentTurns 取最近 N 轮，用于面板首屏。
func RecentTurns(turns []Turn, limit int) []Turn {
	if limit <= 0 || len(turns) <= limit {
		return turns
	}
	return turns[len(turns)-limit:]
}
