package server

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"baton/internal/harness"
	"baton/internal/shared/codes"
	"baton/internal/workspace"
)

// 本软件 Harness 会话接口（ADR-033 / API.md §2.17–2.19）。
//
// 读写都落在 internal/harness（~/.baton/harness/sessions/<id>.json）。
// 发送仍走剪贴板：POST 只记录用户消息，不调用模型、不生成回复。

// HarnessSessionSummary 是列表里的会话摘要。
type HarnessSessionSummary struct {
	ID           string `json:"id"`
	Workspace    string `json:"workspace"`
	Title        string `json:"title"`
	CreatedAt    string `json:"createdAt"`
	UpdatedAt    string `json:"updatedAt"`
	Preview      string `json:"preview"`
	MessageCount int    `json:"messageCount"`
}

// HarnessSessionDetail 是单个会话详情（摘要字段 + messages）。
type HarnessSessionDetail struct {
	HarnessSessionSummary
	Messages []harness.Message `json:"messages"`
}

// HarnessWorkspaceGroup 是按工作区分组的会话列表项。
type HarnessWorkspaceGroup struct {
	Workspace string                  `json:"workspace"`
	Alias     string                  `json:"alias"`
	Sessions  []HarnessSessionSummary `json:"sessions"`
}

// HarnessSessionsPayload 是 GET /harness/sessions 的响应体。
type HarnessSessionsPayload struct {
	OK     bool                    `json:"ok"`
	Active *string                 `json:"active"`
	Groups []HarnessWorkspaceGroup `json:"groups"`
}

// HarnessSessionPayload 是新建 / 读取 / 追加消息的响应体。
type HarnessSessionPayload struct {
	OK      bool                 `json:"ok"`
	Session HarnessSessionDetail `json:"session"`
}

// harnessSessionNotFound 是会话不存在时的统一错误值；HTTP 层把它翻成 404。
var harnessSessionNotFound = codes.New(codes.Usage, "会话不存在")

func harnessSummary(session *harness.Session) HarnessSessionSummary {
	return HarnessSessionSummary{
		ID:           session.ID,
		Workspace:    session.Workspace,
		Title:        session.Title,
		CreatedAt:    session.CreatedAt,
		UpdatedAt:    session.UpdatedAt,
		Preview:      session.Preview,
		MessageCount: len(session.Messages),
	}
}

func harnessDetail(session *harness.Session) HarnessSessionDetail {
	messages := session.Messages
	if messages == nil {
		messages = []harness.Message{}
	}
	return HarnessSessionDetail{HarnessSessionSummary: harnessSummary(session), Messages: messages}
}

// mergeHarnessWorkspaceRecords 合并 Harness 独立工作区注册表与历史会话所属目录。
// 外部工作区注册表（~/.baton/workspaces.json）不参与，保证两个模块互不影响。
func mergeHarnessWorkspaceRecords(records []harness.WorkspaceRecord, sessions []harness.Session) []harness.WorkspaceRecord {
	byKey := make(map[string]*harness.WorkspaceRecord, len(records)+len(sessions))
	order := make([]string, 0, len(records)+len(sessions))
	for _, record := range records {
		key := workspace.Key(record.Path)
		if key == "" || record.Path == "" {
			continue
		}
		if _, exists := byKey[key]; exists {
			continue
		}
		copied := record
		byKey[key] = &copied
		order = append(order, key)
	}
	for index := range sessions {
		session := &sessions[index]
		if strings.TrimSpace(session.Workspace) == "" {
			continue
		}
		key := workspace.Key(session.Workspace)
		record, exists := byKey[key]
		if !exists {
			record = &harness.WorkspaceRecord{
				Path:         session.Workspace,
				Alias:        workspace.Name(session.Workspace),
				AddedAt:      session.CreatedAt,
				LastOpenedAt: session.UpdatedAt,
			}
			byKey[key] = record
			order = append(order, key)
		} else if session.UpdatedAt > record.LastOpenedAt {
			record.LastOpenedAt = session.UpdatedAt
		}
		if record.AddedAt == "" || (session.CreatedAt != "" && session.CreatedAt < record.AddedAt) {
			record.AddedAt = session.CreatedAt
		}
	}
	out := make([]harness.WorkspaceRecord, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LastOpenedAt != out[j].LastOpenedAt {
			return out[i].LastOpenedAt > out[j].LastOpenedAt
		}
		return out[i].AddedAt > out[j].AddedAt
	})
	return out
}

// HarnessSessions 是 GET /harness/sessions 的等价入口。
func (s *Service) HarnessSessions() (HarnessSessionsPayload, error) {
	registry := harness.LoadWorkspaceRegistry()
	all, err := harness.List()
	if err != nil {
		return HarnessSessionsPayload{}, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()})
	}
	records := mergeHarnessWorkspaceRecords(harness.ListWorkspaceRecords(), all)
	byWorkspace := make(map[string][]HarnessSessionSummary, len(records))
	for index := range all {
		summary := harnessSummary(&all[index])
		key := workspace.Key(summary.Workspace)
		byWorkspace[key] = append(byWorkspace[key], summary)
	}
	groups := make([]HarnessWorkspaceGroup, 0, len(records))
	for _, record := range records {
		sessions := byWorkspace[workspace.Key(record.Path)]
		if sessions == nil {
			sessions = []HarnessSessionSummary{}
		}
		alias := record.Alias
		if alias == "" {
			alias = workspace.Name(record.Path)
		}
		groups = append(groups, HarnessWorkspaceGroup{Workspace: record.Path, Alias: alias, Sessions: sessions})
	}
	return HarnessSessionsPayload{OK: true, Active: registry.ActivePath, Groups: groups}, nil
}

// resolveHarnessWorkspace 解析新建会话的工作区：空串取最近使用的 Harness 工作区，
// 再退到进程启动目录；显式传入时只要求本地目录存在（不要求外部工作区纳管）。
func (s *Service) resolveHarnessWorkspace(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		for _, record := range harness.ListWorkspaceRecords() {
			if workspace.IsDir(record.Path) {
				return workspace.Normalize(record.Path), nil
			}
		}
		if s.Root != "" && workspace.IsDir(s.Root) {
			return workspace.Normalize(s.Root), nil
		}
		return "", codes.New(codes.Usage, "没有可用的工作区，请选择本地文件夹")
	}
	normalized := workspace.Normalize(trimmed)
	if normalized == "" || normalized == "." || !workspace.IsDir(normalized) {
		return "", codes.New(codes.Usage, "工作区不存在或不是目录："+normalized)
	}
	return normalized, nil
}

// CreateHarnessSession 是 POST /harness/sessions 的等价入口。
func (s *Service) CreateHarnessSession(workspacePath string) (HarnessSessionPayload, error) {
	path, err := s.resolveHarnessWorkspace(workspacePath)
	if err != nil {
		return HarnessSessionPayload{}, err
	}
	if _, err := harness.AddWorkspaceRegistry(path, ""); err != nil {
		return HarnessSessionPayload{}, codes.Newf(codes.Internal, "保存 Harness 工作区失败", map[string]any{"reason": err.Error()})
	}
	session, createErr := harness.Create(path)
	if createErr != nil {
		return HarnessSessionPayload{}, codes.Newf(codes.Internal, "创建 Harness 会话失败", map[string]any{"reason": createErr.Error()})
	}
	return HarnessSessionPayload{OK: true, Session: harnessDetail(session)}, nil
}

// HarnessSessionMessages 是 GET /harness/sessions/messages 的等价入口。
func (s *Service) HarnessSessionMessages(id string) (HarnessSessionPayload, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return HarnessSessionPayload{}, codes.New(codes.Usage, "id 不能为空")
	}
	session, err := harness.Load(id)
	if err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			return HarnessSessionPayload{}, harnessSessionNotFound
		}
		return HarnessSessionPayload{}, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()})
	}
	return HarnessSessionPayload{OK: true, Session: harnessDetail(session)}, nil
}

// AppendHarnessMessage 是 POST /harness/sessions/messages 的等价入口。
// 只追加一条用户消息并落库，不调用模型、不生成助手回复。
func (s *Service) AppendHarnessMessage(id, text string) (HarnessSessionPayload, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return HarnessSessionPayload{}, codes.New(codes.Usage, "id 不能为空")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return HarnessSessionPayload{}, codes.New(codes.Usage, "text 不能为空")
	}
	session, _, err := harness.AppendUserMessage(id, text)
	if err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			return HarnessSessionPayload{}, harnessSessionNotFound
		}
		return HarnessSessionPayload{}, codes.Newf(codes.Internal, "保存 Harness 会话失败", map[string]any{"reason": err.Error()})
	}
	return HarnessSessionPayload{OK: true, Session: harnessDetail(session)}, nil
}

// writeHarnessError 把会话不存在翻成 404（其余按错误码映射）。
func writeHarnessError(w http.ResponseWriter, err error) {
	if errors.Is(err, harnessSessionNotFound) {
		writeErrorStatus(w, http.StatusNotFound, codes.Usage, "会话不存在", nil)
		return
	}
	writeCodedError(w, err)
}

func (s *Server) handleHarnessSessions(w http.ResponseWriter, r *http.Request, u *url.URL) {
	switch r.Method {
	case http.MethodGet:
		payload, err := s.HarnessSessions()
		if err != nil {
			writeHarnessError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPost:
		body, ok := readJSONBody(r)
		if !ok {
			writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
			return
		}
		raw, _ := body["workspace"].(string)
		payload, err := s.CreateHarnessSession(raw)
		if err != nil {
			writeHarnessError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	default:
		writeError(w, codes.Usage, "不支持的方法", nil)
	}
}

func (s *Server) handleHarnessSessionMessages(w http.ResponseWriter, r *http.Request, u *url.URL) {
	switch r.Method {
	case http.MethodGet:
		payload, err := s.HarnessSessionMessages(u.Query().Get("id"))
		if err != nil {
			writeHarnessError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	case http.MethodPost:
		body, ok := readJSONBody(r)
		if !ok {
			writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
			return
		}
		id, _ := body["id"].(string)
		text, _ := body["text"].(string)
		payload, err := s.AppendHarnessMessage(id, text)
		if err != nil {
			writeHarnessError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	default:
		writeError(w, codes.Usage, "不支持的方法", nil)
	}
}
