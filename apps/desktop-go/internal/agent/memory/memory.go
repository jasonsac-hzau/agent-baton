// Package memory 实现 Harness 长期记忆的加载、模型选择与按需召回。
//
// 存储：~/.baton/memory/*.md（用户级）与 <workspace>/.baton/memory/*.md（工作区级）。
// 每条记忆为带 frontmatter 的 Markdown（id/name/description/type/pinned/updatedAt）。
// 注意：仓库约定属于工作区 AGENTS.md（L1），不应写入记忆 pin；装配时会做去重。
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"baton/internal/agent/provider"
	"baton/internal/agent/tool"
)

// Entry 是一条记忆。
type Entry struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Type          string   `json:"type"`
	Pinned        bool     `json:"pinned"`
	Status        string   `json:"status,omitempty"` // active | candidate | archived
	UpdatedAt     string   `json:"updatedAt"`
	CreatedAt     string   `json:"createdAt,omitempty"`
	Source        string   `json:"source,omitempty"`
	SourceSession string   `json:"sourceSession,omitempty"`
	SourceTurn    string   `json:"sourceTurn,omitempty"`
	Confidence    float64  `json:"confidence,omitempty"`
	ExpiresAt     string   `json:"expiresAt,omitempty"`
	Supersedes    []string `json:"supersedes,omitempty"`
	Body          string   `json:"body"`
	Scope         string   `json:"scope"` // user | workspace
	Path          string   `json:"path,omitempty"`
}

// Parse 解析单条记忆 Markdown；fileName 不含扩展名，用作默认 id。
func Parse(raw, fileName, scope, path string) (Entry, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	meta := map[string]string{}
	body := normalized
	if strings.HasPrefix(normalized, "---\n") {
		rest := normalized[4:]
		end := strings.Index(rest, "\n---\n")
		if end < 0 {
			if strings.HasSuffix(rest, "\n---") {
				end = len(rest) - 4
				rest += "\n"
			} else {
				return Entry{}, fmt.Errorf("记忆 %s: frontmatter 未闭合", path)
			}
		}
		front := rest[:end]
		body = strings.TrimSpace(rest[end+len("\n---\n"):])
		for _, line := range strings.Split(front, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			colon := strings.Index(line, ":")
			if colon <= 0 {
				continue
			}
			key := strings.TrimSpace(line[:colon])
			value := strings.Trim(strings.TrimSpace(line[colon+1:]), `"'`)
			meta[key] = value
		}
	} else {
		body = strings.TrimSpace(normalized)
	}
	entry := Entry{
		ID:            strings.TrimSpace(meta["id"]),
		Name:          strings.TrimSpace(meta["name"]),
		Description:   strings.TrimSpace(meta["description"]),
		Type:          strings.TrimSpace(meta["type"]),
		Status:        strings.TrimSpace(meta["status"]),
		UpdatedAt:     strings.TrimSpace(meta["updatedAt"]),
		CreatedAt:     strings.TrimSpace(meta["createdAt"]),
		Source:        strings.TrimSpace(meta["source"]),
		SourceSession: strings.TrimSpace(meta["sourceSession"]),
		SourceTurn:    strings.TrimSpace(meta["sourceTurn"]),
		Body:          body,
		Scope:         scope,
		Path:          path,
	}
	if entry.Status == "" {
		entry.Status = "active"
	}
	if rawConfidence, ok := parseFloatString(meta["confidence"]); ok {
		entry.Confidence = rawConfidence
	}
	if raw := strings.TrimSpace(meta["expiresAt"]); raw != "" {
		entry.ExpiresAt = raw
	}
	if raw := strings.TrimSpace(meta["supersedes"]); raw != "" {
		for _, id := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				entry.Supersedes = append(entry.Supersedes, trimmed)
			}
		}
	}
	if entry.UpdatedAt == "" {
		entry.UpdatedAt = strings.TrimSpace(meta["updated"])
	}
	if entry.Type == "" {
		entry.Type = "reference"
	}
	if entry.ID == "" {
		entry.ID = fileName
	}
	if entry.Name == "" {
		entry.Name = entry.ID
	}
	if entry.Description == "" {
		for _, line := range strings.Split(entry.Body, "\n") {
			trimmed := strings.TrimSpace(strings.TrimLeft(line, "# "))
			if trimmed != "" {
				entry.Description = trimmed
				break
			}
		}
		if len([]rune(entry.Description)) > 140 {
			entry.Description = string([]rune(entry.Description)[:140]) + "…"
		}
	}
	switch strings.ToLower(strings.TrimSpace(meta["pinned"])) {
	case "true", "1", "yes", "y":
		entry.Pinned = true
	}
	if strings.TrimSpace(entry.Body) == "" && strings.TrimSpace(entry.Description) == "" {
		return Entry{}, fmt.Errorf("记忆 %s: 内容为空", path)
	}
	return entry, nil
}

// loadRawDir 读取某记忆目录下的全部条目；includeArchived=false 时跳过 archived/candidate（不参与注入/选择）。
func loadRawDir(root, scope string, includeArchived bool) ([]Entry, []string) {
	warnings := []string{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, warnings
	}
	out := make([]Entry, 0, len(entries))
	for _, item := range entries {
		if item.IsDir() || !strings.HasSuffix(strings.ToLower(item.Name()), ".md") {
			continue
		}
		// 索引文件由系统维护，不当做记忆条目加载
		if strings.EqualFold(item.Name(), "MEMORY.md") {
			continue
		}
		path := filepath.Join(root, item.Name())
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			warnings = append(warnings, fmt.Sprintf("读取记忆失败 %s: %v", path, readErr))
			continue
		}
		fileName := strings.TrimSuffix(item.Name(), filepath.Ext(item.Name()))
		entry, parseErr := Parse(string(raw), fileName, scope, path)
		if parseErr != nil {
			warnings = append(warnings, parseErr.Error())
			continue
		}
		if !includeArchived && entry.Status != "active" {
			continue
		}
		out = append(out, entry)
	}
	return out, warnings
}

func loadDir(root, scope string, out map[string]Entry, warnings *[]string) {
	entries, dirWarnings := loadRawDir(root, scope, false)
	*warnings = append(*warnings, dirWarnings...)
	for _, entry := range entries {
		out[strings.ToLower(entry.ID)] = entry // workspace 后加载，覆盖同名 user 记忆
	}
}

// Load 加载用户级与工作区级记忆；按 pinned、name 排序。
func Load(workspace string) ([]Entry, []string) {
	warnings := []string{}
	byID := map[string]Entry{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		loadDir(filepath.Join(home, ".baton", "memory"), "user", byID, &warnings)
	}
	if strings.TrimSpace(workspace) != "" {
		loadDir(filepath.Join(workspace, ".baton", "memory"), "workspace", byID, &warnings)
	}
	out := make([]Entry, 0, len(byID))
	for _, entry := range byID {
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, warnings
}

// Recall 按关键词/类型过滤记忆（供 memory_recall 工具与测试使用）。
func Recall(entries []Entry, query, typ string, limit int) []Entry {
	query = strings.ToLower(strings.TrimSpace(query))
	typ = strings.ToLower(strings.TrimSpace(typ))
	if limit <= 0 {
		limit = 5
	}
	out := make([]Entry, 0, limit)
	for _, entry := range entries {
		if typ != "" && strings.ToLower(entry.Type) != typ {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(entry.ID + "\n" + entry.Name + "\n" + entry.Description + "\n" + entry.Body)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out = append(out, entry)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// RegisterRecallTool 注册 memory_recall 工具。
func RegisterRecallTool(reg *tool.Registry) error {
	if _, exists := reg.Get("memory_recall"); exists {
		return nil
	}
	parameters := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{"type": "string", "description": "关键词（匹配名称/描述/正文，不区分大小写）"},
			"type":  map[string]any{"type": "string", "description": "可选：按记忆类型过滤（user/feedback/project/reference 等）"},
			"limit": map[string]any{"type": "integer", "description": "最多返回条数 1–20，默认 5", "minimum": 1, "maximum": 20},
		},
		"additionalProperties": false,
	}
	return reg.Register(tool.Tool{
		Name:        "memory_recall",
		Description: "按关键词或类型检索长期记忆正文（上下文只注入相关摘要；需要细节时调用）。",
		Parameters:  parameters,
		ReadOnly:    true, ConcurrencySafe: true,
		Handler: func(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
			query, _ := args["query"].(string)
			typ, _ := args["type"].(string)
			limit := 5
			if value, ok := args["limit"]; ok {
				if num, ok := value.(float64); ok {
					limit = int(num)
				}
			}
			entries, _ := Load(env.Workspace)
			hits := Recall(entries, query, typ, limit)
			var b strings.Builder
			out := make([]map[string]any, 0, len(hits))
			for _, entry := range hits {
				fmt.Fprintf(&b, "- [%s] %s (%s)\n  %s\n", entry.ID, entry.Name, entry.Type, entry.Body)
				out = append(out, map[string]any{
					"id": entry.ID, "name": entry.Name, "description": entry.Description,
					"type": entry.Type, "pinned": entry.Pinned, "body": entry.Body,
				})
			}
			render := strings.TrimRight(b.String(), "\n")
			if render == "" {
				render = "没有匹配的记忆"
			}
			return tool.Result{
				OK: true, Data: map[string]any{"entries": out},
				Render: render, Target: "memory", Summary: fmt.Sprintf("%d 条记忆", len(hits)),
			}
		},
	})
}

// ---------------------------------------------------------------------------
// 模型 selector（仅在候选数超过阈值时由上下文装配调用）
// ---------------------------------------------------------------------------

// Candidate 是交给 selector 的元数据（不含正文）。
type Candidate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	UpdatedAt   string `json:"updatedAt"`
}

// SelectRequest 是 selector 输入。
type SelectRequest struct {
	Workspace  string
	Query      string
	Recent     []string
	Candidates []Candidate
	MaxSelect  int
}

// Selector 选择最多 MaxSelect 条记忆 id（允许返回空）。
type Selector interface {
	Select(ctx context.Context, req SelectRequest) ([]string, error)
}

// SelectorFunc 适配函数。
type SelectorFunc func(ctx context.Context, req SelectRequest) ([]string, error)

// Select 实现 Selector。
func (f SelectorFunc) Select(ctx context.Context, req SelectRequest) ([]string, error) {
	return f(ctx, req)
}

// ModelSelector 用小模型调用选择相关记忆 id（只发送元数据）。
type ModelSelector struct {
	Provider provider.Provider
	Model    string
	Timeout  time.Duration
}

const selectorSystemPrompt = `你负责从候选记忆元数据中挑选与当前用户请求相关的条目。
只返回一个 JSON 字符串数组（元素为候选的 id），最多 N 条；没有相关条目时返回 []。
不要选择与当前请求无关、或已被工作区指令/当前对话覆盖的条目。不要输出解释。`

// Select 实现 Selector。
func (m *ModelSelector) Select(ctx context.Context, req SelectRequest) ([]string, error) {
	if m.Provider == nil {
		return nil, fmt.Errorf("selector provider is nil")
	}
	maxSelect := req.MaxSelect
	if maxSelect <= 0 || maxSelect > 5 {
		maxSelect = 5
	}
	var b strings.Builder
	b.WriteString("当前用户请求：\n" + strings.TrimSpace(req.Query) + "\n\n")
	if len(req.Recent) > 0 {
		b.WriteString("最近对话：\n")
		for _, line := range req.Recent {
			trimmed := strings.TrimSpace(line)
			if len([]rune(trimmed)) > 300 {
				trimmed = string([]rune(trimmed)[:300]) + "…"
			}
			b.WriteString("- " + trimmed + "\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("候选记忆（id | 名称 | 类型 | 描述 | 更新时间）：\n")
	for _, candidate := range req.Candidates {
		fmt.Fprintf(&b, "- %s | %s | %s | %s | %s\n", candidate.ID, candidate.Name, candidate.Type, candidate.Description, candidate.UpdatedAt)
	}
	fmt.Fprintf(&b, "\n最多选择 %d 条，只输出 JSON 数组。", maxSelect)

	runCtx := ctx
	var cancel context.CancelFunc
	if m.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, m.Timeout)
		defer cancel()
	}
	resp, err := m.Provider.Stream(runCtx, provider.Request{
		Model: m.Model, System: selectorSystemPrompt,
		Messages:        []provider.Message{{Role: provider.RoleUser, Content: b.String()}},
		MaxOutputTokens: 300,
	}, nil)
	if err != nil {
		return nil, err
	}
	ids, err := parseSelectedIDs(resp.Content)
	if err != nil {
		return nil, err
	}
	// 只保留候选中的 id、去重、限制数量
	valid := map[string]string{}
	for _, candidate := range req.Candidates {
		valid[strings.ToLower(candidate.ID)] = candidate.ID
	}
	seen := map[string]bool{}
	out := make([]string, 0, maxSelect)
	for _, id := range ids {
		canonical, ok := valid[strings.ToLower(strings.TrimSpace(id))]
		if !ok || seen[strings.ToLower(canonical)] {
			continue
		}
		seen[strings.ToLower(canonical)] = true
		out = append(out, canonical)
		if len(out) >= maxSelect {
			break
		}
	}
	return out, nil
}

var jsonArrayRe = regexp.MustCompile(`(?s)\[[^\]]*\]`)

func parseSelectedIDs(content string) ([]string, error) {
	match := jsonArrayRe.FindString(content)
	if match == "" {
		return nil, fmt.Errorf("selector 输出不是 JSON 数组")
	}
	var ids []string
	if err := json.Unmarshal([]byte(match), &ids); err != nil {
		return nil, fmt.Errorf("selector 输出解析失败: %w", err)
	}
	return ids, nil
}
