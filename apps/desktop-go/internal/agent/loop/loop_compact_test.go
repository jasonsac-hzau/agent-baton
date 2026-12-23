package loop_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/compact"
	agentctx "baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/loop"
	"baton/internal/agent/provider"
	"baton/internal/harness"
)

func isoHome(t *testing.T) { t.Helper() }

func setupIntegration(t *testing.T, ws string) *event.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return event.NewStore(harness.SessionsDir())
}

func estimateInitial(t *testing.T, store *event.Store, sid, ws, newText string, now time.Time) int {
	t.Helper()
	events, err := store.Read(sid)
	if err != nil {
		t.Fatal(err)
	}
	sim := append([]event.Event{}, events...)
	sim = append(sim, event.New(10000, "", event.UserMessage, map[string]any{"text": newText}))
	a := agentctx.NewAssembler()
	a.DisableGit = true
	a.Now = func() time.Time { return now }
	prompt, err := a.Build(agentctx.BuildInput{
		Events: sim, Workspace: ws, Mode: "guarded", Model: "test-model", Now: now,
		Tools: []provider.ToolSpec{{Name: "read_file", Description: "read"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return prompt.EstimatedTokens
}

func TestLoopTriggersSummaryCompactionBeforeModelCall(t *testing.T) {
	ws := t.TempDir()
	store := setupIntegration(t, ws)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	session, err := harness.Create(ws)
	if err != nil {
		t.Fatal(err)
	}
	oldUser := strings.Repeat("旧内容 ", 80)
	oldAnswer := strings.Repeat("旧回答 ", 80)
	if _, err := store.Append(session.ID, "", event.UserMessage, map[string]any{"text": oldUser}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(session.ID, "", event.ModelResponse, map[string]any{"text": oldAnswer}); err != nil {
		t.Fatal(err)
	}

	mainP := provider.Responses(provider.Response{Content: "最终回复"})
	summaryP := provider.Responses(provider.Response{Content: "压缩摘要：旧讨论完成，下一步继续。"})
	cfg := loop.DefaultConfig()
	cfg.Model = "test-model"
	cfg.Now = func() time.Time { return now }
	cfg.MaxOutputTokens = 100
	est := estimateInitial(t, store, session.ID, ws, "最新问题", now)
	neededUsable := int(float64(est) / 0.85)
	cfg.ContextWindow = int((float64(neededUsable)+float64(cfg.MaxOutputTokens))/0.97) + 4
	usable := cfg.UsableTokens()
	ratio := float64(est) / float64(usable)
	if ratio < 0.8 || ratio >= 0.9 {
		t.Fatalf("测试前提：初始 u 应在 [0.8,0.9)，est=%d usable=%d u=%.3f", est, usable, ratio)
	}

	assembler := agentctx.NewAssembler()
	assembler.DisableGit = true
	assembler.Now = func() time.Time { return now }
	runner := loop.NewRunner(mainP, store, assembler, cfg)
	runner.Compactor = compact.NewEngine(store, summaryP, compact.DefaultConfig())

	result, err := runner.RunSync(context.Background(), loop.RunRequest{SessionID: session.ID, Text: "最新问题"})
	if err != nil {
		t.Fatalf("RunSync 失败: %v", err)
	}
	if len(summaryP.Requests()) != 1 {
		t.Fatalf("应调用摘要模型 1 次，得到 %d", len(summaryP.Requests()))
	}
	if len(mainP.Requests()) != 1 {
		t.Fatalf("压缩后应只调用主模型 1 次，得到 %d", len(mainP.Requests()))
	}
	events, _ := store.Read(result.SessionID)
	sawSummary, sawCompactBeforeModel := false, false
	modelReqAfterSummary := false
	for _, item := range events {
		switch item.Type {
		case event.ContextSummary:
			sawSummary = true
			sawCompactBeforeModel = true
		case event.ModelRequest:
			if sawCompactBeforeModel {
				modelReqAfterSummary = true
				if event.Int64(item.Data, "epoch") != 1 {
					t.Fatalf("压缩后 model.request 的 epoch 应为 1: %#v", item.Data)
				}
			}
		case event.TurnCompleted:
			// ok
		case event.TurnFailed:
			t.Fatalf("不应有 turn.failed: %#v", item.Data)
		}
	}
	if !sawSummary || !modelReqAfterSummary {
		t.Fatalf("摘要应在模型调用前完成: summary=%v modelReqAfter=%v", sawSummary, modelReqAfterSummary)
	}
	req := mainP.Requests()[0]
	if len(req.Messages) < 2 || !strings.Contains(req.Messages[0].Content, "<compacted-summary>") ||
		!strings.Contains(req.Messages[0].Content, "压缩摘要") {
		t.Fatalf("主模型请求应以摘要消息开头: %#v", req.Messages)
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleUser || last.Content != "最新问题" {
		t.Fatalf("最后一条消息应为最新用户输入: %#v", req.Messages)
	}
}

func TestLoopRecoversFromProviderContextOverflow(t *testing.T) {
	ws := t.TempDir()
	store := setupIntegration(t, ws)
	session, err := harness.Create(ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(session.ID, "", event.UserMessage, map[string]any{"text": "旧的用户消息内容"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(session.ID, "", event.ModelResponse, map[string]any{"text": "旧的助手回复内容"}); err != nil {
		t.Fatal(err)
	}
	mainP := provider.NewScripted(
		provider.ScriptStep{Err: &provider.APIError{Status: 400, Message: "maximum context length exceeded", ContextFull: true}},
		provider.ScriptStep{Response: provider.Response{Content: "恢复后回复"}},
	)
	cfg := loop.DefaultConfig()
	cfg.Model = "test-model"
	assembler := agentctx.NewAssembler()
	assembler.DisableGit = true
	runner := loop.NewRunner(mainP, store, assembler, cfg)
	runner.Compactor = compact.NewEngine(store, nil, compact.DefaultConfig())

	result, err := runner.RunSync(context.Background(), loop.RunRequest{SessionID: session.ID, Text: "最新问题"})
	if err != nil {
		t.Fatalf("溢出恢复后应成功: %v", err)
	}
	if len(mainP.Requests()) != 2 {
		t.Fatalf("应在溢出恢复后重试一次主模型: %d", len(mainP.Requests()))
	}
	events, _ := store.Read(result.SessionID)
	sawTrim, sawCompleted, sawFailed := false, false, false
	for _, item := range events {
		switch item.Type {
		case event.ContextTrim:
			sawTrim = true
			if event.Int64(item.Data, "droppedItems") < 1 {
				t.Fatalf("强制 trim 应真实丢弃旧消息: %#v", item.Data)
			}
		case event.TurnCompleted:
			sawCompleted = true
		case event.TurnFailed:
			sawFailed = true
		}
	}
	if !sawTrim || !sawCompleted || sawFailed {
		t.Fatalf("溢出恢复事件不符: trim=%v completed=%v failed=%v", sawTrim, sawCompleted, sawFailed)
	}
	second := mainP.Requests()[1]
	for _, msg := range second.Messages {
		if strings.Contains(msg.Content, "旧的用户消息内容") {
			t.Fatalf("重试请求不应再包含被 trim 的旧消息: %#v", second.Messages)
		}
	}
	foundLatest := false
	for _, msg := range second.Messages {
		if msg.Role == provider.RoleUser && msg.Content == "最新问题" {
			foundLatest = true
		}
	}
	if !foundLatest {
		t.Fatalf("重试请求应保留最新问题: %#v", second.Messages)
	}
}
