package loop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentctx "baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/memory"
	"baton/internal/agent/provider"
	"baton/internal/agent/subagent"
	"baton/internal/agent/tool"
	"baton/internal/agent/tools"
	"baton/internal/harness"
)

func setupRunner(t *testing.T, p provider.Provider, cfg Config) (*Runner, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := t.TempDir()
	store := event.NewStore(harness.SessionsDir())
	if cfg.Model == "" {
		cfg.Model = "test-model"
	}
	r := NewRunner(p, store, agentctx.NewAssembler(), cfg)
	return r, ws
}

func eventTypes(events []event.Event) []event.Type {
	out := make([]event.Type, 0, len(events))
	for _, item := range events {
		out = append(out, item.Type)
	}
	return out
}

func hasEvent(events []event.Event, t event.Type) bool {
	for _, item := range events {
		if item.Type == t {
			return true
		}
	}
	return false
}

func TestRunSyncSingleTextTurn(t *testing.T) {
	p := provider.Responses(provider.Response{
		Content: "你好，这是回复", Usage: provider.Usage{InputTokens: 20, OutputTokens: 5, TotalTokens: 25},
	})
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "你好"})
	if err != nil {
		t.Fatalf("RunSync 失败: %v", err)
	}
	if result.SessionID == "" || result.TurnID == "" || result.Mode != "guarded" {
		t.Fatalf("结果不符: %#v", result)
	}
	events, err := r.Store.Read(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	want := []event.Type{
		event.SessionStarted, event.TurnStarted, event.UserMessage, event.MetricsCheckpoint,
		event.ModelRequest, event.ModelDelta, event.ModelResponse, event.TurnCompleted,
	}
	if got := eventTypes(events); len(got) != len(want) {
		t.Fatalf("事件序列不符:\n got=%v\nwant=%v", got, want)
	} else {
		for i := range want {
			if events[i].Type != want[i] {
				t.Fatalf("事件[%d] 期望 %s 得到 %s", i, want[i], events[i].Type)
			}
		}
	}
	reqs := p.Requests()
	if len(reqs) != 1 || reqs[0].System != agentctx.CoreSystemPrompt || len(reqs[0].Messages) != 2 ||
		reqs[0].Messages[0].Role != provider.RoleUser || !strings.Contains(reqs[0].Messages[0].Content, "<system-reminder>") ||
		reqs[0].Messages[1].Content != "你好" {
		t.Fatalf("模型请求不符: %#v", reqs)
	}
	// 事件日志写入了 model.response；投影同步回旧 Session 结构。
	session, err := harness.Load(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Messages) != 2 || session.Messages[0].Role != "user" || session.Messages[1].Role != "assistant" ||
		session.Messages[1].Text != "你好，这是回复" || session.Messages[1].Agent != "harness" {
		t.Fatalf("会话投影不符: %#v", session.Messages)
	}
	usage := event.SumUsage(events)
	if usage.InputTokens != 20 || usage.OutputTokens != 5 || usage.TurnCount != 1 {
		t.Fatalf("usage 不符: %#v", usage)
	}
	if _, ok := r.Active(result.SessionID); ok {
		t.Fatal("完成后不应仍有活动 turn")
	}
}

func TestRunSyncUnsupportedToolCallThenFinal(t *testing.T) {
	p := provider.Responses(
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
		provider.Response{Content: "工具不可用，已说明"},
	)
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "读文件"})
	if err != nil {
		t.Fatalf("RunSync 失败: %v", err)
	}
	events, _ := r.Store.Read(result.SessionID)
	var resultEvent *event.Event
	for index := range events {
		if events[index].Type == event.ToolResult {
			resultEvent = &events[index]
		}
	}
	if resultEvent == nil {
		t.Fatalf("缺少 tool.result 事件: %v", eventTypes(events))
	}
	if event.BoolDefault(resultEvent.Data, "ok", true) {
		t.Fatalf("M1 无执行器时工具结果应为失败: %#v", resultEvent.Data)
	}
	if event.String(resultEvent.Data, "errorCode") != "unsupported" {
		t.Fatalf("错误码应为 unsupported: %#v", resultEvent.Data)
	}
	if len(p.Requests()) != 2 {
		t.Fatalf("应调用模型两步，实际 %d", len(p.Requests()))
	}
	// 第二步请求应包含 assistant tool_call 与 tool 结果。
	second := p.Requests()[1]
	if len(second.Messages) != 4 || len(second.Messages[2].ToolCalls) != 1 || second.Messages[3].Role != provider.RoleTool {
		t.Fatalf("第二步上下文不符: %#v", second.Messages)
	}
	session, _ := harness.Load(result.SessionID)
	hasToolCard := false
	for _, msg := range session.Messages {
		if msg.Role == "tool" && len(msg.Tools) == 1 && msg.Tools[0].Failed && msg.Tools[0].Kind == "read" {
			hasToolCard = true
		}
	}
	if !hasToolCard {
		t.Fatalf("投影应包含失败工具卡片: %#v", session.Messages)
	}
}

func TestRunSyncProviderError(t *testing.T) {
	p := provider.Responses() // 耗尽
	r, ws := setupRunner(t, p, DefaultConfig())
	_, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "hi"})
	if err == nil {
		t.Fatal("provider 错误应返回")
	}
	sessions, _ := harness.List()
	if len(sessions) != 1 {
		t.Fatalf("应有 1 个会话，得到 %d", len(sessions))
	}
	events, _ := r.Store.Read(sessions[0].ID)
	if !hasEvent(events, event.TurnFailed) {
		t.Fatalf("应写入 turn.failed: %v", eventTypes(events))
	}
}

func TestRunSyncMaxSteps(t *testing.T) {
	p := provider.NewScripted(
		provider.ScriptStep{Response: provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_file", Arguments: "{}"}}}},
		provider.ScriptStep{Response: provider.Response{ToolCalls: []provider.ToolCall{{ID: "c2", Name: "read_file", Arguments: "{}"}}}},
		provider.ScriptStep{Response: provider.Response{Content: "不应到达"}},
	)
	r, ws := setupRunner(t, p, DefaultConfig())
	_, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "loop", MaxSteps: 2})
	if err == nil || !strings.Contains(err.Error(), "最大步数") {
		t.Fatalf("应因 maxSteps 失败: %v", err)
	}
	sessions, _ := harness.List()
	events, _ := r.Store.Read(sessions[0].ID)
	var failed *event.Event
	for index := range events {
		if events[index].Type == event.TurnFailed {
			failed = &events[index]
		}
	}
	if failed == nil || event.String(failed.Data, "reason") != "max_steps" {
		t.Fatalf("turn.failed reason 应为 max_steps: %#v", failed)
	}
	if len(p.Requests()) != 2 {
		t.Fatalf("应只调用 2 步，实际 %d", len(p.Requests()))
	}
}

func TestBusyRejected(t *testing.T) {
	p := provider.NewScripted(provider.ScriptStep{Delay: 80 * time.Millisecond, Response: provider.Response{Content: "slow"}})
	r, ws := setupRunner(t, p, DefaultConfig())
	first, err := r.Start(context.Background(), RunRequest{Workspace: ws, Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(context.Background(), RunRequest{SessionID: first.SessionID, Text: "second"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("并发 run 应返回 ErrBusy，得到 %v", err)
	}
	if err := r.Wait(first.SessionID); err != nil {
		t.Fatal(err)
	}
}

func TestCancelRunningTurn(t *testing.T) {
	p := provider.NewScripted(provider.ScriptStep{Delay: 2 * time.Second, Response: provider.Response{Content: "late"}})
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.Start(context.Background(), RunRequest{Workspace: ws, Text: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		events, _ := r.Store.Read(result.SessionID)
		if hasEvent(events, event.ModelRequest) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 model.request 超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.Cancel(result.SessionID, result.TurnID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	_ = r.Wait(result.SessionID)
	events, _ := r.Store.Read(result.SessionID)
	if !hasEvent(events, event.TurnAborted) {
		t.Fatalf("取消应写 turn.aborted: %v", eventTypes(events))
	}
	if hasEvent(events, event.ModelResponse) {
		t.Fatal("取消后不应写 model.response")
	}
	if err := r.Cancel(result.SessionID, ""); !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("空闲时取消应返回 ErrNoActiveTurn，得到 %v", err)
	}
}

func TestSteerInputConsumedBeforeNextStep(t *testing.T) {
	p := provider.NewScripted(
		provider.ScriptStep{Delay: 80 * time.Millisecond, Response: provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "x", Arguments: "{}"}}}},
		provider.ScriptStep{Response: provider.Response{Content: "done"}},
	)
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.Start(context.Background(), RunRequest{Workspace: ws, Text: "开始"})
	if err != nil {
		t.Fatal(err)
	}
	// 等 model.request 落库后再注入 steer
	deadline := time.Now().Add(2 * time.Second)
	for {
		events, _ := r.Store.Read(result.SessionID)
		if hasEvent(events, event.ModelRequest) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 model.request 超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := r.EnqueueInput(context.Background(), result.SessionID, "改变方向", "steer"); err != nil {
		t.Fatalf("注入 steer 失败: %v", err)
	}
	if err := r.Wait(result.SessionID); err != nil {
		t.Fatal(err)
	}
	events, _ := r.Store.Read(result.SessionID)
	if !hasEvent(events, event.InputQueued) || !hasEvent(events, event.InputConsumed) {
		t.Fatalf("应记录 input.queued/input.consumed: %v", eventTypes(events))
	}
	reqs := p.Requests()
	if len(reqs) != 2 {
		t.Fatalf("应有 2 次模型请求，得到 %d", len(reqs))
	}
	found := false
	for _, msg := range reqs[1].Messages {
		if msg.Role == provider.RoleUser && strings.Contains(msg.Content, "改变方向") {
			found = true
		}
	}
	if !found {
		t.Fatalf("第二步上下文应包含 steer 输入: %#v", reqs[1].Messages)
	}
}

func TestFollowupStartsNextTurn(t *testing.T) {
	p := provider.NewScripted(
		provider.ScriptStep{Delay: 80 * time.Millisecond, Response: provider.Response{Content: "第一轮回复"}},
		provider.ScriptStep{Response: provider.Response{Content: "第二轮回复"}},
	)
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.Start(context.Background(), RunRequest{Workspace: ws, Text: "第一问"})
	if err != nil {
		t.Fatal(err)
	}
	// 在第一次模型调用期间加入 followup
	deadline := time.Now().Add(2 * time.Second)
	for {
		events, _ := r.Store.Read(result.SessionID)
		if hasEvent(events, event.ModelRequest) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 model.request 超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := r.EnqueueInput(context.Background(), result.SessionID, "第二问", "followup"); err != nil {
		t.Fatalf("追加 followup 失败: %v", err)
	}
	if err := r.Wait(result.SessionID); err != nil {
		t.Fatal(err)
	}
	events, _ := r.Store.Read(result.SessionID)
	turnStarts, turnCompletes, userMessages := 0, 0, 0
	for _, item := range events {
		switch item.Type {
		case event.TurnStarted:
			turnStarts++
		case event.TurnCompleted:
			turnCompletes++
		case event.UserMessage:
			userMessages++
		}
	}
	if turnStarts != 2 || turnCompletes != 2 || userMessages != 2 {
		t.Fatalf("followup 应开启第二轮: starts=%d completes=%d users=%d events=%v", turnStarts, turnCompletes, userMessages, eventTypes(events))
	}
	if len(p.Requests()) != 2 {
		t.Fatalf("应有 2 次模型请求，得到 %d", len(p.Requests()))
	}
	second := p.Requests()[1]
	found := false
	for _, msg := range second.Messages {
		if msg.Role == provider.RoleUser && msg.Content == "第二问" {
			found = true
		}
	}
	if !found {
		t.Fatalf("第二轮请求应包含第二问: %#v", second.Messages)
	}
}

func TestSeedLegacySessionMessages(t *testing.T) {
	p := provider.Responses(provider.Response{Content: "reply"})
	r, ws := setupRunner(t, p, DefaultConfig())
	_ = ws
	legacy, err := harness.Create("C:/legacy/ws")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := harness.AppendUserMessage(legacy.ID, "旧消息"); err != nil {
		t.Fatal(err)
	}
	result, err := r.RunSync(context.Background(), RunRequest{SessionID: legacy.ID, Text: "新消息"})
	if err != nil {
		t.Fatalf("运行旧会话失败: %v", err)
	}
	reqs := p.Requests()
	if len(reqs) != 1 {
		t.Fatalf("应有 1 次请求: %d", len(reqs))
	}
	plainUsers := []string{}
	for _, msg := range reqs[0].Messages {
		if msg.Role == provider.RoleUser && !strings.Contains(msg.Content, "<system-reminder>") {
			plainUsers = append(plainUsers, msg.Content)
		}
	}
	if len(plainUsers) != 2 || plainUsers[0] != "旧消息" || plainUsers[1] != "新消息" {
		t.Fatalf("旧消息应一次性迁移进事件日志: %#v", reqs[0].Messages)
	}
	session, _ := harness.Load(result.SessionID)
	if len(session.Messages) != 3 {
		t.Fatalf("投影应包含旧消息、新消息与回复: %#v", session.Messages)
	}
}

func TestLoopWithRealToolsReadAndEdit(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := provider.Responses(
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "c2", Name: "edit_file", Arguments: `{"path":"a.txt","old":"hello","new":"world"}`}}},
		provider.Response{Content: "已修改为 world"},
	)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := DefaultConfig()
	cfg.Model = "test-model"
	r := NewRunner(p, event.NewStore(harness.SessionsDir()), agentctx.NewAssembler(), cfg)
	reg := tool.NewRegistry()
	if err := tools.RegisterAll(reg); err != nil {
		t.Fatal(err)
	}
	r.Tools = reg
	result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "把 hello 改成 world"})
	if err != nil {
		t.Fatalf("RunSync 失败: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(ws, "a.txt"))
	if string(raw) != "world\n" {
		t.Fatalf("文件内容应为 world: %q", string(raw))
	}
	reqs := p.Requests()
	if len(reqs) != 3 {
		t.Fatalf("应有 3 次模型请求，得到 %d", len(reqs))
	}
	if len(reqs[0].Tools) != 10 {
		t.Fatalf("首次请求应暴露 10 个工具，得到 %d", len(reqs[0].Tools))
	}
	// 第二次请求应包含 read_file 的工具结果
	foundReadResult := false
	for _, msg := range reqs[1].Messages {
		if msg.Role == provider.RoleTool && msg.ToolCallID == "c1" && strings.Contains(msg.Content, "1\thello") {
			foundReadResult = true
		}
	}
	if !foundReadResult {
		t.Fatalf("第二次上下文应包含 read_file 结果: %#v", reqs[1].Messages)
	}
	events, _ := r.Store.Read(result.SessionID)
	var results []event.Event
	for _, item := range events {
		if item.Type == event.ToolResult {
			results = append(results, item)
		}
	}
	if len(results) != 2 || !event.BoolDefault(results[0].Data, "ok", false) || !event.BoolDefault(results[1].Data, "ok", false) {
		t.Fatalf("两个工具调用都应成功: %#v", results)
	}
	session, _ := harness.Load(result.SessionID)
	foundCard := false
	for _, msg := range session.Messages {
		if msg.Role == "tool" && len(msg.Tools) == 1 && msg.Tools[0].Kind == "mod" && !msg.Tools[0].Failed {
			foundCard = true
		}
	}
	if !foundCard {
		t.Fatalf("投影应包含成功的工具卡片: %#v", session.Messages)
	}
}

func TestLoopAskUserPauses(t *testing.T) {
	p := provider.Responses(
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "ask_user", Arguments: `{"question":"继续吗？"}`}}},
		provider.Response{Content: "不应被调用"},
	)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := DefaultConfig()
	cfg.Model = "test-model"
	r := NewRunner(p, event.NewStore(harness.SessionsDir()), agentctx.NewAssembler(), cfg)
	reg := tool.NewRegistry()
	if err := tools.RegisterAll(reg); err != nil {
		t.Fatal(err)
	}
	r.Tools = reg
	result, err := r.RunSync(context.Background(), RunRequest{Workspace: t.TempDir(), Text: "开始"})
	if err != nil {
		t.Fatalf("ask_user 暂停不应视为错误: %v", err)
	}
	if len(p.Requests()) != 1 {
		t.Fatalf("ask_user 后不应继续调用模型，实际 %d 次", len(p.Requests()))
	}
	events, _ := r.Store.Read(result.SessionID)
	last := events[len(events)-1]
	if last.Type != event.TurnCompleted || event.String(last.Data, "reason") != "awaiting_user" {
		t.Fatalf("最后一个事件应为 awaiting_user 完成: %#v", last)
	}
}

func TestExploreSubagentIsolatedReadOnlyAndNoRecursion(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello from a.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store := event.NewStore(harness.SessionsDir())

	reg := tool.NewRegistry()
	if err := tools.RegisterAll(reg); err != nil {
		t.Fatal(err)
	}
	if err := subagent.RegisterTool(reg); err != nil {
		t.Fatal(err)
	}
	excluded := map[string]bool{"ask_user": true, "explore": true, "skill": true, "memory_recall": true}
	readonly := reg.Filtered(func(item *tool.Tool) bool {
		return item.ReadOnly && item.ConcurrencySafe && !excluded[item.Name]
	})
	for _, spec := range readonly.Specs() {
		if spec.Name == "write_file" || spec.Name == "edit_file" || spec.Name == "apply_patch" || spec.Name == "run_command" || spec.Name == "explore" {
			t.Fatalf("子代理工具集不应包含写/命令/explore: %s", spec.Name)
		}
	}

	p := provider.Responses(
		// 主代理：派发 Explore
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "ex1", Name: "explore", Arguments: `{"prompt":"查看 a.txt"}`}}},
		// 子代理：读取文件
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "cr1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
		// 子代理：尝试递归派发 Explore（应失败为 unknown_tool）
		provider.Response{ToolCalls: []provider.ToolCall{{ID: "ex2", Name: "explore", Arguments: `{"prompt":"递归"}`}}},
		// 子代理：最终报告
		provider.Response{Content: "子代理报告：a.txt 包含 hello from a.txt"},
		// 主代理：最终回复
		provider.Response{Content: "主代理完成"},
	)
	cfg := DefaultConfig()
	cfg.Model = "test-model"
	cfg.SubagentMaxSteps = 10
	r := NewRunner(p, store, agentctx.NewAssembler(), cfg)
	r.Tools = reg
	r.SubagentTools = readonly

	result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "探索仓库后总结"})
	if err != nil {
		t.Fatalf("主代理运行失败: %v", err)
	}
	events, _ := store.Read(result.SessionID)
	startedCount, completedCount := 0, 0
	var childID string
	var toolResultExplore *event.Event
	for index := range events {
		switch events[index].Type {
		case event.SubagentStarted:
			startedCount++
			childID = event.String(events[index].Data, "childSessionId")
		case event.SubagentCompleted:
			completedCount++
			if !event.BoolDefault(events[index].Data, "ok", false) {
				t.Fatalf("子代理应成功完成: %#v", events[index].Data)
			}
		case event.ToolResult:
			if event.String(events[index].Data, "toolCallId") == "ex1" {
				toolResultExplore = &events[index]
			}
		}
	}
	if startedCount != 1 || completedCount != 1 || childID == "" {
		t.Fatalf("父会话应有 1 次 subagent.started/completed（递归尝试不应新增）: starts=%d completes=%d child=%q", startedCount, completedCount, childID)
	}
	if toolResultExplore == nil || !event.BoolDefault(toolResultExplore.Data, "ok", false) ||
		!strings.Contains(event.String(toolResultExplore.Data, "render"), "子代理报告") {
		t.Fatalf("explore 工具结果应为子代理报告: %#v", toolResultExplore)
	}

	// 子代理独立事件日志：包含 read_file 成功结果与递归 explore 的 unknown_tool 错误
	childEvents, err := store.Read(childID)
	if err != nil {
		t.Fatalf("读取子代理事件日志失败: %v", err)
	}
	childReadOK, childExploreRejected := false, false
	for _, item := range childEvents {
		if item.Type == event.ToolResult {
			callID := event.String(item.Data, "toolCallId")
			ok := event.BoolDefault(item.Data, "ok", true)
			if callID == "cr1" && ok && strings.Contains(event.String(item.Data, "render"), "hello from a.txt") {
				childReadOK = true
			}
			if callID == "ex2" && !ok && event.String(item.Data, "errorCode") == "unknown_tool" {
				childExploreRejected = true
			}
		}
	}
	if !childReadOK || !childExploreRejected {
		t.Fatalf("子代理工具执行不符: readOK=%v exploreRejected=%v events=%v", childReadOK, childExploreRejected, childEvents)
	}

	// 请求顺序：主(explore) → 子(read_file) → 子(递归 explore) → 子(报告) → 主(最终)
	reqs := p.Requests()
	if len(reqs) != 5 {
		t.Fatalf("应有 5 次模型请求，得到 %d", len(reqs))
	}
	if reqs[0].System != agentctx.CoreSystemPrompt {
		t.Fatal("主代理应有完整 system")
	}
	// 子代理请求应隔离用户级上下文（ForSubagent：system 仅核心提示词）
	if reqs[1].System != agentctx.CoreSystemPrompt {
		t.Fatalf("子代理 system 应仅为核心提示词: %s", reqs[1].System)
	}
	// 子代理请求工具集不含 explore/写/命令
	for _, spec := range reqs[1].Tools {
		if spec.Name == "explore" || spec.Name == "write_file" || spec.Name == "run_command" {
			t.Fatalf("子代理暴露了禁止工具: %s", spec.Name)
		}
	}
	// 主代理最终请求：只包含 explore 报告，不包含子代理原始轨迹
	finalReq := reqs[4]
	foundExploreResult := false
	for _, msg := range finalReq.Messages {
		if msg.Role == provider.RoleTool && msg.ToolCallID == "ex1" && strings.Contains(msg.Content, "子代理报告") {
			foundExploreResult = true
		}
		if strings.Contains(msg.Content, "cr1") || strings.Contains(msg.Content, "1\thello from a.txt") {
			t.Fatalf("主代理上下文不应包含子代理原始轨迹: %#v", finalReq.Messages)
		}
	}
	if !foundExploreResult {
		t.Fatalf("主代理最终请求缺少 explore 报告: %#v", finalReq.Messages)
	}
	// 默认会话列表不包含子代理（没有 session.json）
	sessions, _ := harness.List()
	for _, session := range sessions {
		if strings.HasPrefix(session.ID, "sub-") {
			t.Fatalf("子代理不应出现在用户会话列表: %s", session.ID)
		}
	}
}

func TestPostTurnMemoryExtractionRulesAndHybrid(t *testing.T) {
	t.Run("rules_extract_pinned_and_dedupe", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		store := event.NewStore(harness.SessionsDir())
		p := provider.Responses(
			provider.Response{Content: "好的，以后用中文回答"},
			provider.Response{Content: "好的"},
		)
		cfg := DefaultConfig()
		cfg.Model = "test-model"
		r := NewRunner(p, store, agentctx.NewAssembler(), cfg)
		first, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "记住：以后回答都用中文。"})
		if err != nil {
			t.Fatal(err)
		}
		r.WaitBackground()
		entries, warnings := memory.Load(ws)
		if len(warnings) != 0 {
			t.Fatalf("不应有警告: %v", warnings)
		}
		if len(entries) != 1 || entries[0].Body != "以后回答都用中文" || !entries[0].Pinned || entries[0].Source != "rule" ||
			entries[0].SourceSession != first.SessionID || entries[0].Type != "user" {
			t.Fatalf("规则提取记忆不符: %#v", entries)
		}
		events, _ := store.Read(first.SessionID)
		savedCount, dreamed := 0, false
		for _, item := range events {
			if item.Type == event.MemorySaved {
				savedCount++
				if event.String(item.Data, "source") != "rule" || event.String(item.Data, "scope") != "user" {
					t.Fatalf("memory.saved 事件字段不符: %#v", item.Data)
				}
			}
			if item.Type == event.MemoryDreamed {
				dreamed = true
			}
		}
		if savedCount != 1 || !dreamed {
			t.Fatalf("应写入 1 次 memory.saved 与 memory.dreamed: saved=%d dreamed=%v", savedCount, dreamed)
		}
		// 第二轮相同提示：去重不重复写入，不新增 memory.saved
		if _, err := r.RunSync(context.Background(), RunRequest{SessionID: first.SessionID, Text: "记住：以后回答都用中文。"}); err != nil {
			t.Fatal(err)
		}
		r.WaitBackground()
		entries, _ = memory.Load(ws)
		if len(entries) != 1 {
			t.Fatalf("重复提示不应重复保存: %#v", entries)
		}
		events, _ = store.Read(first.SessionID)
		savedCount = 0
		for _, item := range events {
			if item.Type == event.MemorySaved {
				savedCount++
			}
		}
		if savedCount != 1 {
			t.Fatalf("重复提取不应再发 memory.saved: %d", savedCount)
		}
	})

	t.Run("hybrid_model_fallback", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		store := event.NewStore(harness.SessionsDir())
		p := provider.Responses(
			provider.Response{Content: "ok"},
			provider.Response{Content: `{"memories":[{"name":"回答风格","description":"偏好简洁","content":"回答保持简洁直接","type":"user","pinned":false,"confidence":0.9}]}`},
		)
		cfg := DefaultConfig()
		cfg.Model = "test-model"
		cfg.MemoryExtractMode = "hybrid"
		cfg.MemoryDreamInterval = -1 // 关闭自动 dream（本用例只验证提取）
		r := NewRunner(p, store, agentctx.NewAssembler(), cfg)
		result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "I have a strong preference for concise answers"})
		if err != nil {
			t.Fatal(err)
		}
		r.WaitBackground()
		entries, _ := memory.Load(ws)
		if len(entries) != 1 || entries[0].Source != "model" || entries[0].Body != "回答保持简洁直接" || entries[0].Pinned {
			t.Fatalf("hybrid 模型提取失败: %#v", entries)
		}
		reqs := p.Requests()
		if len(reqs) != 2 || reqs[1].Model != "test-model" || !strings.Contains(reqs[1].System, "长期记住") {
			t.Fatalf("hybrid 应调用模型提取: %#v", reqs)
		}
		events, _ := store.Read(result.SessionID)
		foundSaved := false
		for _, item := range events {
			if item.Type == event.MemorySaved && event.String(item.Data, "source") == "model" {
				foundSaved = true
			}
			if item.Type == event.MemoryDreamed {
				t.Fatal("关闭自动 dream 后不应产生 memory.dreamed")
			}
		}
		if !foundSaved {
			t.Fatal("应记录 model 来源的 memory.saved 事件")
		}
	})

	t.Run("normal_turn_without_cue_skips_extraction", func(t *testing.T) {
		ws := t.TempDir()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		store := event.NewStore(harness.SessionsDir())
		p := provider.Responses(provider.Response{Content: "done"})
		cfg := DefaultConfig()
		cfg.Model = "test-model"
		cfg.MemoryExtractMode = "hybrid" // 即使 hybrid，无提示词也不应触发
		r := NewRunner(p, store, agentctx.NewAssembler(), cfg)
		if _, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "帮我读一下 README"}); err != nil {
			t.Fatal(err)
		}
		r.WaitBackground()
		entries, _ := memory.Load(ws)
		if len(entries) != 0 || len(p.Requests()) != 1 {
			t.Fatalf("无记忆提示时不应提取或调用额外模型: entries=%#v requests=%d", entries, len(p.Requests()))
		}
	})
}

func TestRunSyncReasoningEventsAndProjection(t *testing.T) {
	p := provider.Responses(
		provider.Response{Reasoning: "先分析", ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
		provider.Response{Reasoning: "再总结", Content: "最终结论"},
	)
	r, ws := setupRunner(t, p, DefaultConfig())
	result, err := r.RunSync(context.Background(), RunRequest{Workspace: ws, Text: "想一想"})
	if err != nil {
		t.Fatalf("RunSync 失败: %v", err)
	}
	events, err := r.Store.Read(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	var reasoning strings.Builder
	responses := make([]event.Event, 0, 2)
	for _, item := range events {
		switch item.Type {
		case event.ModelReasoningDelta:
			reasoning.WriteString(event.String(item.Data, "text"))
		case event.ModelResponse:
			responses = append(responses, item)
		}
	}
	if reasoning.String() != "先分析再总结" {
		t.Fatalf("reasoning 增量聚合不符: %q（事件 %v）", reasoning.String(), eventTypes(events))
	}
	if len(responses) != 2 {
		t.Fatalf("应有 2 个 model.response，得到 %d", len(responses))
	}
	if event.String(responses[0].Data, "reasoning") != "先分析" || event.String(responses[1].Data, "reasoning") != "再总结" {
		t.Fatalf("model.response reasoning 不符: %#v / %#v", responses[0].Data, responses[1].Data)
	}
	if event.String(responses[1].Data, "text") != "最终结论" {
		t.Fatalf("最终结论文本不符: %#v", responses[1].Data)
	}
	if !event.BoolDefault(responses[0].Data, "reasoningStreamed", false) {
		t.Fatalf("第一步应标记 reasoningStreamed: %#v", responses[0].Data)
	}
	session, err := harness.Load(result.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	var intermediate, final *harness.Message
	for index := range session.Messages {
		msg := &session.Messages[index]
		if msg.Role != "assistant" {
			continue
		}
		if msg.Intermediate {
			intermediate = msg
		} else if msg.Text == "最终结论" {
			final = msg
		}
	}
	if intermediate == nil || intermediate.Reasoning != "先分析" || intermediate.Text != "" {
		t.Fatalf("中间步骤投影不符: %#v", session.Messages)
	}
	if final == nil || final.Reasoning != "再总结" || final.Text != "最终结论" {
		t.Fatalf("结论步骤投影不符: %#v", session.Messages)
	}
}
