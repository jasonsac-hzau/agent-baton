package server

import (
	"errors"
	"net/http"
	"net/url"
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

// HarnessSessions 是 GET /harness/sessions 的等价入口。
func (s *Service) HarnessSessions() (HarnessSessionsPayload, error) {
	registry := workspace.LoadRegistry()
	all, err := harness.List()
	if err != nil {
		return HarnessSessionsPayload{}, codes.Newf(codes.Internal, "读取 Harness 会话失败", map[string]any{"reason": err.Error()})
	}
	byWorkspace := make(map[string][]HarnessSessionSummary, len(registry.Items))
	for index := range all {
		summary := harnessSummary(&all[index])
		key := workspace.Key(summary.Workspace)
		byWorkspace[key] = append(byWorkspace[key], summary)
	}
	groups := make([]HarnessWorkspaceGroup, 0, len(registry.Items))
	for _, record := range registry.Items {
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

// resolveHarnessWorkspace 解析新建会话的工作区：空串取注册表 active，再退到进程启动目录；
// 显式传入时要求已纳管且目录存在。
func (s *Service) resolveHarnessWorkspace(raw string) (string, error) {
	registry := workspace.LoadRegistry()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if registry.ActivePath != nil && workspace.IsDir(*registry.ActivePath) {
			return workspace.Normalize(*registry.ActivePath), nil
		}
		if s.Root != "" && workspace.IsDir(s.Root) {
			return workspace.Normalize(s.Root), nil
		}
		return "", codes.New(codes.Usage, "没有可用的工作区")
	}
	normalized := workspace.Normalize(trimmed)
	record := workspace.FindRecord(registry, normalized)
	if record == nil {
		return "", codes.New(codes.Usage, "该工作区未纳管，请先添加")
	}
	if !workspace.IsDir(record.Path) {
		return "", codes.New(codes.Usage, "工作区不存在或不是目录："+record.Path)
	}
	return record.Path, nil
}

// CreateHarnessSession 是 POST /harness/sessions 的等价入口。
func (s *Service) CreateHarnessSession(workspacePath string) (HarnessSessionPayload, error) {
	path, err := s.resolveHarnessWorkspace(workspacePath)
	if err != nil {
		return HarnessSessionPayload{}, err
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
