package server

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"unicode"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
	"baton/internal/domain"
	"baton/internal/shared/codes"
	"baton/internal/workspace"
)

// 外部工作区与会话摘要（ADR-034 / API.md §2.20）。
//
// 工作区集合 = 注册表 items ∪ workspace.Discover() 候选；
// 会话摘要按 path + mtime + size 缓存，单工作区最多 50 条。

const (
	externalSessionLimit  = 50
	externalTitleMaxRunes = 36
)

// ExternalSessionSummary 是外部工作区页里的一条会话摘要。
type ExternalSessionSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

// ExternalWorkspaceGroup 是一个外部工作区及其会话摘要。
type ExternalWorkspaceGroup struct {
	Workspace  string                   `json:"workspace"`
	Alias      string                   `json:"alias"`
	Registered bool                     `json:"registered"`
	Active     bool                     `json:"active"`
	Sessions   []ExternalSessionSummary `json:"sessions"`
}

// ExternalWorkspacesPayload 是 GET /external/workspaces 的响应体。
type ExternalWorkspacesPayload struct {
	OK      bool                     `json:"ok"`
	Harness string                   `json:"harness"`
	Groups  []ExternalWorkspaceGroup `json:"groups"`
}

type summaryCacheEntry struct {
	title string
}

var (
	externalCacheMu sync.Mutex
	externalCache   = map[string]summaryCacheEntry{}
)

func resetExternalCache() {
	externalCacheMu.Lock()
	externalCache = map[string]summaryCacheEntry{}
	externalCacheMu.Unlock()
}

// cachedSessionTitle 按 path+mtime+size 缓存会话标题；回调返回空串时回退 fallback。
// 解析失败不抛错：会话摘要只是列表展示，个别坏文件不应让整页失败。
func cachedSessionTitle(key string, mtimeMS, sizeBytes int64, fallback string, resolve func() string) string {
	cacheKey := key + "|" + itoa64(mtimeMS) + "|" + itoa64(sizeBytes)
	externalCacheMu.Lock()
	entry, hit := externalCache[cacheKey]
	externalCacheMu.Unlock()
	if hit {
		if entry.title != "" {
			return entry.title
		}
		return fallback
	}
	title := resolve()
	if title == "" {
		title = fallback
	}
	externalCacheMu.Lock()
	if len(externalCache) > 512 {
		externalCache = map[string]summaryCacheEntry{}
	}
	externalCache[cacheKey] = summaryCacheEntry{title: title}
	externalCacheMu.Unlock()
	return title
}

func itoa64(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	buf := [24]byte{}
	index := len(buf)
	for value > 0 {
		index--
		buf[index] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		index--
		buf[index] = '-'
	}
	return string(buf[index:])
}

func shortenTitle(text string, max int) string {
	fields := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) })
	clean := strings.Join(fields, " ")
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= max {
		return clean
	}
	return string(runes[:max]) + "…"
}

// summarizeTitle 优先取首条 ask 的正文/摘要，其次首条 reply，最后回退 sessionId。
func summarizeTitle(events []domain.Event, fallback string) string {
	for _, event := range events {
		if event.Kind != domain.KindAsk {
			continue
		}
		text := strings.TrimSpace(event.Content)
		if text == "" {
			text = strings.TrimSpace(event.Summary)
		}
		if title := shortenTitle(text, externalTitleMaxRunes); title != "" {
			return title
		}
	}
	for _, event := range events {
		if event.Kind != domain.KindReply {
			continue
		}
		text := strings.TrimSpace(event.Content)
		if text == "" {
			text = strings.TrimSpace(event.Summary)
		}
		if title := shortenTitle(text, externalTitleMaxRunes); title != "" {
			return title
		}
	}
	return fallback
}

// externalSummaries 取某 harness 在某工作区下的会话摘要（按 mtime 倒序，最多 limit 条）。
func (s *Service) externalSummaries(agent, root string, limit int) []ExternalSessionSummary {
	out := make([]ExternalSessionSummary, 0, 8)
	switch agent {
	case agentWorkbuddy:
		for _, session := range workbuddy.ListSessions(root) {
			if len(out) >= limit {
				break
			}
			title := cachedSessionTitle(session.Path, session.MtimeMS, session.SizeBytes, session.SessionID, func() string {
				state, _, err := workbuddy.ReadSession(session.Path, workbuddy.Options{
					RootPath: root, Agent: agent, Session: session.SessionID,
				})
				if err != nil || state == nil {
					return ""
				}
				return summarizeTitle(workbuddy.FinalizeEvents(state, 0), "")
			})
			out = append(out, ExternalSessionSummary{
				ID: session.SessionID, Title: title, UpdatedAt: domain.ISOFromMS(session.MtimeMS),
			})
		}
	case agentDsh:
		for _, session := range dsh.ListSessions(root) {
			if len(out) >= limit {
				break
			}
			title := cachedSessionTitle(session.Path, session.MtimeMS, session.Size, session.SessionID, func() string {
				state, _, err := dsh.Parse(session, agent)
				if err != nil || state == nil {
					return ""
				}
				return summarizeTitle(dsh.Finalize(state, 0), "")
			})
			out = append(out, ExternalSessionSummary{
				ID: session.SessionID, Title: title, UpdatedAt: domain.ISOFromMS(session.MtimeMS),
			})
		}
	case agentDatalens:
		for _, session := range datalens.ListSessions(root) {
			if len(out) >= limit {
				break
			}
			fallback := session.Title
			if fallback == "" {
				fallback = session.SessionID
			}
			title := fallback
			if session.Title == "" {
				title = cachedSessionTitle(session.LogPath, session.MtimeMS, session.Size, fallback, func() string {
					state, _, err := datalens.Parse(session, agent)
					if err != nil || state == nil {
						return ""
					}
					return summarizeTitle(datalens.Finalize(state, 0), "")
				})
			}
			out = append(out, ExternalSessionSummary{
				ID: session.SessionID, Title: title, UpdatedAt: domain.ISOFromMS(session.MtimeMS),
			})
		}
	}
	return out
}

func isAgentName(value string) bool {
	return value == agentWorkbuddy || value == agentDsh || value == agentDatalens
}

type externalWorkspaceMeta struct {
	path       string
	alias      string
	registered bool
	active     bool
	hasTrace   bool
}

// ExternalWorkspaces 是 GET /external/workspaces 的等价入口。
func (s *Service) ExternalWorkspaces(harnessName, workspaceFilter string) (ExternalWorkspacesPayload, error) {
	if !isAgentName(harnessName) {
		if harnessName == "" {
			return ExternalWorkspacesPayload{}, codes.New(codes.Usage, "harness 不能为空")
		}
		return ExternalWorkspacesPayload{}, codes.New(codes.Usage, "不支持的 harness："+harnessName)
	}

	registry := workspace.LoadRegistry()
	discovered := workspace.Discover(false)

	entries := make([]*externalWorkspaceMeta, 0, len(registry.Items)+len(discovered))
	seen := make(map[string]bool, len(registry.Items)+len(discovered))
	activeKey := ""
	if registry.ActivePath != nil {
		activeKey = workspace.Key(*registry.ActivePath)
	}
	for _, record := range registry.Items {
		key := workspace.Key(record.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		alias := record.Alias
		if alias == "" {
			alias = workspace.Name(record.Path)
		}
		entries = append(entries, &externalWorkspaceMeta{
			path: record.Path, alias: alias, registered: true, active: activeKey != "" && key == activeKey,
		})
	}
	for _, item := range discovered {
		key := workspace.Key(item.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		entries = append(entries, &externalWorkspaceMeta{path: item.Path, alias: item.Name})
	}
	traceKeys := make(map[string]bool, len(discovered))
	for _, item := range discovered {
		for _, trace := range item.Traces {
			if trace.Tool == harnessName {
				traceKeys[workspace.Key(item.Path)] = true
				break
			}
		}
	}
	for _, meta := range entries {
		if traceKeys[workspace.Key(meta.path)] {
			meta.hasTrace = true
		}
	}

	filterKey := ""
	if trimmed := strings.TrimSpace(workspaceFilter); trimmed != "" {
		filterKey = workspace.Key(trimmed)
	}

	groups := make([]ExternalWorkspaceGroup, 0, len(entries))
	for _, meta := range entries {
		key := workspace.Key(meta.path)
		if filterKey != "" && key != filterKey {
			continue
		}
		sessions := s.externalSummaries(harnessName, meta.path, externalSessionLimit)
		if len(sessions) == 0 && !meta.hasTrace {
			continue
		}
		if sessions == nil {
			sessions = []ExternalSessionSummary{}
		}
		groups = append(groups, ExternalWorkspaceGroup{
			Workspace:  meta.path,
			Alias:      meta.alias,
			Registered: meta.registered,
			Active:     meta.active,
			Sessions:   sessions,
		})
	}
	return ExternalWorkspacesPayload{OK: true, Harness: harnessName, Groups: groups}, nil
}

func (s *Server) handleExternalWorkspaces(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	payload, err := s.ExternalWorkspaces(u.Query().Get("harness"), u.Query().Get("workspace"))
	if err != nil {
		writeCodedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
