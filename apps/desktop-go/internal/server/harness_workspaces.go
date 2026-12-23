package server

import (
	"net/http"
	"net/url"
	"strings"

	"baton/internal/harness"
	"baton/internal/shared/codes"
	"baton/internal/workspace"
)

// HarnessWorkspaceItem 是 Baton Harness 工作区列表项（与外部工作区注册表无关）。
type HarnessWorkspaceItem struct {
	Path         string `json:"path"`
	Alias        string `json:"alias"`
	AddedAt      string `json:"addedAt"`
	LastOpenedAt string `json:"lastOpenedAt"`
	Exists       bool   `json:"exists"`
}

type HarnessWorkspacesPayload struct {
	OK     bool                   `json:"ok"`
	Active *string                `json:"active"`
	Items  []HarnessWorkspaceItem `json:"items"`
}

type HarnessWorkspacePickPayload struct {
	OK   bool   `json:"ok"`
	Path string `json:"path"`
}

func (s *Service) harnessWorkspacesPayload() HarnessWorkspacesPayload {
	registry := harness.LoadWorkspaceRegistry()
	sessions, _ := harness.List()
	records := mergeHarnessWorkspaceRecords(harness.ListWorkspaceRecords(), sessions)
	items := make([]HarnessWorkspaceItem, 0, len(records))
	for _, record := range records {
		alias := record.Alias
		if alias == "" {
			alias = workspace.Name(record.Path)
		}
		items = append(items, HarnessWorkspaceItem{
			Path: record.Path, Alias: alias, AddedAt: record.AddedAt, LastOpenedAt: record.LastOpenedAt,
			Exists: workspace.IsDir(record.Path),
		})
	}
	return HarnessWorkspacesPayload{OK: true, Active: registry.ActivePath, Items: items}
}

// HarnessWorkspaces 是 GET /harness/workspaces 的等价入口。
func (s *Service) HarnessWorkspaces() HarnessWorkspacesPayload {
	return s.harnessWorkspacesPayload()
}

// AddHarnessWorkspace 直接登记任意本地目录为 Baton Harness 工作区（不写外部注册表）。
func (s *Service) AddHarnessWorkspace(path, alias string) (HarnessWorkspacesPayload, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return HarnessWorkspacesPayload{}, codes.New(codes.Usage, "path 不能为空")
	}
	normalized := workspace.Normalize(trimmed)
	if !workspace.IsDir(normalized) {
		return HarnessWorkspacesPayload{}, codes.New(codes.Usage, "目录不存在："+normalized)
	}
	if _, err := harness.AddWorkspaceRegistry(normalized, alias); err != nil {
		return HarnessWorkspacesPayload{}, codes.Newf(codes.Internal, "保存 Harness 工作区失败", map[string]any{"reason": err.Error()})
	}
	return s.harnessWorkspacesPayload(), nil
}

// PickHarnessWorkspace 调用桌面壳注入的原生目录选择器，只返回规范化路径（不落盘）。
func (s *Service) PickHarnessWorkspace() (HarnessWorkspacePickPayload, error) {
	if s.WorkspacePicker == nil {
		return HarnessWorkspacePickPayload{}, codes.New(codes.Usage, "当前环境不支持系统文件夹选择")
	}
	picked, err := s.WorkspacePicker()
	if err != nil {
		return HarnessWorkspacePickPayload{}, codes.Newf(codes.Internal, "打开文件夹选择器失败", map[string]any{"reason": err.Error()})
	}
	trimmed := strings.TrimSpace(picked)
	if trimmed == "" {
		return HarnessWorkspacePickPayload{OK: true, Path: ""}, nil
	}
	normalized := workspace.Normalize(trimmed)
	if !workspace.IsDir(normalized) {
		return HarnessWorkspacePickPayload{}, codes.New(codes.Usage, "选择的目录不存在："+normalized)
	}
	return HarnessWorkspacePickPayload{OK: true, Path: normalized}, nil
}

func (s *Server) handleHarnessWorkspaces(w http.ResponseWriter, r *http.Request, u *url.URL) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.HarnessWorkspaces())
	case http.MethodPost:
		body, ok := readJSONBody(r)
		if !ok {
			writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
			return
		}
		path, _ := body["path"].(string)
		alias, _ := body["alias"].(string)
		payload, err := s.AddHarnessWorkspace(path, alias)
		if err != nil {
			writeCodedError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	default:
		writeError(w, codes.Usage, "不支持的方法", nil)
	}
}

func (s *Server) handleHarnessWorkspacePick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, codes.Usage, "只支持 POST", nil)
		return
	}
	payload, err := s.PickHarnessWorkspace()
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
