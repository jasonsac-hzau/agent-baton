package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
	"baton/internal/agent/tool"
)

// Proposal 是提取器提出的一条记忆候选。
type Proposal struct {
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	Body        string  `json:"body"`
	Type        string  `json:"type,omitempty"`
	Pinned      bool    `json:"pinned,omitempty"`
	Confidence  float64 `json:"confidence,omitempty"`
	Source      string  `json:"source,omitempty"`
}

// Extractor 是可选的模型提取器（hybrid 模式下规则未命中时调用）。
type Extractor interface {
	Extract(ctx context.Context, userText, assistantText string) ([]Proposal, error)
}

var (
	rememberZhRe     = regexp.MustCompile(`^(?:请|帮我)?记住[：:，,\s]*(.+)$`)
	rememberEnRe     = regexp.MustCompile(`(?i)^(?:please\s+)?remember(?:\s+that)?[：:,\s]+(.+)$`)
	persistZhRe      = regexp.MustCompile(`^(?:以后|今后|之后|从今以后|往后|下次)(?:都|请|要)?(.+)$`)
	preferenceZhRe   = regexp.MustCompile(`^(?:我(?:更|比较)?偏好|我的偏好是|我习惯|我的习惯是)(.+)$`)
	englishPersistRe = regexp.MustCompile(`(?i)^(?:always|never|from now on|in the future)\b(.+)$`)
	englishPrefRe    = regexp.MustCompile(`(?i)^i\s+(?:usually\s+|generally\s+|really\s+)?prefer\s+(.+)$`)
	transientRe      = regexp.MustCompile(`(?i)(这次|这一次|本次|暂时|临时|先这样|just this once|for now|temporarily)`)
	negativeRe       = regexp.MustCompile(`(?i)(不要|别再|禁止|请勿|不许|never|don't|do not|avoid)`)
	projectRe        = regexp.MustCompile(`(?i)(这个项目|本项目|项目里|项目|仓库|repo|workspace|project)`)
	cueBroadRe       = regexp.MustCompile(`(?i)(记住|remember|以后|今后|之后|从今以后|偏好|习惯|prefer|always|never|from now on|in the future|以后都|下不为例)`)
)

// splitSentences 按中英文句末/换行切分用户文本；保留句末标点便于判断问句。
func splitSentences(text string) []string {
	runes := []rune(strings.ReplaceAll(text, "\r\n", "\n"))
	out := make([]string, 0, 4)
	var cur strings.Builder
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for index, r := range runes {
		cur.WriteRune(r)
		switch r {
		case '\n', '。', '！', '!', '？', '?', '；', ';':
			flush()
		case '.':
			// 英文句号：后面是空白/结尾才切，避开 v1.2、./... 等
			nextIsBoundary := index+1 >= len(runes) || runes[index+1] == ' ' || runes[index+1] == '\n' || runes[index+1] == '\t' || runes[index+1] == '"'
			if nextIsBoundary {
				flush()
			}
		}
	}
	flush()
	return out
}

func trimSentenceEnd(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), ".。!！;；"))
}

// ruleProposalForSentence 判断单句是否命中规则型记忆提示；命中返回候选。
func ruleProposalForSentence(raw string) (Proposal, bool, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Proposal{}, false, ""
	}
	if strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "？") {
		return Proposal{}, false, ""
	}
	if transientRe.MatchString(trimmed) {
		return Proposal{}, false, ""
	}
	content := ""
	typ := "user"
	switch {
	case rememberZhRe.MatchString(trimmed):
		match := rememberZhRe.FindStringSubmatch(trimmed)
		content = match[1]
	case rememberEnRe.MatchString(trimmed):
		match := rememberEnRe.FindStringSubmatch(trimmed)
		content = match[1]
	case persistZhRe.MatchString(trimmed):
		content = trimmed // 保留“以后…”完整语义
		if projectRe.MatchString(content) {
			typ = "project"
		}
	case preferenceZhRe.MatchString(trimmed):
		content = trimmed
		if projectRe.MatchString(content) {
			typ = "project"
		}
	case englishPersistRe.MatchString(trimmed):
		content = trimmed
		if negativeRe.MatchString(trimmed) {
			typ = "feedback"
		}
	case englishPrefRe.MatchString(trimmed):
		content = trimmed
	default:
		return Proposal{}, false, ""
	}
	content = trimSentenceEnd(content)
	if negativeRe.MatchString(content) && typ == "user" && projectRe.MatchString(content) == false {
		typ = "feedback"
	}
	if typ != "feedback" && typ != "project" && projectRe.MatchString(content) && !strings.Contains(content, "回答") {
		typ = "project"
	}
	if ContainsSecret(content) {
		return Proposal{}, false, "疑似包含密钥/凭据，已跳过提取"
	}
	runes := []rune(content)
	if len(runes) < 4 || len(runes) > 300 {
		return Proposal{}, false, ""
	}
	proposal := Proposal{
		Name:        truncateRunes(strings.Join(strings.Fields(content), " "), 28),
		Description: truncateRunes(strings.Join(strings.Fields(content), " "), 140),
		Body:        content,
		Type:        typ,
		Pinned:      true, // 明确长期提示（记住/以后/偏好/always/never）视为长期偏好或约束
		Confidence:  0.9,
		Source:      "rule",
	}
	return proposal, true, ""
}

// RuleExtractWithWarnings 用确定性规则从用户消息提取记忆候选（最多 3 条）。
func RuleExtractWithWarnings(userText string) ([]Proposal, []string) {
	proposals := make([]Proposal, 0, 2)
	warnings := []string{}
	seen := map[string]bool{}
	for _, sentence := range splitSentences(userText) {
		if len(proposals) >= 3 {
			break
		}
		proposal, ok, warning := ruleProposalForSentence(sentence)
		if warning != "" && !ok {
			warnings = append(warnings, warning)
			continue
		}
		if !ok {
			continue
		}
		key := normalizeMemoryContent(proposal.Body)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		proposals = append(proposals, proposal)
	}
	return proposals, warnings
}

// RuleExtract 是 RuleExtractWithWarnings 的简化入口。
func RuleExtract(userText string) []Proposal {
	proposals, _ := RuleExtractWithWarnings(userText)
	return proposals
}

// MatchExtractionCue 判断用户消息是否含有“值得提取记忆”的触发词（用于避免每轮都做提取/dream）。
func MatchExtractionCue(userText string) bool {
	if cueBroadRe.MatchString(userText) {
		return true
	}
	for _, sentence := range splitSentences(userText) {
		if _, ok, _ := ruleProposalForSentence(sentence); ok {
			return true
		}
	}
	return false
}

// LLMExtractor 用模型补充提取规则未覆盖的长期偏好/纠正（严格 JSON、最多 3 条）。
type LLMExtractor struct {
	Provider   provider.Provider
	ProviderID string
	Model      string
	Timeout    time.Duration
}

const extractSystemPrompt = `你负责从一轮对话中提取值得长期记住的用户偏好、硬约束或项目事实。
只输出 JSON，不要解释。格式：
{"memories":[{"name":"短标题","description":"一句话描述","content":"要记住的内容","type":"user|feedback|project|reference","pinned":false,"confidence":0.0}]}
规则：
- 只提取用户明确表达的长期偏好/纠正/硬约束/非仓库可记录的项目事实；不要提取一次性任务要求、闲聊、模型自己推测的内容。
- 最多 3 条；没有值得记住的内容输出 {"memories":[]}。
- 不要保存密钥、密码、令牌等敏感信息；不要重复工作区 AGENTS.md 里的通用约定。
- 除非用户明确要求始终/永远遵守，pinned 设为 false；confidence 为 0-1。`

// Extract 实现 Extractor。
func (e *LLMExtractor) Extract(ctx context.Context, userText, assistantText string) ([]Proposal, error) {
	if e == nil || e.Provider == nil {
		return nil, errors.New("llm extractor provider is not configured")
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if len([]rune(assistantText)) > 1200 {
		assistantText = string([]rune(assistantText)[:1200]) + "…"
	}
	userContent := "用户消息：\n" + userText + "\n\n助手回复（仅供参考，不要从中提取用户偏好）：\n" + assistantText
	resp, err := e.Provider.Stream(runCtx, provider.Request{
		Provider: e.ProviderID, Model: e.Model, System: extractSystemPrompt,
		Messages:        []provider.Message{{Role: provider.RoleUser, Content: userContent}},
		MaxOutputTokens: 500,
	}, nil)
	if err != nil {
		return nil, err
	}
	payload := strings.TrimSpace(resp.Content)
	if left := strings.Index(payload, "{"); left >= 0 {
		if right := strings.LastIndex(payload, "}"); right > left {
			payload = payload[left : right+1]
		}
	}
	var parsed struct {
		Memories []struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Content     string  `json:"content"`
			Type        string  `json:"type"`
			Pinned      bool    `json:"pinned"`
			Confidence  float64 `json:"confidence"`
		} `json:"memories"`
	}
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		return nil, fmt.Errorf("解析模型提取结果失败: %w", err)
	}
	out := make([]Proposal, 0, 3)
	for _, item := range parsed.Memories {
		content := trimSentenceEnd(item.Content)
		if len([]rune(content)) < 4 || len([]rune(content)) > 300 || ContainsSecret(content) {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(item.Type))
		switch typ {
		case "user", "feedback", "project", "reference":
		default:
			typ = "user"
		}
		confidence := item.Confidence
		if confidence <= 0 {
			confidence = 0.8
		}
		if confidence < 0.7 {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = truncateRunes(strings.Join(strings.Fields(content), " "), 28)
		}
		description := strings.TrimSpace(item.Description)
		if description == "" {
			description = truncateRunes(strings.Join(strings.Fields(content), " "), 140)
		}
		out = append(out, Proposal{
			Name: name, Description: description, Body: content, Type: typ,
			Pinned: item.Pinned, Confidence: confidence, Source: "model",
		})
		if len(out) >= 3 {
			break
		}
	}
	return out, nil
}

// TurnInput 是一轮对话的用户输入/助手回复。
type TurnInput struct {
	SessionID     string
	TurnID        string
	UserText      string
	AssistantText string
}

// TurnOptions 是 turn 后提取/自动 dream 配置。
type TurnOptions struct {
	Mode          string // rules | hybrid（off 由调用方跳过）
	Extractor     Extractor
	Now           time.Time
	DreamInterval time.Duration
	DreamOptions  DreamOptions
}

// TurnResult 是 ProcessTurn 的结果。
type TurnResult struct {
	Proposals []Proposal   `json:"proposals,omitempty"`
	Saved     []SaveResult `json:"saved,omitempty"`
	Skipped   []SaveResult `json:"skipped,omitempty"`
	Dream     DreamReport  `json:"dream,omitempty"`
	DreamRan  bool         `json:"dreamRan,omitempty"`
	Warnings  []string     `json:"warnings,omitempty"`
}

// ProcessTurn 在 turn 完成后提取记忆（规则 + 可选模型）并更新索引；按间隔触发自动 dream。
func ProcessTurn(ctx context.Context, workspace string, input TurnInput, opts TurnOptions) TurnResult {
	result := TurnResult{}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "rules"
	}
	if mode == "off" || strings.TrimSpace(input.UserText) == "" {
		return result
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	proposals, warnings := RuleExtractWithWarnings(input.UserText)
	result.Warnings = append(result.Warnings, warnings...)
	if len(proposals) == 0 && mode == "hybrid" && opts.Extractor != nil {
		modelProposals, err := opts.Extractor.Extract(ctx, input.UserText, input.AssistantText)
		if err != nil {
			result.Warnings = append(result.Warnings, "模型记忆提取失败: "+err.Error())
		} else {
			for _, proposal := range modelProposals {
				if ContainsSecret(proposal.Body) {
					result.Warnings = append(result.Warnings, "模型提取结果疑似包含密钥，已跳过")
					continue
				}
				if proposal.Source == "" {
					proposal.Source = "model"
				}
				proposals = append(proposals, proposal)
				if len(proposals) >= 3 {
					break
				}
			}
		}
	}
	result.Proposals = proposals
	for _, proposal := range proposals {
		scope := "user"
		if proposal.Type == "project" && strings.TrimSpace(workspace) != "" {
			scope = "workspace"
		}
		entry := Entry{
			Name: proposal.Name, Description: proposal.Description, Body: proposal.Body,
			Type: proposal.Type, Pinned: proposal.Pinned, Source: proposal.Source,
			SourceSession: input.SessionID, SourceTurn: input.TurnID, Confidence: proposal.Confidence,
		}
		saved, err := SaveEntry(workspace, scope, entry, now)
		if err != nil {
			if errors.Is(err, ErrMemorySecret) {
				result.Warnings = append(result.Warnings, "记忆提取结果疑似包含密钥，已跳过")
				continue
			}
			result.Warnings = append(result.Warnings, "保存记忆失败: "+err.Error())
			continue
		}
		switch saved.Action {
		case "added", "updated":
			result.Saved = append(result.Saved, saved)
		default:
			result.Skipped = append(result.Skipped, saved)
		}
	}
	if opts.DreamInterval > 0 {
		dreamOpts := opts.DreamOptions
		dreamOpts.Now = now
		report, ran := MaybeDream(workspace, now, opts.DreamInterval, dreamOpts)
		result.Dream = report
		result.DreamRan = ran
	}
	return result
}

// RegisterSaveTool 注册 memory_save 工具（模型显式保存记忆，写入前走策略/审批）。
func RegisterSaveTool(reg *tool.Registry) error {
	if _, exists := reg.Get("memory_save"); exists {
		return nil
	}
	parameters := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"content":     map[string]any{"type": "string", "description": "要记住的内容（简短完整的一句话；不要包含密钥/密码）"},
			"name":        map[string]any{"type": "string", "description": "可选标题（默认取内容前 28 字）"},
			"description": map[string]any{"type": "string", "description": "可选一句话描述"},
			"type":        map[string]any{"type": "string", "description": "类型：user/feedback/project/reference", "enum": []any{"user", "feedback", "project", "reference"}},
			"pinned":      map[string]any{"type": "boolean", "description": "是否始终注入（仅长期偏好/硬约束；用户明确要求时设为 true）"},
			"scope":       map[string]any{"type": "string", "description": "作用域：user（跨项目用户偏好）或 workspace（当前项目本机事实）", "enum": []any{"user", "workspace"}},
		},
		"required":             []any{"content"},
		"additionalProperties": false,
	}
	return reg.Register(tool.Tool{
		Name:        "memory_save",
		Description: "保存一条长期记忆（用户偏好、纠正或项目本机事实）。仅当用户明确要求记住或确认某条长期偏好时调用；不要保存密钥、临时任务要求或已在 AGENTS.md 中的通用约定。",
		Parameters:  parameters,
		ReadOnly:    false, ConcurrencySafe: false, Timeout: 10 * time.Second,
		Handler: func(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
			content, _ := tool.ArgString(args, "content")
			name, _ := tool.ArgString(args, "name")
			description, _ := tool.ArgString(args, "description")
			typ, _ := tool.ArgString(args, "type")
			scope, _ := tool.ArgString(args, "scope")
			pinned, _ := tool.ArgBool(args, "pinned")
			if strings.TrimSpace(content) == "" {
				return tool.Result{OK: false, Error: &tool.Error{Code: "invalid_args", Message: "content 不能为空"}}
			}
			if typ == "" {
				typ = "user"
			}
			if scope == "" {
				if typ == "project" && strings.TrimSpace(env.Workspace) != "" {
					scope = "workspace"
				} else {
					scope = "user"
				}
			}
			entry := Entry{
				Name: name, Description: description, Body: content, Type: typ, Pinned: pinned,
				Source: "tool", SourceSession: env.SessionID, SourceTurn: env.TurnID, Confidence: 1,
			}
			saved, err := SaveEntry(env.Workspace, scope, entry, time.Now())
			if err != nil {
				code := "memory_save_failed"
				hint := ""
				if errors.Is(err, ErrMemorySecret) {
					code = "memory_rejected"
					hint = "不要把密钥、密码或令牌存入记忆"
				} else if errors.Is(err, ErrMemoryFull) {
					code = "memory_full"
					hint = "可运行 dream 整理旧记忆/归档低优先级条目"
				}
				return tool.Result{OK: false, Error: &tool.Error{Code: code, Message: err.Error(), Hint: hint}}
			}
			if (saved.Action == "added" || saved.Action == "updated") && env.Emit != nil {
				env.Emit(event.MemorySaved, map[string]any{
					"id": saved.Entry.ID, "name": saved.Entry.Name, "type": saved.Entry.Type,
					"scope": saved.Entry.Scope, "action": saved.Action, "source": saved.Entry.Source,
				})
			}
			switch saved.Action {
			case "added":
				return tool.Result{OK: true, Data: map[string]any{"id": saved.Entry.ID, "scope": saved.Entry.Scope, "action": "added"}, Render: "已记住（" + saved.Entry.ID + "）：" + saved.Entry.Body, Target: saved.Entry.Name, Summary: "已保存记忆"}
			case "updated":
				return tool.Result{OK: true, Data: map[string]any{"id": saved.Entry.ID, "scope": saved.Entry.Scope, "action": "updated"}, Render: "已更新记忆（" + saved.Entry.ID + "）：" + saved.Entry.Body, Target: saved.Entry.Name, Summary: "已更新记忆"}
			case "duplicate":
				return tool.Result{OK: true, Data: map[string]any{"id": saved.Entry.ID, "action": "duplicate"}, Render: "相同记忆已存在（" + saved.Entry.ID + "），未重复保存", Target: saved.Entry.Name, Summary: "已存在"}
			default:
				reason := saved.Reason
				if reason == "duplicate-of-workspace-instruction" {
					return tool.Result{OK: true, Data: map[string]any{"action": "skipped", "reason": reason}, Render: "内容与工作区 AGENTS.md 指令重复，无需写入记忆", Target: name, Summary: "与指令重复"}
				}
				return tool.Result{OK: true, Data: map[string]any{"action": "skipped", "reason": reason}, Render: "记忆未保存：" + reason, Target: name, Summary: "未保存"}
			}
		},
	})
}
