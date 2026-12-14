package workbuddy

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"baton/internal/domain"
)

// recordContext 是映射时的上下文。
type recordContext struct {
	RootPath string
	Agent    string
	Session  string
	Seq      int
}

// Outcome 是「一条记录 → 一个事件，或一个丢弃原因」。
type Outcome struct {
	Event  *domain.Event
	Reason string
}

func dropped(reason string) Outcome { return Outcome{Reason: reason} }

var (
	writeTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, "apply_patch": true}
	cmdTools   = map[string]bool{"Bash": true, "Shell": true, "run_command": true}
	readTools  = map[string]bool{"Read": true, "Glob": true, "Grep": true, "LS": true, "WebFetch": true, "WebSearch": true}
	askTools   = map[string]bool{"AskUserQuestion": true}
)

// 明确丢弃的记录类型，理由见 docs/20-spec/EVENT-MODEL.md §4。
var droppedTypes = map[string]string{
	"function_call_result":  "result-of-call",
	"file-history-snapshot": "duplicate-of-write",
	"session-meta":          "session-metadata",
	"acp-terminal-state":    "terminal-noise",
	"context-usage":         "budget-signal",
	"ai-title":              "session-title",
}

func kindForTool(name string) (domain.Kind, bool) {
	switch {
	case writeTools[name]:
		return domain.KindMod, true
	case cmdTools[name]:
		return domain.KindCmd, true
	case readTools[name]:
		return domain.KindRead, true
	case askTools[name]:
		return domain.KindAsk, true
	default:
		return "", false
	}
}

func asRecord(value any) (map[string]any, bool) {
	record, ok := value.(map[string]any)
	return record, ok
}

func parseArguments(raw any) map[string]any {
	switch typed := raw.(type) {
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return map[string]any{}
		}
		if record, ok := asRecord(parsed); ok {
			return record
		}
		return map[string]any{}
	case map[string]any:
		return typed
	default:
		return map[string]any{}
	}
}

// extractText 取 content 数组里第一个非空 text 块。
func extractText(blocks any) string {
	list, ok := blocks.([]any)
	if !ok {
		return ""
	}
	for _, block := range list {
		record, isRecord := asRecord(block)
		if !isRecord {
			continue
		}
		if text, isText := record["text"].(string); isText && text != "" {
			return text
		}
	}
	return ""
}

// toISO 与 JS `new Date(x).toISOString()` 同格式：毫秒精度 + Z。
func toISO(value any) (string, bool) {
	switch typed := value.(type) {
	case float64:
		return time.UnixMilli(int64(typed)).UTC().Format("2006-01-02T15:04:05.000Z"), true
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, typed)
		if err != nil {
			return "", false
		}
		return parsed.UTC().Format("2006-01-02T15:04:05.000Z"), true
	default:
		return "", false
	}
}

var (
	openTagRe  = regexp.MustCompile(`<([A-Za-z][A-Za-z0-9-]*)(?:"[^"]*"|'[^']*'|[^>"'])*>`)
	strayTagRe = regexp.MustCompile(`<[^>]+>`)
)

// stripSystemBlocks 剥掉用户消息里混入的注入块（`<system-reminder>…</system-reminder>` 等）。
//
// TS 版用 `<([a-z][a-z0-9-]*)[^>]*>[\s\S]*?<\/\1>` 的**反向引用**配平，
// RE2 不支持反向引用，这里改成「按标签名查对应闭合标签」的等价实现。
// 关键：只把被剥掉的片段替换成单个空格，**其余空白原样保留**——
// 这段文本会成为 ask 的 content（用户原文），压缩空白会破坏 Markdown 换行。
func stripSystemBlocks(text string) string {
	out := text
	for {
		changed := false
		for _, loc := range openTagRe.FindAllStringSubmatchIndex(out, -1) {
			name := out[loc[2]:loc[3]]
			closeTag := "</" + name + ">"
			rest := out[loc[1]:]
			if index := strings.Index(rest, closeTag); index >= 0 {
				out = out[:loc[0]] + " " + rest[index+len(closeTag):]
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	out = strayTagRe.ReplaceAllString(out, " ")
	return strings.TrimSpace(out)
}

// clean 单行化 + 截断到 max 个字符（按 rune 计，避免把中文切半）。
func clean(value string, max int) string {
	oneLine := strings.Join(strings.Fields(value), " ")
	runes := []rune(oneLine)
	if len(runes) > max {
		return string(runes[:max]) + "…"
	}
	return oneLine
}

// relativeOrBase 优先给相对项目根的 POSIX 路径，不在项目内则退化成文件名。
func relativeOrBase(root, filePath string) string {
	normalized := strings.ReplaceAll(filePath, "\\", "/")
	if rel := domain.ToRelativePosix(root, normalized); rel != "" {
		return rel
	}
	return filepath.Base(normalized)
}

var shellWrappers = map[string]bool{"cd": true, "export": true, "echo": true, "set": true}

// primaryCommandName 取命令链里第一个真正的可执行名，跳过 cd / export 这类前缀包装。
func primaryCommandName(command string) string {
	firstLine := command
	if index := strings.IndexByte(command, '\n'); index >= 0 {
		firstLine = command[:index]
	}
	segments := regexp.MustCompile(`&&|\|\||;`).Split(firstLine, -1)
	for _, segment := range segments {
		fields := strings.Fields(segment)
		if len(fields) == 0 {
			continue
		}
		word := fields[0]
		if strings.HasPrefix(word, `"`) || strings.HasPrefix(word, "'") {
			continue
		}
		if shellWrappers[word] {
			continue
		}
		runes := []rune(word)
		if len(runes) > 24 {
			return string(runes[:24])
		}
		return word
	}
	return clean(firstLine, 24)
}

// resolveTarget 决定事件的 target：文件路径 / 命令名 / 查询串。
func resolveTarget(args map[string]any, root string) string {
	if filePath, ok := args["file_path"].(string); ok && filePath != "" {
		return relativeOrBase(root, filePath)
	}
	if command, ok := args["command"].(string); ok && command != "" {
		return primaryCommandName(command)
	}
	if query, ok := args["query"].(string); ok && query != "" {
		return clean(query, 40)
	}
	return ""
}

func makeEvent(ctx recordContext, kind domain.Kind, ts, target, summary, ref string) Outcome {
	if domain.ContainsSecret(summary) || domain.ContainsSecret(target) {
		return dropped("secret-pattern")
	}
	return Outcome{Event: &domain.Event{
		Seq: ctx.Seq, TS: ts, Kind: kind, Target: target,
		Summary: summary, Ref: ref, Agent: ctx.Agent, Session: ctx.Session,
	}}
}

func mapToolCall(record map[string]any, ctx recordContext, ts string) Outcome {
	name, _ := record["name"].(string)
	kind, known := kindForTool(name)
	if !known {
		return dropped("unmapped-tool:" + name)
	}

	args := parseArguments(record["arguments"])
	target := resolveTarget(args, ctx.RootPath)
	summary := ""
	if description, ok := args["description"].(string); ok && description != "" {
		summary = clean(description, domain.MaxSummaryLength)
	}

	ref := ""
	if id, ok := record["id"].(string); ok && id != "" {
		if len(id) > 8 {
			id = id[:8]
		}
		ref = "id:" + id
	}
	return makeEvent(ctx, kind, ts, target, summary, ref)
}

var (
	userIntentRe = regexp.MustCompile(`用户(决定|要求|决策|希望|想要|明确|批准|确认)|需求是|目标是|要求是|验收标准`)
	markdownRe   = regexp.MustCompile(`^(#|\||-{3,}|` + "```" + `|[-*]\s|\d+\.\s|const |function |import |export )`)
	minDecision  = 12
)

// pickDecisionSentence 从推理文本里挑出「用户意图」句。
// 默认不启用（准确率约 60–70%，放进信息流就是噪音），保留实现以备将来开开关。
func pickDecisionSentence(text string) string {
	for _, part := range regexp.MustCompile(`[。；;!?！？\n]`).Split(text, -1) {
		sentence := strings.TrimSpace(stripSystemBlocks(part))
		if len([]rune(sentence)) < minDecision {
			continue
		}
		if markdownRe.MatchString(sentence) {
			continue
		}
		if strings.HasSuffix(sentence, "：") || strings.HasSuffix(sentence, ":") ||
			strings.HasSuffix(sentence, "，") || strings.HasSuffix(sentence, ",") {
			continue
		}
		if !userIntentRe.MatchString(sentence) {
			continue
		}
		return sentence
	}
	return ""
}

func mapMessage(record map[string]any, ctx recordContext, ts string) Outcome {
	role, _ := record["role"].(string)
	cleaned := stripSystemBlocks(extractText(record["content"]))
	if cleaned == "" {
		return dropped("empty-message-after-strip")
	}

	ref := ""
	if id, ok := record["id"].(string); ok && id != "" {
		if len(id) > 8 {
			id = id[:8]
		}
		ref = "id:" + id
	}

	switch role {
	case "user":
		outcome := makeEvent(ctx, domain.KindAsk, ts, "", clean(cleaned, domain.MaxSummaryLength), ref)
		if outcome.Event != nil {
			outcome.Event.Content = cleaned
		}
		return outcome
	case "assistant":
		first := cleaned
		if index := strings.IndexAny(cleaned, "。；\n"); index >= 0 {
			first = cleaned[:index]
		}
		outcome := makeEvent(ctx, domain.KindReply, ts, "", clean(first, domain.MaxSummaryLength), ref)
		if outcome.Event != nil {
			outcome.Event.Content = cleaned
		}
		return outcome
	default:
		return dropped("unknown-role:" + role)
	}
}

// MapRecord 是单条 JSONL 记录的映射入口。
func MapRecord(raw any, ctx recordContext) Outcome {
	record, ok := asRecord(raw)
	if !ok {
		return dropped("not-an-object")
	}

	recordType, _ := record["type"].(string)
	if reason, skip := droppedTypes[recordType]; skip {
		return dropped(reason)
	}

	ts, valid := toISO(record["timestamp"])
	if !valid {
		return dropped("invalid-timestamp")
	}

	switch recordType {
	case "function_call":
		return mapToolCall(record, ctx, ts)
	case "reasoning":
		// 决策识别默认关闭：规则准确率不足以进信息流
		return dropped("decisions-disabled")
	case "message":
		return mapMessage(record, ctx, ts)
	default:
		return dropped("unknown-type:" + recordType)
	}
}
