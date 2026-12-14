package domain

import (
	"sort"
	"time"
)

// 跨工具时间线：按时间合并三工具事件，并顺带做两件「并行才成立」的事：
//
//  1. 活跃度：哪个 agent 最近还在动（并行时这是唯一有用的「谁在跑」信号）。
//  2. 冲突：同一文件在同一时间窗内被两个 agent 修改——串行使用不会出现，
//     并行才需要，也是「多 agent 一致性」里最实在的一条。

const (
	runningWindowMS  = 90_000
	conflictWindowMS = 10 * 60_000
)

// TimelineEvent 是带 agent 标签的事件（Event 本身已有 Agent，这里保留同形状便于前端消费）。
type TimelineEvent struct {
	Event
}

// AgentActivity 是一条工具的活跃度。
type AgentActivity struct {
	Agent       string  `json:"agent"`
	Events      int     `json:"events"`
	LastEventAt *string `json:"lastEventAt"`
	Running     bool    `json:"running"`
}

// TimelineConflict 是同目标的并发修改。
type TimelineConflict struct {
	Target  string   `json:"target"`
	Agents  []string `json:"agents"`
	FirstAt string   `json:"firstAt"`
	LastAt  string   `json:"lastAt"`
}

// TimelineResult 是 /timeline 的 timeline 字段。
type TimelineResult struct {
	Events    []Event            `json:"events"`
	Activity  []AgentActivity    `json:"activity"`
	Conflicts []TimelineConflict `json:"conflicts"`
}

// TimelineInput 是一个 agent 的事件集。
type TimelineInput struct {
	Agent  string
	Events []Event
}

func mergeInputs(inputs []TimelineInput) []Event {
	merged := make([]Event, 0, 64)
	for _, input := range inputs {
		for _, event := range input.Events {
			if event.Agent == "" {
				event.Agent = input.Agent
			}
			merged = append(merged, event)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].TS == merged[j].TS {
			return merged[i].Seq < merged[j].Seq
		}
		return merged[i].TS < merged[j].TS
	})
	return merged
}

func computeActivity(inputs []TimelineInput, nowMS int64) []AgentActivity {
	out := make([]AgentActivity, 0, len(inputs))
	for _, input := range inputs {
		var lastAt *string
		lastMS := int64(0)
		if len(input.Events) > 0 {
			last := input.Events[len(input.Events)-1]
			ts := last.TS
			lastAt = &ts
			if parsed, err := time.Parse(time.RFC3339Nano, last.TS); err == nil {
				lastMS = parsed.UnixMilli()
			}
		}
		out = append(out, AgentActivity{
			Agent:       input.Agent,
			Events:      len(input.Events),
			LastEventAt: lastAt,
			Running:     lastMS > 0 && nowMS-lastMS < runningWindowMS,
		})
	}
	return out
}

// computeConflicts 只统计 mod 事件：改同一文件才是真冲突。
// cmd / read 撞同一目标很常见，报警只会变成噪音。
func computeConflicts(events []Event) []TimelineConflict {
	byTarget := make(map[string][]Event)
	order := make([]string, 0, 8)
	for _, event := range events {
		if event.Kind != KindMod || event.Target == "" {
			continue
		}
		if _, seen := byTarget[event.Target]; !seen {
			order = append(order, event.Target)
		}
		byTarget[event.Target] = append(byTarget[event.Target], event)
	}

	conflicts := make([]TimelineConflict, 0, 4)
	for _, target := range order {
		list := byTarget[target]
		agents := make([]string, 0, 2)
		seen := map[string]bool{}
		for _, item := range list {
			if !seen[item.Agent] {
				seen[item.Agent] = true
				agents = append(agents, item.Agent)
			}
		}
		if len(agents) < 2 {
			continue
		}

		firstMS, lastMS := int64(0), int64(0)
		for index, item := range list {
			parsed, err := time.Parse(time.RFC3339Nano, item.TS)
			if err != nil {
				continue
			}
			ms := parsed.UnixMilli()
			if index == 0 || ms < firstMS {
				firstMS = ms
			}
			if index == 0 || ms > lastMS {
				lastMS = ms
			}
		}
		if lastMS-firstMS > conflictWindowMS {
			continue
		}

		conflicts = append(conflicts, TimelineConflict{
			Target:  target,
			Agents:  agents,
			FirstAt: list[0].TS,
			LastAt:  list[len(list)-1].TS,
		})
	}

	sort.SliceStable(conflicts, func(i, j int) bool { return conflicts[i].LastAt > conflicts[j].LastAt })
	return conflicts
}

// BuildTimeline 是 /timeline 的唯一实现入口。
func BuildTimeline(inputs []TimelineInput, limit int, nowMS int64) TimelineResult {
	if limit <= 0 {
		limit = 200
	}
	if nowMS == 0 {
		nowMS = time.Now().UnixMilli()
	}
	merged := mergeInputs(inputs)
	events := merged
	if len(merged) > limit {
		events = merged[len(merged)-limit:]
	}
	// 空切片而不是 nil：前端对 events 做 map，null 会抛错
	if events == nil {
		events = []Event{}
	}
	return TimelineResult{
		Events:    events,
		Activity:  computeActivity(inputs, nowMS),
		Conflicts: computeConflicts(events),
	}
}
