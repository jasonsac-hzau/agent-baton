package server

import (
	"errors"
	"net/url"
	"strconv"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
	"baton/internal/domain"
	"baton/internal/shared/codes"
	"baton/internal/workspace"
)

// 三个工具的名字，前端与 URL 参数都只用这三个字符串。
const (
	agentWorkbuddy = "workbuddy"
	agentDsh       = "dsh"
	agentDatalens  = "datalens"
)

var allAgents = []string{agentWorkbuddy, agentDsh, agentDatalens}

// LoadedEvents 是一次读取的结果。
type LoadedEvents struct {
	Events      []domain.Event
	Session     string
	SessionPath string
}

// resolveWorkspace 解析 `?workspace=`；缺省走注册表 active，再退到启动目录。
//
// 参数给了但目录不存在时返回 400：静默回落会让用户以为在看 A，实际在看 B。
func (s *Service) resolveWorkspace(u *url.URL) (string, error) {
	if raw := u.Query().Get("workspace"); raw != "" {
		path := workspace.Normalize(raw)
		if !workspace.IsDir(path) {
			return "", codes.Newf(codes.Usage, "工作区不存在或不是目录："+path, map[string]any{"workspace": raw})
		}
		return path, nil
	}
	registry := workspace.LoadRegistry()
	if registry.ActivePath != nil {
		path := workspace.Normalize(*registry.ActivePath)
		if workspace.IsDir(path) {
			return path, nil
		}
	}
	return workspace.Normalize(s.Root), nil
}

// collectEvents 按 agent 分派到各自的读取实现；三者都做增量，未变化时零解析。
func (s *Service) collectEvents(root, agent string) (*LoadedEvents, error) {
	switch agent {
	case agentDatalens:
		session := datalens.FindLatest(root, false)
		if session == nil {
			available := datalens.ListWorkspaces()
			limit := len(available)
			if limit > 8 {
				limit = 8
			}
			items := make([]map[string]any, 0, limit)
			for _, item := range available[:limit] {
				items = append(items, map[string]any{"workspace": item.Workspace, "sessions": item.Sessions})
			}
			return nil, codes.Newf(codes.StreamUnreadable, "未找到该项目在 CaDt-DataLens 下的会话", map[string]any{
				"expected":            "APPDATA/CandySweet/CaDt-DataLens/ai-sessions",
				"availableWorkspaces": items,
			})
		}
		state, _, err := datalens.Parse(*session, agent)
		if err != nil {
			return nil, codes.Newf(codes.StreamUnreadable, "读取 CaDt-DataLens 会话失败", map[string]any{"reason": err.Error()})
		}
		title := session.Title
		name := session.SessionID
		if title != "" {
			name = session.SessionID + "·" + title
		}
		return &LoadedEvents{Events: datalens.Finalize(state, 0), Session: name, SessionPath: session.LogPath}, nil

	case agentDsh:
		session := dsh.FindLatest(root)
		if session == nil {
			return nil, codes.Newf(codes.StreamUnreadable, "未找到该项目在 dsh 下的会话", map[string]any{
				"expected": sessionPathHint(root),
			})
		}
		state, _, err := dsh.Parse(*session, agent)
		if err != nil {
			return nil, codes.Newf(codes.StreamUnreadable, "读取 dsh 会话失败", map[string]any{"reason": err.Error()})
		}
		return &LoadedEvents{Events: dsh.Finalize(state, 0), Session: session.SessionID, SessionPath: session.Path}, nil

	default:
		session := workbuddy.FindLatest(root)
		if session == nil {
			return nil, codes.Newf(codes.StreamUnreadable, "未找到该项目在该工具的会话文件", map[string]any{"rootPath": root})
		}
		state, _, err := workbuddy.ReadSession(session.Path, workbuddy.Options{
			RootPath: root, Agent: agent, Session: session.SessionID,
		})
		if err != nil {
			return nil, codes.Newf(codes.StreamUnreadable, "读取 WorkBuddy 会话失败", map[string]any{"reason": err.Error()})
		}
		return &LoadedEvents{
			Events:      workbuddy.FinalizeEvents(state, 0),
			Session:     session.SessionID,
			SessionPath: session.Path,
		}, nil
	}
}

func sessionPathHint(root string) string {
	return dsh.SessionsRoot() + "/" + dsh.EncodeProjectPath(root)
}

// ---------------------------------------------------------------------------
// 聚合 payload
// ---------------------------------------------------------------------------

// Skipped 是「该工具读不到」的说明；并行时某个工具没动过属于正常状态。
type Skipped struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason"`
}

// MessagesPayload 是 /messages 的响应体。
type MessagesPayload struct {
	OK        bool                      `json:"ok"`
	Workspace string                    `json:"workspace"`
	Agent     string                    `json:"agent"`
	Messages  []domain.ChatMessage      `json:"messages"`
	HasMore   bool                      `json:"hasMore"`
	Mode      string                    `json:"mode"`
	Cursor    string                    `json:"cursor"`
	Activity  []domain.AgentActivity    `json:"activity"`
	Conflicts []domain.TimelineConflict `json:"conflicts"`
	Skipped   []Skipped                 `json:"skipped"`
}

// collectMessages 读一次事件，投影出消息与时间线；
// `agent=all` 为群聊，其余为单聊。
func (s *Service) collectMessages(root, agent string, limit int, before, since string) (MessagesPayload, error) {
	targets := allAgents
	if agent != "all" {
		targets = []string{agent}
	}

	inputs := make([]domain.MessageInput, 0, len(targets))
	timelineInputs := make([]domain.TimelineInput, 0, len(targets))
	skipped := make([]Skipped, 0, 2)

	for _, target := range targets {
		loaded, err := s.collectEvents(root, target)
		if err != nil {
			var coded *codes.Error
			if errors.As(err, &coded) {
				skipped = append(skipped, Skipped{Agent: target, Reason: coded.Message})
				continue
			}
			skipped = append(skipped, Skipped{Agent: target, Reason: err.Error()})
			continue
		}
		inputs = append(inputs, domain.MessageInput{Agent: target, Events: loaded.Events})
		timelineInputs = append(timelineInputs, domain.TimelineInput{Agent: target, Events: loaded.Events})
	}

	built := domain.BuildMessages(inputs, limit, before, since)
	timeline := domain.BuildTimeline(timelineInputs, 1, 0)

	mode := "full"
	if since != "" {
		mode = "incremental"
	}
	return MessagesPayload{
		OK: true, Workspace: root, Agent: agent,
		Messages: built.Messages, HasMore: built.HasMore, Mode: mode, Cursor: built.Cursor,
		Activity: timeline.Activity, Conflicts: timeline.Conflicts, Skipped: skipped,
	}, nil
}

// TimelinePayload 是 /timeline 的响应体。
type TimelinePayload struct {
	OK        bool                  `json:"ok"`
	Workspace string                `json:"workspace"`
	Timeline  domain.TimelineResult `json:"timeline"`
	Skipped   []Skipped             `json:"skipped"`
}

// collectTimeline 三工具并行视图：单个工具读不到不报错，写入 skipped。
func (s *Service) collectTimeline(root string, limit int) TimelinePayload {
	inputs := make([]domain.TimelineInput, 0, len(allAgents))
	skipped := make([]Skipped, 0, 2)
	for _, agent := range allAgents {
		loaded, err := s.collectEvents(root, agent)
		if err != nil {
			var coded *codes.Error
			if errors.As(err, &coded) {
				skipped = append(skipped, Skipped{Agent: agent, Reason: coded.Message})
			} else {
				skipped = append(skipped, Skipped{Agent: agent, Reason: err.Error()})
			}
			continue
		}
		inputs = append(inputs, domain.TimelineInput{Agent: agent, Events: loaded.Events})
	}
	return TimelinePayload{OK: true, Workspace: root, Timeline: domain.BuildTimeline(inputs, limit, 0), Skipped: skipped}
}

// TurnsPayload 是 /turns 的响应体。
//
// 注意：这个端点直接返回 payload 本身（没有 `ok` 字段）——Node 版是
// `sendJson(200, result.data)`，前端也按这个形状读。迁移时保持原样，
// 不要"顺手补上 ok"，否则前端 `data.turns` 会变成 undefined。
type TurnsPayload struct {
	Agent       string        `json:"agent"`
	Session     string        `json:"session"`
	SessionPath string        `json:"sessionPath"`
	Turns       []domain.Turn `json:"turns"`
	Total       int           `json:"total"`
	UpdatedAt   string        `json:"updatedAt"`
}

// collectTurns 按轮聚合；只有 detail 指定的那一轮保留回复全文。
func (s *Service) collectTurns(root, agent string, limit int, detailTurnID string) (TurnsPayload, error) {
	loaded, err := s.collectEvents(root, agent)
	if err != nil {
		return TurnsPayload{}, err
	}
	all := domain.AggregateTurns(loaded.Events)
	turns := domain.RecentTurns(all, limit)

	// 只有 detail 指定的那一轮保留回复全文，其余剥离 content 以控制体积。
	// 注意 detail 为空时**没有任何一轮**匹配，所以全部都要剥离——这与 Node 版
	// `turn.id === options.detailTurnId`（undefined 时恒 false）等价。
	for index := range turns {
		if turns[index].ID != detailTurnID {
			turns[index].Steps = stripContent(turns[index].Steps)
		}
	}

	return TurnsPayload{
		Agent: agent, Session: loaded.Session, SessionPath: loaded.SessionPath,
		Turns: turns, Total: len(all), UpdatedAt: domain.ISOFromMS(0),
	}, nil
}

func stripContent(steps []domain.Event) []domain.Event {
	out := make([]domain.Event, len(steps))
	for index, step := range steps {
		step.Content = ""
		out[index] = step
	}
	return out
}

// parseLimit 与 Node 版一致：1–200，非法值用默认。
func parseLimit(u *url.URL, fallback int) int {
	raw := u.Query().Get("limit")
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if value < 1 {
		return 1
	}
	if value > 200 {
		return 200
	}
	return value
}
