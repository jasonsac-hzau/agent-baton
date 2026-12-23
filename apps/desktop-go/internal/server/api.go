package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"baton/internal/domain"
	"baton/internal/shared/codes"
	"baton/internal/workspace"
)

// handleAPI 分发 `/api/v1/*` 端点（`/health` 已在鉴权之前处理掉）。
//
// 不做通用路由表：端点数量固定（14 条路径），显式分支比反射式 mux 更容易
// 与 docs/20-spec/API.md 逐条对照，也省掉一层匹配开销。
func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request, u *url.URL) bool {
	// 文件面是一族端点（/fs/list|read|raw|stat|write），前缀匹配优先
	if s.handleFs(w, r, u) {
		return true
	}
	if s.dispatchHarnessAgent(w, r, u) {
		return true
	}

	switch u.Path {
	case "/api/v1/workspaces":
		s.handleWorkspaces(w, r, u)
		return true
	case "/api/v1/workspaces/active":
		s.handleWorkspaceActive(w, r)
		return true
	case "/api/v1/messages":
		s.handleMessages(w, r, u)
		return true
	case "/api/v1/timeline":
		s.handleTimeline(w, r, u)
		return true
	case "/api/v1/turns":
		s.handleTurns(w, r, u)
		return true
	case "/api/v1/route":
		s.handleRoute(w, r, u)
		return true
	case "/api/v1/route/backtest":
		s.handleRouteBacktest(w, r, u)
		return true
	case "/api/v1/focus":
		s.handleFocus(w, r)
		return true
	case "/api/v1/harness/sessions":
		s.handleHarnessSessions(w, r, u)
		return true
	case "/api/v1/harness/sessions/messages":
		s.handleHarnessSessionMessages(w, r, u)
		return true
	case "/api/v1/external/workspaces":
		s.handleExternalWorkspaces(w, r, u)
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// 工作区
// ---------------------------------------------------------------------------

// WorkspaceItem 是列表里的条目（已纳管与候选共用同一形状）。
type WorkspaceItem struct {
	Path         string                `json:"path"`
	Alias        string                `json:"alias"`
	AddedAt      string                `json:"addedAt"`
	LastOpenedAt string                `json:"lastOpenedAt"`
	Registered   bool                  `json:"registered"`
	Exists       bool                  `json:"exists"`
	Markers      *workspace.Markers    `json:"markers"`
	Traces       []workspace.ToolTrace `json:"traces"`
	Sessions     int                   `json:"sessions"`
	LastActiveMS int64                 `json:"lastActiveMs"`
}

type WorkspaceList struct {
	OK         bool            `json:"ok"`
	Active     *string         `json:"active"`
	Items      []WorkspaceItem `json:"items"`
	Candidates []WorkspaceItem `json:"candidates"`
}

func (s *Service) workspaceList(registry workspace.Registry) WorkspaceList {
	discovered := workspace.Discover(false)
	byKey := make(map[string]workspace.Discovered, len(discovered))
	for _, item := range discovered {
		byKey[workspace.Key(item.Path)] = item
	}

	items := make([]WorkspaceItem, 0, len(registry.Items))
	registered := make(map[string]bool, len(registry.Items))
	for _, record := range registry.Items {
		key := workspace.Key(record.Path)
		registered[key] = true
		entry := WorkspaceItem{
			Path: record.Path, Alias: record.Alias,
			AddedAt: record.AddedAt, LastOpenedAt: record.LastOpenedAt,
			Registered: true, Exists: workspace.IsDir(record.Path),
			Markers: nil, Traces: []workspace.ToolTrace{},
		}
		if trace, ok := byKey[key]; ok {
			markers := trace.Markers
			entry.Markers = &markers
			entry.Traces = trace.Traces
			entry.Sessions = trace.Sessions
			entry.LastActiveMS = trace.LastActiveMS
		}
		items = append(items, entry)
	}

	candidates := make([]WorkspaceItem, 0, len(discovered))
	for _, item := range discovered {
		if registered[workspace.Key(item.Path)] {
			continue
		}
		markers := item.Markers
		candidates = append(candidates, WorkspaceItem{
			Path: item.Path, Alias: item.Name,
			AddedAt: "", LastOpenedAt: "",
			Registered: false, Exists: true,
			Markers: &markers, Traces: item.Traces,
			Sessions: item.Sessions, LastActiveMS: item.LastActiveMS,
		})
	}

	return WorkspaceList{OK: true, Active: registry.ActivePath, Items: items, Candidates: candidates}
}

const maxJSONBody = 64 * 1024

func readJSONBody(r *http.Request) (map[string]any, bool) {
	defer func() { _ = r.Body.Close() }()
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxJSONBody))
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		return nil, false
	}
	return body, true
}

func (s *Server) handleWorkspaces(w http.ResponseWriter, r *http.Request, u *url.URL) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.workspaceList(workspace.LoadRegistry()))

	case http.MethodPost:
		body, ok := readJSONBody(r)
		if !ok {
			writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
			return
		}
		raw, _ := body["path"].(string)
		raw = strings.TrimSpace(raw)
		if raw == "" {
			writeError(w, codes.Usage, "path 不能为空", nil)
			return
		}
		path := workspace.Normalize(raw)
		if !workspace.IsDir(path) {
			writeError(w, codes.Usage, "目录不存在："+path, nil)
			return
		}
		alias, _ := body["alias"].(string)
		next := workspace.Add(workspace.LoadRegistry(), path, alias)
		if err := workspace.SaveRegistry(next); err != nil {
			writeError(w, codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
			return
		}
		workspace.InvalidateDiscovery()
		writeJSON(w, http.StatusOK, s.workspaceList(next))

	case http.MethodDelete:
		raw := u.Query().Get("path")
		if raw == "" {
			writeError(w, codes.Usage, "path 不能为空", nil)
			return
		}
		next := workspace.Remove(workspace.LoadRegistry(), raw)
		if err := workspace.SaveRegistry(next); err != nil {
			writeError(w, codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, s.workspaceList(next))

	default:
		writeError(w, codes.Usage, "不支持的方法", nil)
	}
}

func (s *Server) handleWorkspaceActive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	body, ok := readJSONBody(r)
	if !ok {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	raw, _ := body["path"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		writeError(w, codes.Usage, "path 不能为空", nil)
		return
	}
	registry := workspace.LoadRegistry()
	if workspace.FindRecord(registry, raw) == nil {
		writeErrorStatus(w, http.StatusNotFound, codes.Usage, "该工作区未纳管，请先添加", nil)
		return
	}
	next := workspace.SetActive(registry, raw)
	if err := workspace.SaveRegistry(next); err != nil {
		writeError(w, codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "active": next.ActivePath})
}

// ---------------------------------------------------------------------------
// 读视图
// ---------------------------------------------------------------------------

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	agent := u.Query().Get("agent")
	if agent == "" {
		agent = "all"
	}
	payload, err := s.collectMessages(root, agent, parseLimit(u, 60), u.Query().Get("before"), u.Query().Get("since"))
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.collectTimeline(root, parseLimit(u, 200)))
}

func (s *Server) handleTurns(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return
	}
	agent := u.Query().Get("agent")
	if agent == "" {
		agent = agentWorkbuddy
	}
	limit := parseLimit(u, 20)
	payload, turnsErr := s.collectTurns(root, agent, limit, u.Query().Get("detail"))
	if turnsErr != nil {
		// 422 + 可操作的提示：detail 里可能带 availableWorkspaces，拼进 message 便于直接换项目
		var coded *codes.Error
		if asCoded(turnsErr, &coded) {
			message := coded.Message
			if detail, ok := coded.Detail.(map[string]any); ok {
				if items, exists := detail["availableWorkspaces"].([]map[string]any); exists && len(items) > 0 {
					names := make([]string, 0, 3)
					for index, item := range items {
						if index >= 3 {
							break
						}
						if value, isString := item["workspace"].(string); isString {
							names = append(names, value)
						}
					}
					if len(names) > 0 {
						message += "（已有会话的工作区：" + strings.Join(names, "、") + "）"
					}
				}
			}
			writeError(w, coded.Code, message, coded.Detail)
			return
		}
		writeError(w, codes.Internal, turnsErr.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// writeCodedError 把 *codes.Error 翻成响应；其它错误按内部错误处理。
func writeCodedError(w http.ResponseWriter, err error) {
	var coded *codes.Error
	if asCoded(err, &coded) {
		writeError(w, coded.Code, coded.Message, coded.Detail)
		return
	}
	writeError(w, codes.Internal, err.Error(), nil)
}

func asCoded(err error, target **codes.Error) bool {
	if err == nil {
		return false
	}
	coded, ok := err.(*codes.Error)
	if ok {
		*target = coded
	}
	return ok
}

// 让 domain 的默认排序/投影在本包内可见（保持引用，避免 import 被 goimports 清掉）。
var _ = domain.BuildTimeline
