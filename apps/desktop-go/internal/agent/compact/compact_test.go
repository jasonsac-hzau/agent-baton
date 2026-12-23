package compact

import (
	"context"
	"strings"
	"testing"
	"time"

	agentctx "baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/loop"
	"baton/internal/agent/provider"
)

func newTestStore(t *testing.T) (*event.Store, string) {
	t.Helper()
	store := event.NewStore(t.TempDir())
	return store, "s1"
}

func appendEvent(t *testing.T, store *event.Store, sessionID string, typ event.Type, data map[string]any) event.Event {
	t.Helper()
	item, err := store.Append(sessionID, "turn-1", typ, data)
	if err != nil {
		t.Fatalf("追加事件失败: %v", err)
	}
	return item
}

func buildPromptAtU(t *testing.T, store *event.Store, sessionID string, u float64) (agentctx.Prompt, int) {
	t.Helper()
	a := agentctx.NewAssembler()
	a.DisableGit = true
	prompt, err := a.Build(agentctx.BuildInput{
		Events: mustEvents(t, store, sessionID), Workspace: "", Mode: "guarded", Model: "m",
		Now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	usable := int(float64(prompt.EstimatedTokens) / u)
	if usable < 10 {
		usable = 10
	}
	return prompt, usable
}

func mustEvents(t *testing.T, store *event.Store, sessionID string) []event.Event {
	t.Helper()
	events, err := store.Read(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func requestFor(t *testing.T, store *event.Store, sessionID string, u float64) (loop.CompactRequest, int) {
	t.Helper()
	prompt, usable := buildPromptAtU(t, store, sessionID, u)
	return loop.CompactRequest{
		SessionID: sessionID, TurnID: "turn-1", Workspace: "", Mode: "guarded", Model: "m",
		Events: mustEvents(t, store, sessionID), Prompt: prompt, UsableTokens: usable,
	}, usable
}

func TestPrepareNoActionBelowThreshold(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("x", 400)})
	summaryProvider := provider.Responses(provider.Response{Content: "不应调用"})
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	// 0.5 / 0.6 / 0.7 均低于默认 0.8 触发线：不产生事件、不调用摘要、不注入提醒
	for _, u := range []float64{0.5, 0.6, 0.7, 0.79} {
		req, _ := requestFor(t, store, sid, u)
		result, err := engine.Prepare(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if result.Changed || result.Overflow {
			t.Fatalf("u=%.2f 不应触发压缩: %#v", u, result)
		}
	}
	events := mustEvents(t, store, sid)
	if len(events) != 1 || len(summaryProvider.Requests()) != 0 {
		t.Fatalf("低水位不应产生事件或模型调用: events=%d summaryCalls=%d", len(events), len(summaryProvider.Requests()))
	}
}

func TestMicrocompactAndPrunerAtThreshold(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "开始"})
	calls := make([]any, 0, 8)
	for index := 1; index <= 8; index++ {
		id := "c" + string(rune('0'+index))
		calls = append(calls, map[string]any{"id": id, "name": "run_command", "arguments": "{}"})
	}
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": "", "toolCalls": calls})
	long := strings.Repeat("A", 9000)
	for index := 1; index <= 8; index++ {
		id := "c" + string(rune('0'+index))
		appendEvent(t, store, sid, event.ToolResult, map[string]any{
			"toolCallId": id, "name": "run_command", "render": long, "ok": true,
		})
	}
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "继续"})
	summaryProvider := provider.Responses(provider.Response{Content: "不应调用摘要"})
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	req, _ := requestFor(t, store, sid, 0.85)
	if req.Prompt.EstimatedTokens < 1000 {
		t.Fatalf("测试前提：prompt 应足够大，得到 %d", req.Prompt.EstimatedTokens)
	}
	before := req.Prompt.EstimatedTokens
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.Overflow {
		t.Fatalf("应触发确定性清理: %#v", result)
	}
	if len(summaryProvider.Requests()) != 0 {
		t.Fatalf("清理后已低于阈值，不应调用摘要模型: %d", len(summaryProvider.Requests()))
	}
	events := mustEvents(t, store, sid)
	var micro, pruned *event.Event
	for index := range events {
		switch events[index].Type {
		case event.ContextMicrocompact:
			micro = &events[index]
		case event.ContextPruned:
			pruned = &events[index]
		}
	}
	if micro == nil {
		t.Fatalf("缺少 context.microcompact 事件: %v", events)
	}
	cleared := event.Strings(micro.Data, "clearedCallIds")
	if len(cleared) != 3 || cleared[0] != "c1" || cleared[1] != "c2" || cleared[2] != "c3" {
		t.Fatalf("应清空最旧 3 条、保留最近 5 条，得到 %v", cleared)
	}
	if pruned == nil {
		t.Fatal("缺少 context.pruned 事件")
	}
	replacements := event.Map(pruned.Data, "replacements")
	if len(replacements) != 5 {
		t.Fatalf("剩余 5 条超长结果应被剪枝，得到 %d", len(replacements))
	}
	prunedText, _ := replacements["c4"].(string)
	runes := []rune(prunedText)
	if len(runes) >= 9000 || !strings.Contains(prunedText, "pruned") || !strings.HasPrefix(prunedText, strings.Repeat("A", 4096)) ||
		!strings.HasSuffix(prunedText, strings.Repeat("A", 1024)) {
		t.Fatalf("剪枝应保留头 4096 + marker + 尾 1024: len=%d", len(runes))
	}
	// 重建后的 prompt 应包含占位符与剪枝结果，且 token 下降
	afterPrompt, _ := buildPromptAtU(t, store, sid, 0.5)
	combined := ""
	for _, msg := range afterPrompt.History.Messages {
		combined += msg.Content + "\n"
	}
	if !strings.Contains(combined, "[tool result cleared: run_command]") {
		t.Fatal("历史应出现微压缩占位符")
	}
	if strings.Count(combined, strings.Repeat("A", 4096)) < 4 {
		t.Fatal("历史应应用剪枝替换")
	}
	if afterPrompt.EstimatedTokens >= before {
		t.Fatalf("压缩后 token 应下降: before=%d after=%d", before, afterPrompt.EstimatedTokens)
	}
	// 记录事件里的 savedTokens 应为正
	if event.Int64(micro.Data, "savedTokens") <= 0 || event.Int64(pruned.Data, "savedTokens") <= 0 {
		t.Fatalf("事件应记录节省 token: micro=%v pruned=%v", micro.Data, pruned.Data)
	}
}

func TestPrunerBoundaryUntouched(t *testing.T) {
	text := strings.Repeat("B", 8192)
	if _, ok := pruneToolText(text, 8192, 4096, 1024); ok {
		t.Fatal("恰好 8192 字符不应剪枝")
	}
	pruned, ok := pruneToolText(text+"C", 8192, 4096, 1024)
	if !ok || !strings.HasSuffix(pruned, strings.Repeat("B", 1023)+"C") || !strings.HasPrefix(pruned, strings.Repeat("B", 4096)) {
		t.Fatal("8193 字符应剪枝")
	}
}

func TestSummaryCompactionEpochKeptTailAndRetained(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "目标：修复登录 bug。约束：不要改 API。"})
	// 带一个关键工具结果（retain=true）与普通工具调用
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": "", "toolCalls": []any{
		map[string]any{"id": "key1", "name": "run_command", "arguments": `{"command":"go test ./..."}`},
	}})
	appendEvent(t, store, sid, event.ToolResult, map[string]any{
		"toolCallId": "key1", "name": "run_command", "render": "KEY_TEST_RESULT: PASS", "ok": true, "retain": true,
	})
	// 若干轮普通对话，使内容足够大
	for index := 1; index <= 5; index++ {
		appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("历史问题内容 ", 30) + "Q" + string(rune('0'+index))})
		appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("历史回答内容 ", 30) + "A" + string(rune('0'+index))})
	}
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题：下一步怎么做？"})

	summaryProvider := provider.Responses(provider.Response{Content: "SUMMARY: 目标修复登录 bug；已完成排查；下一步修改 auth.go；测试结果 PASS。"})
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	req, usable := requestFor(t, store, sid, 0.85)
	// 保证触发摘要而非仅确定性清理：无工具结果可清（只有 1 个且是最近 5 条 + retain）→ 清理不改变 token
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.Overflow || result.Reason != "summary" {
		t.Fatalf("应触发摘要压缩: %#v", result)
	}
	if len(summaryProvider.Requests()) != 1 {
		t.Fatalf("应调用摘要模型 1 次，得到 %d", len(summaryProvider.Requests()))
	}
	summaryReq := summaryProvider.Requests()[0]
	if summaryReq.Model != "m" || !strings.Contains(summaryReq.Messages[0].Content, "目标：修复登录 bug") ||
		!strings.Contains(summaryReq.Messages[0].Content, "KEY_TEST_RESULT: PASS") {
		t.Fatalf("摘要输入应包含被替换历史与 retained 内容: %s", summaryReq.Messages[0].Content)
	}
	if strings.Contains(summaryReq.Messages[0].Content, "最新问题：下一步怎么做？") {
		t.Fatal("最近一条用户消息应在保留尾部，不应进入摘要输入")
	}

	events := mustEvents(t, store, sid)
	var summaryEvent *event.Event
	starts, ends := 0, 0
	for index := range events {
		switch events[index].Type {
		case event.ContextCompactionStart:
			starts++
		case event.ContextSummary:
			summaryEvent = &events[index]
		case event.ContextCompactionEnd:
			ends++
		}
	}
	if starts != 1 || ends != 1 || summaryEvent == nil {
		t.Fatalf("压缩事件不完整: starts=%d ends=%d summary=%v", starts, ends, summaryEvent != nil)
	}
	if event.Int64(summaryEvent.Data, "toEpoch") != 1 || event.Int64(summaryEvent.Data, "savedTokens") <= 0 {
		t.Fatalf("摘要事件字段不符: %#v", summaryEvent.Data)
	}
	if !strings.Contains(event.String(summaryEvent.Data, "retainedText"), "KEY_TEST_RESULT: PASS") {
		t.Fatalf("关键工具输出应跨压缩保留: %#v", summaryEvent.Data)
	}
	history := agentctx.BuildHistory(events)
	if history.Epoch != 1 || !history.HasSummary || !strings.Contains(history.Summary, "SUMMARY:") {
		t.Fatalf("摘要后历史 epoch/摘要不符: %#v", history)
	}
	if len(history.Messages) < 2 || !strings.Contains(history.Messages[0].Content, "<compacted-summary>") ||
		!strings.Contains(history.Messages[0].Content, "KEY_TEST_RESULT: PASS") {
		t.Fatalf("摘要消息应包含摘要与 retained 输出: %#v", history.Messages)
	}
	last := history.Messages[len(history.Messages)-1]
	if last.Role != provider.RoleUser || last.Content != "最新问题：下一步怎么做？" {
		t.Fatalf("保留尾部应包含最新用户消息: %#v", history.Messages)
	}
	after, _ := buildPromptAtU(t, store, sid, 0.5)
	if after.EstimatedTokens >= req.Prompt.EstimatedTokens {
		t.Fatalf("摘要后估算 token 应下降: before=%d after=%d (usable=%d)", req.Prompt.EstimatedTokens, after.EstimatedTokens, usable)
	}
	if engine.FailureCount(sid) != 0 {
		t.Fatalf("成功后失败计数应清零: %d", engine.FailureCount(sid))
	}
}

func TestSummaryDoesNotSplitToolPair(t *testing.T) {
	store, sid := newTestStore(t)
	// 历史：旧消息若干，最后是 assistant tool_call + 两个 tool result，其中 tool result 很长
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("很长的旧用户消息。", 60)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("很长的旧回答。", 60)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": "", "toolCalls": []any{
		map[string]any{"id": "t1", "name": "read_file", "arguments": `{"path":"a.go"}`},
		map[string]any{"id": "t2", "name": "read_file", "arguments": `{"path":"b.go"}`},
	}})
	appendEvent(t, store, sid, event.ToolResult, map[string]any{"toolCallId": "t1", "name": "read_file", "render": strings.Repeat("R1 ", 400)})
	appendEvent(t, store, sid, event.ToolResult, map[string]any{"toolCallId": "t2", "name": "read_file", "render": strings.Repeat("R2 ", 400)})

	summaryProvider := provider.Responses(provider.Response{Content: "简短摘要：完成了读取。"})
	cfg := DefaultConfig()
	cfg.RetainRatio = 0.05 // 很小：保留区预算只够最后一条 tool result，必须把 assistant tool_call 一并保留
	engine := NewEngine(store, summaryProvider, cfg)
	req, _ := requestFor(t, store, sid, 0.85)
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed {
		t.Fatalf("应触发压缩: %#v", result)
	}
	history := agentctx.BuildHistory(mustEvents(t, store, sid))
	foundAssistantCall, foundToolResult := false, false
	for _, msg := range history.Messages {
		if msg.Role == provider.RoleAssistant && len(msg.ToolCalls) > 0 {
			foundAssistantCall = true
		}
		if msg.Role == provider.RoleTool {
			foundToolResult = true
		}
	}
	if !foundAssistantCall || !foundToolResult {
		t.Fatalf("保留区不能拆散 tool_call/tool_result 对: %#v", history.Messages)
	}
	// 若保留了 tool result，其前必须有 assistant tool_call；不能出现孤立 tool result 开头
	for index, msg := range history.Messages {
		if msg.Role == provider.RoleTool && index == 0 {
			t.Fatalf("历史不应以孤立 tool result 开头: %#v", history.Messages)
		}
		if msg.Role == provider.RoleTool && index > 0 && history.Messages[index-1].Role != provider.RoleTool && history.Messages[index-1].Role != provider.RoleAssistant {
			t.Fatalf("tool result 前应是 assistant tool_call: %#v", history.Messages)
		}
	}
}

func TestSummaryRetrySuccess(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧内容 ", 200)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 200)})
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
	// 第一次返回过长（不比原文短），第二次返回有效摘要
	bad := strings.Repeat("无效摘要内容 ", 800)
	summaryProvider := provider.Responses(
		provider.Response{Content: bad},
		provider.Response{Content: "有效摘要：完成。"},
	)
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	req, _ := requestFor(t, store, sid, 0.85)
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed {
		t.Fatalf("重试后应成功: %#v", result)
	}
	requests := summaryProvider.Requests()
	if len(requests) != 2 || !strings.Contains(requests[1].Messages[0].Content, "更简洁") {
		t.Fatalf("第二次尝试应提示更简洁: %d", len(requests))
	}
	if engine.FailureCount(sid) != 0 {
		t.Fatalf("成功后失败计数应为 0: %d", engine.FailureCount(sid))
	}
	history := agentctx.BuildHistory(mustEvents(t, store, sid))
	if !history.HasSummary || !strings.Contains(history.Summary, "有效摘要") {
		t.Fatalf("应使用第二次的摘要: %#v", history)
	}
}

func TestSummaryCircuitBreakerAfterThreeFailures(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧内容 ", 200)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 200)})
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
	// 始终返回过长摘要（无效）
	summaryProvider := provider.Responses(
		provider.Response{Content: strings.Repeat("长摘要", 500)},
		provider.Response{Content: strings.Repeat("长摘要", 500)},
		provider.Response{Content: strings.Repeat("长摘要", 500)},
		provider.Response{Content: "第四次不应调用"},
	)
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	req, _ := requestFor(t, store, sid, 0.85)

	// 第一次 Prepare：内部尝试 2 次，均失败 → failures=2
	first, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Changed {
		t.Fatalf("失败不应改变上下文: %#v", first)
	}
	if engine.FailureCount(sid) != 2 || len(summaryProvider.Requests()) != 2 {
		t.Fatalf("第一次应失败 2 次: failures=%d calls=%d", engine.FailureCount(sid), len(summaryProvider.Requests()))
	}
	// 第二次 Prepare：再尝试 1 次后熔断 → failures=3
	second, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Changed || engine.FailureCount(sid) != 3 || len(summaryProvider.Requests()) != 3 {
		t.Fatalf("第三次失败后应熔断: result=%#v failures=%d calls=%d", second, engine.FailureCount(sid), len(summaryProvider.Requests()))
	}
	// 第三次 Prepare：熔断，不再调用摘要模型，写 warning
	third, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if third.Changed || third.Reason != "circuit_open" || len(summaryProvider.Requests()) != 3 {
		t.Fatalf("熔断后不应再调用摘要: %#v calls=%d", third, len(summaryProvider.Requests()))
	}
	foundWarning := false
	for _, item := range mustEvents(t, store, sid) {
		if item.Type == event.Warning && event.String(item.Data, "code") == "compaction_circuit_open" {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatal("熔断应记录 warning 事件")
	}
}

func TestRapidRefillGuard(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧内容 ", 200)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 200)})
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
	summaryProvider := provider.Responses(provider.Response{Content: "摘要一"}, provider.Response{Content: "摘要二"})
	engine := NewEngine(store, summaryProvider, DefaultConfig())
	// 用极高 u 但低于 emergency 的请求触发摘要：后续估算可能仍高；模拟摘要后无模型调用
	req, _ := requestFor(t, store, sid, 0.85)
	// 预先放一个摘要锚点（模拟刚压缩完、尚无 model.response）
	appendEvent(t, store, sid, event.ContextSummary, map[string]any{
		"fromEpoch": 0, "toEpoch": 1, "epoch": 1, "summary": "已有摘要", "keptSeq": 3, "savedTokens": 10,
	})
	// 注意此时事件更新，重建请求
	req, _ = requestFor(t, store, sid, 0.85)
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != "rapid_refill_guard" || len(summaryProvider.Requests()) != 0 {
		t.Fatalf("摘要后没有模型调用时不应再次摘要: %#v calls=%d", result, len(summaryProvider.Requests()))
	}
	// 模拟一次模型调用后应允许再次摘要
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("模型回复 ", 100)})
	req, _ = requestFor(t, store, sid, 0.85)
	result, err = engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaryProvider.Requests()) == 0 {
		t.Fatalf("经过模型调用后应允许再次摘要: %#v", result)
	}
}

func TestOverflowTrimAndResetAndFail(t *testing.T) {
	t.Run("trim_to_fit", func(t *testing.T) {
		store, sid := newTestStore(t)
		appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧问题 ", 100)})
		appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 100)})
		appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
		engine := NewEngine(store, nil, DefaultConfig()) // 无摘要模型：只走无模型阶梯
		req, usable := requestFor(t, store, sid, 0.93)
		result, err := engine.Prepare(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Changed || result.Overflow || result.Reason != "overflow_trim" {
			t.Fatalf("应走 trim_to_fit: %#v usable=%d", result, usable)
		}
		events := mustEvents(t, store, sid)
		sawTrim := false
		for _, item := range events {
			if item.Type == event.ContextTrim {
				sawTrim = true
			}
		}
		if !sawTrim {
			t.Fatal("应写入 context.trim 事件")
		}
		history := agentctx.BuildHistory(events)
		if history.Epoch != 1 || len(history.Messages) == 0 {
			t.Fatalf("trim 后应开启新 epoch 并保留尾部: %#v", history)
		}
		last := history.Messages[len(history.Messages)-1]
		if last.Content != "最新问题" {
			t.Fatalf("trim 应保留最新用户消息: %#v", history.Messages)
		}
		after, _ := buildPromptAtU(t, store, sid, 0.5)
		if float64(after.EstimatedTokens)/float64(usable) > 0.78+0.02 {
			t.Fatalf("trim 后应在安全线内: est=%d usable=%d", after.EstimatedTokens, usable)
		}
	})

	t.Run("fresh_reset_when_summary_blocks_trim", func(t *testing.T) {
		store, sid := newTestStore(t)
		// 构造已有摘要，使 fixed + summary 在 safeLine 与 usable 之间 → trim 无法降到 safeLine，fresh reset 后 ≤ usable
		appendEvent(t, store, sid, event.SessionStarted, nil)
		appendEvent(t, store, sid, event.ContextSummary, map[string]any{
			"fromEpoch": 0, "toEpoch": 1, "epoch": 1, "summary": strings.Repeat("摘要内容 ", 260), "keptSeq": 3, "savedTokens": 10,
		})
		appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("尾部消息 ", 20)})
		engine := NewEngine(store, nil, DefaultConfig())
		// 先用一个较大 u 估算 prompt，再按 prompt 组成计算 usable 使 fixed+summary 落在 safeLine(0.78u) 与 usable 之间
		basePrompt, _ := buildPromptAtU(t, store, sid, 0.95)
		// 手动构造 prompt 的 usable：需要 fixed < usable < (fixed+summaryTokens)/0.78
		fixed := fixedTokens(basePrompt)
		history := agentctx.BuildHistory(mustEvents(t, store, sid))
		summaryTokens := summaryMessageTokens(history)
		if summaryTokens == 0 {
			t.Fatal("测试前提：应有摘要消息")
		}
		usable := int(float64(fixed+summaryTokens) / 0.90) // 0.90u = fixed+summary > safeLine 0.78u
		events := mustEvents(t, store, sid)
		// 让 prompt 的估算为单位，仅用于触发
		prompt := basePrompt
		prompt.EstimatedTokens = int(float64(usable) * 0.95)
		req := loop.CompactRequest{SessionID: sid, TurnID: "turn-1", Model: "m", Events: events, Prompt: prompt, UsableTokens: usable}
		// 需要固定段与 summary 的 token 关系正确：fixedTokens 来自 Breakdown，而 summaryTokens 来自历史消息
		if fixed+summaryTokens <= int(float64(usable)*0.78) || fixed+summaryTokens > usable {
			t.Fatalf("测试前提不满足: fixed=%d summary=%d usable=%d", fixed, summaryTokens, usable)
		}
		result, err := engine.Prepare(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Changed || result.Overflow || result.Reason != "overflow_reset" {
			t.Fatalf("应走 fresh window reset: %#v", result)
		}
		events = mustEvents(t, store, sid)
		sawReset := false
		for _, item := range events {
			if item.Type == event.ContextReset && event.String(item.Data, "reason") == "overflow_fresh_window" {
				sawReset = true
			}
		}
		if !sawReset {
			t.Fatal("应写入 context.reset 事件")
		}
		history = agentctx.BuildHistory(events)
		if history.Epoch != 3 {
			t.Fatalf("trim + reset 后 epoch 应为 3: %#v", history.Epoch)
		}
		if !history.HasSummary || !strings.Contains(history.Messages[0].Content, "摘要内容") {
			t.Fatalf("reset 应保留既有摘要: %#v", history.Messages)
		}
	})

	t.Run("clean_fail_when_fixed_exceeds_window", func(t *testing.T) {
		store, sid := newTestStore(t)
		appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "hi"})
		engine := NewEngine(store, nil, DefaultConfig())
		req, _ := requestFor(t, store, sid, 0.5)
		before := len(mustEvents(t, store, sid))
		// 把 usable 压到比固定段还小
		req.UsableTokens = 10
		result, err := engine.Prepare(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Overflow || result.Changed {
			t.Fatalf("固定段超出窗口时应干净失败: %#v", result)
		}
		if len(mustEvents(t, store, sid)) != before {
			t.Fatal("干净失败不应写入破坏性事件")
		}
	})
}

func TestPrepareEmergencyUsesOverflowLadder(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧问题 ", 100)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 100)})
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
	engine := NewEngine(store, nil, DefaultConfig())
	req, usable := requestFor(t, store, sid, 0.92) // >= 0.9 emergency
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.Overflow || !strings.HasPrefix(result.Reason, "overflow_") {
		t.Fatalf("u>=0.9 应直接进入溢出阶梯: %#v usable=%d", result, usable)
	}
}

func TestEarlySummaryThresholdConfig(t *testing.T) {
	store, sid := newTestStore(t)
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": strings.Repeat("旧内容 ", 200)})
	appendEvent(t, store, sid, event.ModelResponse, map[string]any{"text": strings.Repeat("旧回答 ", 200)})
	appendEvent(t, store, sid, event.UserMessage, map[string]any{"text": "最新问题"})
	summaryProvider := provider.Responses(provider.Response{Content: "摘要"})
	cfg := DefaultConfig()
	cfg.EarlySummaryThreshold = 0.7
	engine := NewEngine(store, summaryProvider, cfg)
	req, _ := requestFor(t, store, sid, 0.75)
	result, err := engine.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || len(summaryProvider.Requests()) != 1 {
		t.Fatalf("配置 0.7 提前摘要后应触发: %#v calls=%d", result, len(summaryProvider.Requests()))
	}
}
