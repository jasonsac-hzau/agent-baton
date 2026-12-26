package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/loop"
	"baton/internal/agent/providers"
	"baton/internal/harness"
	"baton/internal/shared/codes"
)

// 内置 Harness 的 agent 运行接口（API.md V1.2 草案）。
//
// 与旧 /harness/sessions* 的关系：旧接口只记录用户消息；/sessions/run 启动真实
// turn（事件日志 + 模型 + 工具），/sessions/events 读取事件流。会话投影仍同步到
// ~/.baton/harness/sessions/<id>.json，旧列表/详情接口保持兼容。

// HarnessRunPayload 是 POST /harness/sessions/run 的响应。
type HarnessRunPayload struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	TurnID    string `json:"turnId"`
	Workspace string `json:"workspace"`
	Mode      string `json:"mode"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
}

// HarnessEventsPayload 是 GET /harness/sessions/events 的 JSON 响应（follow 缺省）。
type HarnessEventsPayload struct {
	OK           bool          `json:"ok"`
	SessionID    string        `json:"sessionId"`
	Events       []event.Event `json:"events"`
	LastSeq      int64         `json:"lastSeq"`
	Active       bool          `json:"active"`
	ActiveTurnID string        `json:"activeTurnId,omitempty"`
	Usage        event.Usage   `json:"usage"`
}

// HarnessUsagePayload 是 GET /harness/sessions/usage 的响应。
type HarnessUsagePayload struct {
	OK           bool        `json:"ok"`
	SessionID    string      `json:"sessionId"`
	Usage        event.Usage `json:"usage"`
	Active       bool        `json:"active"`
	ActiveTurnID string      `json:"activeTurnId,omitempty"`
}

// HarnessAgentState 是桌面端/测试读取运行时信息的只读入口。
func (s *Service) HarnessAgentRunner() *loop.Runner { return s.Agent }

// dispatchHarnessAgent 分发 agent 运行接口；HTTP 服务与桌面 AssetHandler 共用。
func (s *Server) dispatchHarnessAgent(w http.ResponseWriter, r *http.Request, u *url.URL) bool {
	switch u.Path {
	case "/api/v1/harness/sessions/run":
		s.handleHarnessRun(w, r, u)
		return true
	case "/api/v1/harness/sessions/events":
		s.handleHarnessEvents(w, r, u)
		return true
	case "/api/v1/harness/sessions/cancel":
		s.handleHarnessCancel(w, r, u)
		return true
	case "/api/v1/harness/sessions/input":
		s.handleHarnessInput(w, r, u)
		return true
	case "/api/v1/harness/sessions/usage":
		s.handleHarnessUsage(w, r, u)
		return true
	case "/api/v1/harness/approvals":
		s.handleHarnessApprovals(w, r, u)
		return true
	case "/api/v1/harness/config":
		s.handleHarnessConfig(w, r, u)
		return true
	case "/api/v1/harness/config/discover":
		s.handleHarnessConfigDiscover(w, r, u)
		return true
	case "/api/v1/harness/account":
		s.handleHarnessAccount(w, r, u)
		return true
	case "/api/v1/harness/memory/dream":
		s.handleHarnessMemoryDream(w, r, u)
		return true
	case "/api/v1/harness/workspaces":
		s.handleHarnessWorkspaces(w, r, u)
		return true
	case "/api/v1/harness/workspaces/pick":
		s.handleHarnessWorkspacePick(w, r)
		return true
	case "/api/v1/harness/stream-info":
		s.handleHarnessStreamInfo(w, r)
		return true
	}
	return false
}

// StartHarnessRun 是 POST /harness/sessions/run 的核心逻辑。
func (s *Service) StartHarnessRun(workspacePath, sessionID, text, mode, providerID, model string) (HarnessRunPayload, error) {
	if s.Agent == nil {
		return HarnessRunPayload{}, codes.New(codes.Internal, "Harness agent 未初始化")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return HarnessRunPayload{}, codes.New(codes.Usage, "text 不能为空")
	}
	// 使用内置 Provider Manager 时先解析 key/model：未配置 key 直接 400（便于前端提示去设置），
	// 并把解析后的 provider/model 回填，保证事件与响应记录实际使用的模型。
	if mgr, ok := s.Agent.Provider.(*providers.Manager); ok && mgr == s.Providers {
		resolved, err := mgr.Resolve(providerID, model)
		if err != nil {
			return HarnessRunPayload{}, codes.New(codes.Usage, err.Error())
		}
		if strings.TrimSpace(providerID) == "" {
			providerID = resolved.ProviderID
		}
		if strings.TrimSpace(model) == "" {
			model = resolved.Model
		}
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID != "" {
		existing, err := harness.Load(sessionID)
		if err != nil {
			if errors.Is(err, harness.ErrNotFound) {
				return HarnessRunPayload{}, harnessSessionNotFound
			}
			return HarnessRunPayload{}, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()})
		}
		if strings.TrimSpace(workspacePath) == "" {
			workspacePath = existing.Workspace
		}
	} else {
		resolved, err := s.resolveHarnessWorkspace(workspacePath)
		if err != nil {
			return HarnessRunPayload{}, err
		}
		workspacePath = resolved
	}
	result, err := s.Agent.Start(context.Background(), loop.RunRequest{
		SessionID: sessionID, Workspace: workspacePath, Text: text, Mode: mode, Provider: providerID, Model: model,
	})
	if err != nil {
		return HarnessRunPayload{}, mapAgentError(err)
	}
	if _, touchErr := harness.AddWorkspaceRegistry(result.Workspace, ""); touchErr != nil {
		// 工作区记录仅用于最近列表，写入失败不影响本轮运行。
		_ = touchErr
	}
	return HarnessRunPayload{
		OK: true, SessionID: result.SessionID, TurnID: result.TurnID,
		Workspace: result.Workspace, Mode: result.Mode, Provider: result.Provider, Model: result.Model,
	}, nil
}

func mapAgentError(err error) error {
	switch {
	case errors.Is(err, loop.ErrBusy):
		return codes.New(codes.Usage, "该会话已有 turn 正在运行")
	case errors.Is(err, loop.ErrNoWorkspace):
		return codes.New(codes.Usage, "workspace 不能为空")
	case errors.Is(err, loop.ErrNotConfigured):
		return codes.New(codes.Usage, "未配置模型：请设置 BATON_HARNESS_MODEL 与 BATON_HARNESS_API_KEY")
	case errors.Is(err, loop.ErrNoActiveTurn):
		return codes.New(codes.Usage, "该会话没有正在运行的 turn")
	case errors.Is(err, harness.ErrNotFound):
		return harnessSessionNotFound
	default:
		return codes.Newf(codes.Usage, err.Error(), nil)
	}
}

func (s *Server) handleHarnessRun(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "不支持的方法", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	sessionID, _ := body["sessionId"].(string)
	workspacePath, _ := body["workspace"].(string)
	text, _ := body["text"].(string)
	mode, _ := body["mode"].(string)
	providerID, _ := body["provider"].(string)
	model, _ := body["model"].(string)
	payload, err := s.StartHarnessRun(workspacePath, sessionID, text, mode, providerID, model)
	if err != nil {
		if errors.Is(err, harnessSessionNotFound) {
			writeErrorStatus(w, http.StatusNotFound, codes.Usage, "会话不存在", nil)
			return
		}
		if strings.Contains(err.Error(), "已有 turn") {
			writeErrorStatus(w, http.StatusConflict, codes.Usage, err.Error(), nil)
			return
		}
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleHarnessEvents(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	if s.Agent == nil || s.Agent.Store == nil {
		writeError(w, codes.Internal, "Harness agent 未初始化", nil)
		return
	}
	sessionID := strings.TrimSpace(u.Query().Get("sessionId"))
	if sessionID == "" {
		writeError(w, codes.Usage, "sessionId 不能为空", nil)
		return
	}
	if _, err := harness.Load(sessionID); err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			writeErrorStatus(w, http.StatusNotFound, codes.Usage, "会话不存在", nil)
			return
		}
		writeCodedError(w, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()}))
		return
	}
	since, _ := strconv.ParseInt(u.Query().Get("since"), 10, 64)
	follow := u.Query().Get("follow")
	if follow == "1" || follow == "true" {
		s.serveHarnessEventsSSE(w, r, sessionID, since)
		return
	}
	events, err := s.Agent.Store.Read(sessionID)
	if err != nil {
		writeCodedError(w, codes.Newf(codes.Internal, "读取事件失败", map[string]any{"reason": err.Error()}))
		return
	}
	filtered := make([]event.Event, 0, len(events))
	var lastSeq int64
	for _, item := range events {
		if item.Seq > lastSeq {
			lastSeq = item.Seq
		}
		if item.Seq > since {
			filtered = append(filtered, item)
		}
	}
	activeTurn, active := s.Agent.Active(sessionID)
	writeJSON(w, http.StatusOK, HarnessEventsPayload{
		OK: true, SessionID: sessionID, Events: filtered, LastSeq: lastSeq,
		Active: active, ActiveTurnID: activeTurn, Usage: event.SumUsage(events),
	})
}

func (s *Server) serveHarnessEventsSSE(w http.ResponseWriter, r *http.Request, sessionID string, since int64) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, codes.Internal, "当前连接不支持流式响应", nil)
		return
	}
	// 先订阅再读已有事件，避免读与订阅之间漏事件；重复事件由 lastSent 过滤。
	ch, cancel := s.Agent.Subscribe(sessionID)
	defer cancel()

	events, err := s.Agent.Store.Read(sessionID)
	if err != nil {
		writeCodedError(w, codes.Newf(codes.Internal, "读取事件失败", map[string]any{"reason": err.Error()}))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	lastSent := since
	send := func(item event.Event) bool {
		if item.Seq <= lastSent {
			return true
		}
		raw, marshalErr := json.Marshal(item)
		if marshalErr != nil {
			return true
		}
		if _, writeErr := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", item.Seq, item.Type, raw); writeErr != nil {
			return false
		}
		flusher.Flush()
		lastSent = item.Seq
		return true
	}
	for _, item := range events {
		if !send(item) {
			return
		}
	}
	// 若客户端已经追上且会话空闲，先发一个注释帧让前端确认连接建立。
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case item := <-ch:
			if !send(item) {
				return
			}
		case <-ping.C:
			if _, writeErr := fmt.Fprint(w, ": ping\n\n"); writeErr != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleHarnessCancel(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	if s.Agent == nil {
		writeError(w, codes.Internal, "Harness agent 未初始化", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	sessionID, _ := body["sessionId"].(string)
	turnID, _ := body["turnId"].(string)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		writeError(w, codes.Usage, "sessionId 不能为空", nil)
		return
	}
	if err := s.Agent.Cancel(sessionID, strings.TrimSpace(turnID)); err != nil {
		if errors.Is(err, loop.ErrNoActiveTurn) {
			writeErrorStatus(w, http.StatusConflict, codes.Usage, "该会话没有正在运行的 turn", nil)
			return
		}
		writeErrorStatus(w, http.StatusConflict, codes.Usage, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleHarnessInput(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	if s.Agent == nil {
		writeError(w, codes.Internal, "Harness agent 未初始化", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	rawSession, _ := body["sessionId"].(string)
	text, _ := body["text"].(string)
	kind, _ := body["kind"].(string)
	rawSession = strings.TrimSpace(rawSession)
	if rawSession == "" {
		writeError(w, codes.Usage, "sessionId 不能为空", nil)
		return
	}
	if _, err := harness.Load(rawSession); err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			writeErrorStatus(w, http.StatusNotFound, codes.Usage, "会话不存在", nil)
			return
		}
		writeCodedError(w, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()}))
		return
	}
	if err := s.Agent.EnqueueInput(context.Background(), rawSession, text, kind); err != nil {
		if errors.Is(err, loop.ErrNoActiveTurn) {
			writeErrorStatus(w, http.StatusConflict, codes.Usage, "没有活动 turn，无法追加 steer/inject 输入", nil)
			return
		}
		writeError(w, codes.Usage, err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleHarnessUsage(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	sessionID := strings.TrimSpace(u.Query().Get("sessionId"))
	if sessionID == "" {
		writeError(w, codes.Usage, "sessionId 不能为空", nil)
		return
	}
	if _, err := harness.Load(sessionID); err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			writeErrorStatus(w, http.StatusNotFound, codes.Usage, "会话不存在", nil)
			return
		}
		writeCodedError(w, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()}))
		return
	}
	events, err := s.Agent.Store.Read(sessionID)
	if err != nil {
		writeCodedError(w, codes.Newf(codes.Internal, "读取事件失败", map[string]any{"reason": err.Error()}))
		return
	}
	activeTurn, active := s.Agent.Active(sessionID)
	writeJSON(w, http.StatusOK, HarnessUsagePayload{
		OK: true, SessionID: sessionID, Usage: event.SumUsage(events), Active: active, ActiveTurnID: activeTurn,
	})
}

func (s *Server) handleHarnessApprovals(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	if s.Agent == nil || s.Agent.Approvals == nil {
		writeError(w, codes.Usage, "当前没有待处理的审批", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	sessionID, _ := body["sessionId"].(string)
	approvalID, _ := body["approvalId"].(string)
	decision, _ := body["decision"].(string)
	sessionID = strings.TrimSpace(sessionID)
	approvalID = strings.TrimSpace(approvalID)
	if sessionID == "" || approvalID == "" {
		writeError(w, codes.Usage, "sessionId 与 approvalId 不能为空", nil)
		return
	}
	switch decision {
	case "allowed-once", "rejected", "always":
	default:
		writeError(w, codes.Usage, "decision 必须是 allowed-once / rejected / always", nil)
		return
	}
	result, err := s.Agent.Approvals.Resolve(sessionID, approvalID, decision)
	if err != nil {
		writeErrorStatus(w, http.StatusConflict, codes.Usage, "审批不存在、已处理或 session 不匹配", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "decision": result})
}
