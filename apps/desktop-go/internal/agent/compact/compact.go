// Package compact 实现 Harness 压缩流水线（M4）：
//
//	确定性清理（microcompact 清旧工具结果 + pruner 头尾剪枝）→ 摘要检查点（新 epoch）→
//	溢出恢复阶梯（prune → summary → trim-to-fit → fresh window reset → clean fail）。
//
// 水位只驱动程序动作：0.5–0.7 不注入模型提醒；默认 0.8 触发清理/摘要，0.9 或 provider
// context overflow 走溢出阶梯；0.7 提前摘要仅作为可选配置。
package compact

import (
	stdctx "context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/loop"
	"baton/internal/agent/provider"
)

// Config 是压缩引擎配置。
type Config struct {
	SummaryThreshold          float64       // 默认 0.8
	EmergencyThreshold        float64       // 默认 0.9
	EarlySummaryThreshold     float64       // 默认 0（关闭）；>0 且 < SummaryThreshold 时提前摘要（eval 变体）
	SafeLineRatio             float64       // 溢出阶梯的目标水位，默认 0.78
	KeepRecentToolResults     int           // 默认 5
	PrunerThresholdChars      int           // 默认 8192
	PrunerHeadChars           int           // 默认 4096
	PrunerTailChars           int           // 默认 1024
	StrongPruneThresholdChars int           // 默认 1024
	StrongPruneHeadChars      int           // 默认 512
	StrongPruneTailChars      int           // 默认 128
	RetainRatio               float64       // 摘要保留尾部比例，默认 0.18
	RetainedMaxTokens         int           // 跨压缩保留的关键工具输出上限，默认 2000
	SummaryInputMaxTokens     int           // 摘要输入上限，默认 20000
	SummaryMaxTokens          int           // 摘要消息上限，默认 20000
	SummaryMaxOutputTokens    int           // 摘要请求输出上限，默认 4096
	SummaryModel              string        // 可选独立摘要模型
	SummaryTimeout            time.Duration // 单次摘要超时，默认 60s
	MaxSummaryFailures        int           // 连续失败熔断，默认 3
}

// DefaultConfig 返回默认配置。
func DefaultConfig() Config {
	return Config{
		SummaryThreshold: 0.8, EmergencyThreshold: 0.9, SafeLineRatio: 0.78,
		KeepRecentToolResults: 5,
		PrunerThresholdChars:  8192, PrunerHeadChars: 4096, PrunerTailChars: 1024,
		StrongPruneThresholdChars: 1024, StrongPruneHeadChars: 512, StrongPruneTailChars: 128,
		RetainRatio: 0.18, RetainedMaxTokens: 2000,
		SummaryInputMaxTokens: 20000, SummaryMaxTokens: 20000, SummaryMaxOutputTokens: 4096,
		SummaryTimeout: 60 * time.Second, MaxSummaryFailures: 3,
	}
}

type sessionState struct {
	failures int
}

// Engine 是 loop.Compactor 的实现。
type Engine struct {
	Store      *event.Store
	Summarizer provider.Provider
	Config     Config

	mu    sync.Mutex
	state map[string]*sessionState
}

// NewEngine 构造压缩引擎并补全零值配置。
func NewEngine(store *event.Store, summarizer provider.Provider, cfg Config) *Engine {
	defaults := DefaultConfig()
	if cfg.SummaryThreshold <= 0 {
		cfg.SummaryThreshold = defaults.SummaryThreshold
	}
	if cfg.EmergencyThreshold <= 0 {
		cfg.EmergencyThreshold = defaults.EmergencyThreshold
	}
	if cfg.SafeLineRatio <= 0 || cfg.SafeLineRatio >= cfg.SummaryThreshold {
		// 安全线必须低于摘要触发线；若用户配置的 SummaryThreshold 很低，也保持 <=0.95*threshold
		if cfg.SummaryThreshold > 0.05 {
			cfg.SafeLineRatio = cfg.SummaryThreshold * 0.95
		} else {
			cfg.SafeLineRatio = defaults.SafeLineRatio
		}
	}
	if cfg.KeepRecentToolResults <= 0 {
		cfg.KeepRecentToolResults = defaults.KeepRecentToolResults
	}
	if cfg.PrunerThresholdChars <= 0 {
		cfg.PrunerThresholdChars = defaults.PrunerThresholdChars
	}
	if cfg.PrunerHeadChars <= 0 {
		cfg.PrunerHeadChars = defaults.PrunerHeadChars
	}
	if cfg.PrunerTailChars <= 0 {
		cfg.PrunerTailChars = defaults.PrunerTailChars
	}
	if cfg.StrongPruneThresholdChars <= 0 {
		cfg.StrongPruneThresholdChars = defaults.StrongPruneThresholdChars
	}
	if cfg.StrongPruneHeadChars <= 0 {
		cfg.StrongPruneHeadChars = defaults.StrongPruneHeadChars
	}
	if cfg.StrongPruneTailChars <= 0 {
		cfg.StrongPruneTailChars = defaults.StrongPruneTailChars
	}
	if cfg.RetainRatio <= 0 || cfg.RetainRatio >= cfg.SummaryThreshold {
		cfg.RetainRatio = defaults.RetainRatio
	}
	if cfg.RetainedMaxTokens <= 0 {
		cfg.RetainedMaxTokens = defaults.RetainedMaxTokens
	}
	if cfg.SummaryInputMaxTokens <= 0 {
		cfg.SummaryInputMaxTokens = defaults.SummaryInputMaxTokens
	}
	if cfg.SummaryMaxTokens <= 0 {
		cfg.SummaryMaxTokens = defaults.SummaryMaxTokens
	}
	if cfg.SummaryMaxOutputTokens <= 0 {
		cfg.SummaryMaxOutputTokens = defaults.SummaryMaxOutputTokens
	}
	if cfg.SummaryTimeout <= 0 {
		cfg.SummaryTimeout = defaults.SummaryTimeout
	}
	if cfg.MaxSummaryFailures <= 0 {
		cfg.MaxSummaryFailures = defaults.MaxSummaryFailures
	}
	return &Engine{Store: store, Summarizer: summarizer, Config: cfg, state: map[string]*sessionState{}}
}

func (e *Engine) failureCount(sessionID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if state := e.state[sessionID]; state != nil {
		return state.failures
	}
	return 0
}

func (e *Engine) recordFailure(sessionID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	state := e.state[sessionID]
	if state == nil {
		state = &sessionState{}
		e.state[sessionID] = state
	}
	state.failures++
	return state.failures
}

func (e *Engine) resetFailures(sessionID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.state, sessionID)
}

// FailureCount 返回会话当前连续摘要失败次数（测试/可观测用）。
func (e *Engine) FailureCount(sessionID string) int { return e.failureCount(sessionID) }

func (e *Engine) emit(req loop.CompactRequest, t event.Type, data map[string]any) (event.Event, error) {
	if req.Emit != nil {
		return req.Emit(t, data)
	}
	if e.Store != nil {
		return e.Store.Append(req.SessionID, req.TurnID, t, data)
	}
	return event.Event{}, errors.New("compact: no event emitter")
}

func (e *Engine) readEvents(req loop.CompactRequest) []event.Event {
	if e.Store != nil && strings.TrimSpace(req.SessionID) != "" {
		if events, err := e.Store.Read(req.SessionID); err == nil {
			return events
		}
	}
	return req.Events
}

func fixedTokens(prompt context.Prompt) int {
	total := 0
	for _, layer := range prompt.Breakdown {
		if layer.Layer == "L5_history" || layer.Layer == "L7_tool_results" {
			continue
		}
		total += layer.Tokens
	}
	if total == 0 && prompt.EstimatedTokens > 0 {
		// 兼容没有 Breakdown 的手工构造 Prompt：退化为全部算固定段
		total = prompt.EstimatedTokens
	}
	return total
}

func isAnchor(t event.Type) bool {
	return t == event.ContextSummary || t == event.ContextReset || t == event.ContextTrim
}

func canSummarizeNow(events []event.Event) bool {
	var lastAnchor int64
	for _, item := range events {
		if isAnchor(item.Type) {
			lastAnchor = item.Seq
		}
	}
	if lastAnchor == 0 {
		return true
	}
	for _, item := range events {
		if item.Seq > lastAnchor && item.Type == event.ModelResponse {
			return true
		}
	}
	return false
}

func isClearedContent(content, toolName string) bool {
	return content == "[tool result cleared: "+toolName+"]"
}

func pruneToolText(text string, thresholdChars, headChars, tailChars int) (string, bool) {
	runes := []rune(text)
	if len(runes) <= thresholdChars {
		return text, false
	}
	if headChars+tailChars >= len(runes) {
		return text, false
	}
	omitted := len(runes) - headChars - tailChars
	marker := fmt.Sprintf("\n...[pruned %d chars; re-read with offset or use spill file for full output]...\n", omitted)
	return string(runes[:headChars]) + marker + string(runes[len(runes)-tailChars:]), true
}

// Prepare 实现 loop.Compactor：步前检查。
func (e *Engine) Prepare(ctx stdctx.Context, req loop.CompactRequest) (loop.CompactResult, error) {
	if e == nil || req.UsableTokens <= 0 {
		return loop.CompactResult{}, nil
	}
	fixed := fixedTokens(req.Prompt)
	if fixed >= req.UsableTokens {
		return e.overflowLadder(ctx, req, fixed, false)
	}
	u := float64(req.Prompt.EstimatedTokens) / float64(req.UsableTokens)
	trigger := e.Config.SummaryThreshold
	if e.Config.EarlySummaryThreshold > 0 && e.Config.EarlySummaryThreshold < trigger {
		trigger = e.Config.EarlySummaryThreshold
	}
	if u < trigger {
		return loop.CompactResult{}, nil
	}
	if u >= e.Config.EmergencyThreshold {
		return e.overflowLadder(ctx, req, fixed, false)
	}

	// 确定性清理：清旧工具结果 + 剪枝超长结果（无模型调用）。
	changed, est, err := e.deterministicCleanup(req, fixed, e.Config.KeepRecentToolResults,
		e.Config.PrunerThresholdChars, e.Config.PrunerHeadChars, e.Config.PrunerTailChars, "threshold")
	if err != nil {
		return loop.CompactResult{}, err
	}
	uAfter := float64(est) / float64(req.UsableTokens)
	if uAfter < trigger {
		return loop.CompactResult{Changed: changed, Reason: "microcompact"}, nil
	}

	if e.failureCount(req.SessionID) >= e.Config.MaxSummaryFailures {
		if _, emitErr := e.emit(req, event.Warning, map[string]any{
			"code": "compaction_circuit_open", "message": "摘要压缩连续失败达到上限，跳过摘要",
		}); emitErr != nil {
			return loop.CompactResult{}, emitErr
		}
		return loop.CompactResult{Changed: changed, Reason: "circuit_open"}, nil
	}
	events := e.readEvents(req)
	if !canSummarizeNow(events) {
		// 摘要/重置后还没有经过一次模型调用：避免 rapid-refill 压缩死循环。
		return loop.CompactResult{Changed: changed, Reason: "rapid_refill_guard"}, nil
	}
	ok, err := e.summarize(ctx, req, fixed, uAfter, e.Config.RetainRatio, "threshold")
	if err != nil {
		return loop.CompactResult{}, err
	}
	reason := "summary"
	if !ok {
		reason = "summary_failed"
	}
	if changed && ok {
		reason = "microcompact+summary"
	}
	return loop.CompactResult{Changed: changed || ok, Reason: reason}, nil
}

// Overflow 实现 loop.Compactor：provider 返回上下文超限时调用。
func (e *Engine) Overflow(ctx stdctx.Context, req loop.CompactRequest) (loop.CompactResult, error) {
	if e == nil || req.UsableTokens <= 0 {
		return loop.CompactResult{}, nil
	}
	return e.overflowLadder(ctx, req, fixedTokens(req.Prompt), true)
}

// deterministicCleanup 执行 microcompact + pruner 并返回最新 token 估算。
func (e *Engine) deterministicCleanup(req loop.CompactRequest, fixed, keepRecent, pruneThreshold, headChars, tailChars int, reason string) (bool, int, error) {
	changed := false
	events := e.readEvents(req)
	history := context.BuildHistory(events)
	items := history.Items

	toolIndexes := make([]int, 0, 8)
	for index, item := range items {
		if item.IsToolResult && item.ToolCallID != "" {
			toolIndexes = append(toolIndexes, index)
		}
	}
	protected := map[int]bool{}
	for index, item := range items {
		if item.IsToolResult && item.Retain {
			protected[index] = true
		}
	}
	for offset := 0; offset < keepRecent && offset < len(toolIndexes); offset++ {
		protected[toolIndexes[len(toolIndexes)-1-offset]] = true
	}
	clearedIDs := make([]string, 0, len(toolIndexes))
	saved := 0
	for _, index := range toolIndexes {
		if protected[index] {
			continue
		}
		item := items[index]
		if isClearedContent(item.Message.Content, item.ToolName) {
			continue
		}
		placeholder := "[tool result cleared: " + item.ToolName + "]"
		before := context.EstimateMessage(item.Message)
		after := context.EstimateMessage(provider.Message{Role: provider.RoleTool, Content: placeholder, ToolCallID: item.ToolCallID, Name: item.ToolName})
		if before-after > 0 {
			saved += before - after
		}
		clearedIDs = append(clearedIDs, item.ToolCallID)
	}
	if len(clearedIDs) > 0 {
		if _, err := e.emit(req, event.ContextMicrocompact, map[string]any{
			"clearedCallIds": clearedIDs, "savedTokens": saved, "keptRecent": keepRecent, "reason": reason,
		}); err != nil {
			return changed, 0, err
		}
		changed = true
		events = e.readEvents(req)
		history = context.BuildHistory(events)
	}

	replacements := map[string]any{}
	pruneSaved := 0
	for _, item := range history.Items {
		if !item.IsToolResult || item.ToolCallID == "" {
			continue
		}
		if isClearedContent(item.Message.Content, item.ToolName) {
			continue
		}
		pruned, ok := pruneToolText(item.Message.Content, pruneThreshold, headChars, tailChars)
		if !ok {
			continue
		}
		if existing, exists := replacements[item.ToolCallID]; exists {
			if existing == pruned {
				continue
			}
		}
		before := context.EstimateMessage(item.Message)
		after := context.EstimateMessage(provider.Message{Role: provider.RoleTool, Content: pruned, ToolCallID: item.ToolCallID, Name: item.ToolName})
		if before-after > 0 {
			pruneSaved += before - after
		}
		replacements[item.ToolCallID] = pruned
	}
	if len(replacements) > 0 {
		if _, err := e.emit(req, event.ContextPruned, map[string]any{
			"replacements": replacements, "savedTokens": pruneSaved, "trigger": reason,
		}); err != nil {
			return changed, 0, err
		}
		changed = true
		events = e.readEvents(req)
		history = context.BuildHistory(events)
	}

	est := fixed + context.EstimateMessages(history.Messages)
	return changed, est, nil
}

// ---------------------------------------------------------------------------
// 摘要检查点
// ---------------------------------------------------------------------------

const summarySystemPrompt = `你是上下文压缩器。把下面的对话与工具记录压缩成一份结构化 checkpoint，供后续继续工作使用。

必须包含：
1) 用户目标与约束；2) 已完成事项；3) 当前状态与工作区改动；4) 未决问题/失败；5) 下一步；6) 关键文件、命令、测试结果。
保留精确的文件路径、函数名、命令、错误信息与数字；不要编造；不要包含密钥；只输出摘要正文，不要开场白或代码围栏。`

func isSummaryItem(item context.HistoryItem, history context.History) bool {
	return history.HasSummary && item.Seq == history.SummarySeq && item.Message.Role == provider.RoleUser &&
		strings.HasPrefix(item.Message.Content, "<compacted-summary>")
}

func originalItems(history context.History) []context.HistoryItem {
	items := history.Items
	if len(items) > 0 && isSummaryItem(items[0], history) {
		return items[1:]
	}
	return items
}

func summaryMessageTokens(history context.History) int {
	if history.HasSummary && len(history.Messages) > 0 && strings.HasPrefix(history.Messages[0].Content, "<compacted-summary>") {
		return context.EstimateMessage(history.Messages[0])
	}
	return 0
}

func formatItemForSummary(item context.HistoryItem) string {
	msg := item.Message
	role := string(msg.Role)
	if item.IsToolResult {
		role = "tool:" + item.ToolName
	}
	var b strings.Builder
	b.WriteString("[" + role + "]\n")
	if msg.Content != "" {
		b.WriteString(msg.Content)
	}
	for _, call := range msg.ToolCalls {
		b.WriteString("\n(tool_call " + call.Name + " " + call.Arguments + ")")
	}
	return b.String()
}

func truncateHeadTailTokens(text string, maxTokens int) string {
	if maxTokens <= 0 || context.EstimateText(text) <= maxTokens {
		return text
	}
	runes := []rune(text)
	marker := "\n...[middle omitted]...\n"
	budget := maxTokens - context.EstimateText(marker)
	if budget < 4 {
		return marker
	}
	headBudget := budget * 3 / 5
	tailBudget := budget - headBudget
	// head：最长前缀
	low, high := 0, len(runes)
	for low < high {
		mid := (low + high + 1) / 2
		if context.EstimateText(string(runes[:mid])) <= headBudget {
			low = mid
		} else {
			high = mid - 1
		}
	}
	headEnd := low
	// tail：最短后缀不超过 tailBudget
	low, high = 0, len(runes)
	for low < high {
		mid := (low + high) / 2
		if context.EstimateText(string(runes[mid:])) <= tailBudget {
			high = mid
		} else {
			low = mid + 1
		}
	}
	tailStart := low
	if tailStart < headEnd {
		tailStart = headEnd
	}
	return string(runes[:headEnd]) + marker + string(runes[tailStart:])
}

func cleanSummary(raw string) string {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	text = strings.TrimPrefix(text, "<compacted-summary>")
	text = strings.TrimSuffix(text, "</compacted-summary>")
	return strings.TrimSpace(text)
}

func collectRetained(items []context.HistoryItem, maxTokens int) string {
	chunks := make([]string, 0, 4)
	for _, item := range items {
		if !item.Retain || !item.IsToolResult {
			continue
		}
		if isClearedContent(item.Message.Content, item.ToolName) || strings.TrimSpace(item.Message.Content) == "" {
			continue
		}
		chunks = append(chunks, item.Message.Content)
	}
	if len(chunks) == 0 {
		return ""
	}
	text := strings.Join(chunks, "\n---\n")
	if context.EstimateText(text) > maxTokens {
		truncated, _ := context.TruncateToTokens(text, maxTokens)
		return truncated
	}
	return text
}

// selectKeepStart 从 items 末尾挑选不超过 budget 的保留尾部，并保证不拆 tool 对。
func selectKeepStart(items []context.HistoryItem, budget int, alwaysKeepLast bool) (int, int) {
	if len(items) == 0 {
		return 0, 0
	}
	if budget <= 0 {
		if alwaysKeepLast {
			return len(items) - 1, 0
		}
		return len(items), 0
	}
	used := 0
	keepStart := len(items)
	for index := len(items) - 1; index >= 0; index-- {
		tokens := context.EstimateMessage(items[index].Message)
		if used+tokens > budget {
			if alwaysKeepLast && keepStart == len(items) {
				// 最后一条消息即使超预算也保留，避免把最新用户输入压掉
				used += tokens
				keepStart = index
			}
			break
		}
		used += tokens
		keepStart = index
	}
	if keepStart == len(items) {
		return keepStart, used
	}
	// 不拆 tool 对：若保留区第一项是工具结果，把对应的 assistant tool_call 消息一并保留
	for keepStart > 0 && keepStart < len(items) && items[keepStart].IsToolResult {
		keepStart--
		used += context.EstimateMessage(items[keepStart].Message)
	}
	return keepStart, used
}

func (e *Engine) summarize(ctx stdctx.Context, req loop.CompactRequest, fixed int, triggerU, keepRatio float64, reason string) (bool, error) {
	if e.Summarizer == nil {
		return false, errors.New("compact: summarizer is not configured")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	events := e.readEvents(req)
	history := context.BuildHistory(events)
	items := originalItems(history)
	if len(items) == 0 {
		return false, nil
	}
	budget := int(float64(req.UsableTokens) * keepRatio)
	keepStart, _ := selectKeepStart(items, budget, true)
	if keepStart <= 0 {
		return false, nil
	}
	replacedItems := items[:keepStart]
	keptItems := items[keepStart:]
	if len(replacedItems) == 0 {
		return false, nil
	}
	keptSeq := keptItems[0].Seq
	fromEpoch := history.Epoch
	toEpoch := fromEpoch + 1

	replacedTokens := 0
	for _, item := range replacedItems {
		replacedTokens += context.EstimateMessage(item.Message)
	}
	if history.HasSummary {
		replacedTokens += context.EstimateText(history.Summary) + context.EstimateText(history.Retained) + 8
	}
	if replacedTokens <= 0 {
		return false, nil
	}

	var transcript strings.Builder
	if history.Summary != "" {
		transcript.WriteString("Previous summary:\n" + history.Summary + "\n\n")
	}
	if history.Retained != "" {
		transcript.WriteString("Previous retained tool outputs:\n" + history.Retained + "\n\n")
	}
	transcript.WriteString("Conversation to compact:\n")
	for _, item := range replacedItems {
		transcript.WriteString(formatItemForSummary(item))
		transcript.WriteString("\n\n")
	}
	transcriptText := truncateHeadTailTokens(transcript.String(), e.Config.SummaryInputMaxTokens)

	if _, err := e.emit(req, event.ContextCompactionStart, map[string]any{
		"fromEpoch": fromEpoch, "toEpoch": toEpoch, "reason": reason, "triggerU": triggerU,
		"usageBefore": req.Prompt.EstimatedTokens, "usableTokens": req.UsableTokens,
		"replacedItems": len(replacedItems), "keptItems": len(keptItems), "keepRatio": keepRatio,
	}); err != nil {
		return false, err
	}

	model := e.Config.SummaryModel
	if strings.TrimSpace(model) == "" {
		model = req.Model
	}
	lastError := "摘要压缩失败"
	attempts := 2
	success := false
	var summaryText, retainedText string
	var summaryTokens, retainedTokens, savedTokens int

	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			_, _ = e.emit(req, event.ContextCompactionEnd, map[string]any{
				"fromEpoch": fromEpoch, "toEpoch": fromEpoch, "epoch": fromEpoch, "ok": false, "error": err.Error(),
			})
			return false, err
		}
		attemptCtx, cancel := stdctx.WithTimeout(ctx, e.Config.SummaryTimeout)
		userContent := transcriptText
		if attempt > 0 {
			userContent += "\n\n请输出更简洁的摘要，长度必须明显短于原文。"
		}
		resp, err := e.Summarizer.Stream(attemptCtx, provider.Request{
			Provider: req.Provider, Model: model, System: summarySystemPrompt,
			Messages:        []provider.Message{{Role: provider.RoleUser, Content: userContent}},
			MaxOutputTokens: e.Config.SummaryMaxOutputTokens,
			Metadata:        map[string]string{"sessionId": req.SessionID},
		}, nil)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				_, _ = e.emit(req, event.ContextCompactionEnd, map[string]any{
					"fromEpoch": fromEpoch, "toEpoch": fromEpoch, "epoch": fromEpoch, "ok": false, "error": ctx.Err().Error(),
				})
				return false, ctx.Err()
			}
			lastError = "摘要模型调用失败: " + err.Error()
			e.recordFailure(req.SessionID)
			if e.failureCount(req.SessionID) >= e.Config.MaxSummaryFailures {
				break
			}
			continue
		}
		content := cleanSummary(resp.Content)
		st := context.EstimateText(content)
		retained := collectRetained(replacedItems, e.Config.RetainedMaxTokens)
		rt := context.EstimateText(retained)
		valid := content != "" && st > 0 && st <= e.Config.SummaryMaxTokens && st+rt < replacedTokens
		if !valid {
			lastError = fmt.Sprintf("摘要无效或未短于原文（summary=%d, retained=%d, replaced=%d）", st, rt, replacedTokens)
			e.recordFailure(req.SessionID)
			if e.failureCount(req.SessionID) >= e.Config.MaxSummaryFailures {
				break
			}
			continue
		}
		summaryText = content
		retainedText = retained
		summaryTokens = st
		retainedTokens = rt
		savedTokens = replacedTokens - st - rt
		success = true
		break
	}

	if !success {
		_, _ = e.emit(req, event.ContextCompactionEnd, map[string]any{
			"fromEpoch": fromEpoch, "toEpoch": fromEpoch, "epoch": fromEpoch, "ok": false, "error": lastError,
		})
		_, _ = e.emit(req, event.Warning, map[string]any{"code": "compaction_failed", "message": lastError})
		return false, nil
	}

	firstReplacedSeq := replacedItems[0].Seq
	lastReplacedSeq := replacedItems[len(replacedItems)-1].Seq
	if _, err := e.emit(req, event.ContextSummary, map[string]any{
		"fromEpoch": fromEpoch, "toEpoch": toEpoch, "epoch": toEpoch,
		"summary": summaryText, "retainedText": retainedText, "keptSeq": keptSeq,
		"replacedFromSeq": firstReplacedSeq, "replacedToSeq": lastReplacedSeq,
		"summaryTokens": summaryTokens, "retainedTokens": retainedTokens,
		"replacedTokens": replacedTokens, "savedTokens": savedTokens,
		"triggerU": triggerU, "keepRatio": keepRatio, "reason": reason,
	}); err != nil {
		return false, err
	}
	if _, err := e.emit(req, event.ContextCompactionEnd, map[string]any{
		"fromEpoch": fromEpoch, "toEpoch": toEpoch, "epoch": toEpoch, "ok": true,
		"savedTokens": savedTokens, "summaryTokens": summaryTokens,
	}); err != nil {
		return false, err
	}
	e.resetFailures(req.SessionID)
	return true, nil
}

// ---------------------------------------------------------------------------
// 溢出恢复阶梯
// ---------------------------------------------------------------------------

func (e *Engine) overflowLadder(ctx stdctx.Context, req loop.CompactRequest, fixed int, forced bool) (loop.CompactResult, error) {
	usable := req.UsableTokens
	if fixed >= usable {
		return loop.CompactResult{Overflow: true, Reason: "fixed_context_exceeds_window"}, nil
	}
	safeLine := int(float64(usable) * e.Config.SafeLineRatio)
	if safeLine >= usable {
		safeLine = usable - 1
	}
	changed := false
	triggerU := float64(req.Prompt.EstimatedTokens) / float64(usable)

	// 1) 强剪枝：保留最近 1 条工具结果，其余结果清空；剩余长结果按 1k/512/128 裁剪。
	pruned, est, err := e.deterministicCleanup(req, fixed, 1,
		e.Config.StrongPruneThresholdChars, e.Config.StrongPruneHeadChars, e.Config.StrongPruneTailChars, "overflow")
	if err != nil {
		return loop.CompactResult{}, err
	}
	if pruned {
		changed = true
	}
	if est <= safeLine && (!forced || pruned) {
		return loop.CompactResult{Changed: changed, Reason: "overflow_prune"}, nil
	}

	// 2) 摘要（即使之前失败过，只要未熔断且经过模型调用或从未压缩过也可尝试一次）。
	events := e.readEvents(req)
	if est > safeLine && e.failureCount(req.SessionID) < e.Config.MaxSummaryFailures && e.Summarizer != nil && canSummarizeNow(events) {
		keepRatio := e.Config.RetainRatio / 2
		if keepRatio < 0.06 {
			keepRatio = 0.06
		}
		ok, err := e.summarize(ctx, req, fixed, float64(est)/float64(usable), keepRatio, "overflow")
		if err != nil {
			return loop.CompactResult{}, err
		}
		if ok {
			changed = true
			events = e.readEvents(req)
			history := context.BuildHistory(events)
			est = fixed + context.EstimateMessages(history.Messages)
			if est <= safeLine {
				return loop.CompactResult{Changed: true, Reason: "overflow_summary"}, nil
			}
		}
	}

	// 3) trim-to-fit：丢弃最旧消息，不调用模型。
	events = e.readEvents(req)
	history := context.BuildHistory(events)
	baseItems := originalItems(history)
	if len(baseItems) > 0 {
		budget := safeLine - fixed - summaryMessageTokens(history)
		keepStart, _ := selectKeepStart(baseItems, budget, false)
		if forced && keepStart == 0 {
			if len(baseItems) > 1 {
				// provider 报告溢出但估算偏小（分词差异）：强制丢弃最旧的一半，确保上下文真的变短
				keepStart = len(baseItems) / 2
			} else {
				// 只有一条消息且无法再裁剪：交给上层清理失败（需要用户缩短输入）
				return loop.CompactResult{Changed: changed, Overflow: true, Reason: "context_overflow"}, nil
			}
		}
		keptSeq := history.LastEventSeq + 1
		if keepStart < len(baseItems) {
			keptSeq = baseItems[keepStart].Seq
		}
		if _, err := e.emit(req, event.ContextTrim, map[string]any{
			"fromEpoch": history.Epoch, "toEpoch": history.Epoch + 1, "epoch": history.Epoch + 1,
			"keptSeq": keptSeq, "reason": "trim_to_fit", "droppedItems": keepStart, "triggerU": triggerU,
		}); err != nil {
			return loop.CompactResult{}, err
		}
		changed = true
		events = e.readEvents(req)
		history = context.BuildHistory(events)
		est = fixed + context.EstimateMessages(history.Messages)
		if est <= safeLine || (forced && keepStart > 0 && est <= usable) {
			return loop.CompactResult{Changed: true, Reason: "overflow_trim"}, nil
		}
	}

	// 4) fresh window reset：开启新 epoch，不调用模型，只保留 system + 既有摘要/retained + 很小尾部。
	events = e.readEvents(req)
	history = context.BuildHistory(events)
	baseItems = originalItems(history)
	summaryTokens := summaryMessageTokens(history)
	tailBudget := int(float64(usable)*0.08) - fixed - summaryTokens
	keepStart := len(baseItems)
	if len(baseItems) > 0 && tailBudget > 0 {
		keepStart, _ = selectKeepStart(baseItems, tailBudget, false)
	}
	keptSeq := history.LastEventSeq + 1
	if keepStart < len(baseItems) {
		keptSeq = baseItems[keepStart].Seq
	}
	if _, err := e.emit(req, event.ContextReset, map[string]any{
		"fromEpoch": history.Epoch, "toEpoch": history.Epoch + 1, "epoch": history.Epoch + 1,
		"keptSeq": keptSeq, "summary": history.Summary, "retainedText": history.Retained,
		"reason": "overflow_fresh_window", "droppedItems": keepStart, "triggerU": triggerU,
	}); err != nil {
		return loop.CompactResult{}, err
	}
	e.resetFailures(req.SessionID)
	events = e.readEvents(req)
	history = context.BuildHistory(events)
	est = fixed + context.EstimateMessages(history.Messages)
	if est <= usable {
		return loop.CompactResult{Changed: true, Reason: "overflow_reset"}, nil
	}
	// 5) 干净失败
	return loop.CompactResult{Changed: changed, Overflow: true, Reason: "context_overflow"}, nil
}
