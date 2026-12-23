package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"baton/internal/agent/compact"
	"baton/internal/agent/event"
	"baton/internal/agent/provider"
	"baton/internal/harness"
)

type statusRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *statusRecorder) Header() http.Header { return r.header }
func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}
func (r *statusRecorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(data)
}
func (r *statusRecorder) Flush() {}

func setupAgentServer(t *testing.T, steps ...provider.ScriptStep) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BATON_HARNESS_MODEL", "")
	t.Setenv("BATON_HARNESS_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("BATON_HARNESS_BASE_URL", "")
	ws := filepath.Join(root, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, t.TempDir())
	res, _ := doJSON(t, srv, http.MethodPost, "/api/v1/workspaces", map[string]any{"path": ws})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("纳管工作区失败: %d", res.StatusCode)
	}
	srv.Agent.Provider = provider.NewScripted(steps...)
	srv.Agent.Config.Model = "test-model"
	return srv, ws
}

func TestHarnessAgentRunEventsProjectionUsage(t *testing.T) {
	srv, ws := setupAgentServer(t, provider.ScriptStep{Response: provider.Response{
		Content: "这是助手回复", Usage: provider.Usage{InputTokens: 30, CachedInputTokens: 10, OutputTokens: 7, TotalTokens: 37},
	}})

	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{
		"workspace": ws, "text": "帮我看看项目",
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	turnID, _ := body["turnId"].(string)
	if sessionID == "" || turnID == "" || body["ok"] != true {
		t.Fatalf("run 响应不符: %#v", body)
	}
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatalf("等待 turn 失败: %v", err)
	}

	// 事件流（JSON since=0）
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/events?sessionId="+sessionID+"&since=0", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("events 失败: %d", res.StatusCode)
	}
	var eventsPayload HarnessEventsPayload
	if err := json.NewDecoder(res.Body).Decode(&eventsPayload); err != nil {
		t.Fatal(err)
	}
	if !eventsPayload.OK || eventsPayload.SessionID != sessionID || len(eventsPayload.Events) < 6 {
		t.Fatalf("events 响应不符: %#v", eventsPayload)
	}
	foundResponse, foundDelta, foundComplete := false, false, false
	userMessages := 0
	for _, item := range eventsPayload.Events {
		switch item.Type {
		case event.ModelResponse:
			foundResponse = true
			if event.String(item.Data, "text") != "这是助手回复" {
				t.Fatalf("model.response 文本不符: %#v", item.Data)
			}
		case event.ModelDelta:
			foundDelta = true
		case event.TurnCompleted:
			foundComplete = true
		case event.UserMessage:
			userMessages++
			if event.String(item.Data, "text") != "帮我看看项目" {
				t.Fatalf("不应有低水位提醒等额外用户消息: %#v", item.Data)
			}
		}
	}
	if userMessages != 1 {
		t.Fatalf("应只有 1 条用户消息，得到 %d", userMessages)
	}
	if !foundResponse || !foundDelta || !foundComplete {
		t.Fatalf("缺少关键事件: %#v", eventsPayload.Events)
	}
	if eventsPayload.Usage.InputTokens != 30 || eventsPayload.Usage.OutputTokens != 7 || eventsPayload.Usage.TurnCount != 1 {
		t.Fatalf("events usage 不符: %#v", eventsPayload.Usage)
	}
	if eventsPayload.Active {
		t.Fatal("完成后 active 应为 false")
	}

	// 增量 since
	last := eventsPayload.LastSeq
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/events?sessionId="+sessionID+"&since="+itoaTest(last), "test-token")
	var incremental HarnessEventsPayload
	if err := json.NewDecoder(res.Body).Decode(&incremental); err != nil {
		t.Fatal(err)
	}
	if len(incremental.Events) != 0 || incremental.LastSeq != last {
		t.Fatalf("since=lastSeq 应无新事件: %#v", incremental)
	}

	// 旧消息接口投影
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/messages?id="+sessionID, "test-token")
	var detail HarnessSessionPayload
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Session.Messages) != 2 || detail.Session.Messages[0].Role != "user" ||
		detail.Session.Messages[1].Role != "assistant" || detail.Session.Messages[1].Text != "这是助手回复" {
		t.Fatalf("会话投影不符: %#v", detail.Session.Messages)
	}
	if detail.Session.Title != "帮我看看项目" || detail.Session.Preview == "" {
		t.Fatalf("标题/预览未更新: %#v", detail.Session)
	}

	// 列表里可见
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("列表失败: %d", res.StatusCode)
	}

	// usage 接口
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/usage?sessionId="+sessionID, "test-token")
	var usagePayload HarnessUsagePayload
	if err := json.NewDecoder(res.Body).Decode(&usagePayload); err != nil {
		t.Fatal(err)
	}
	if usagePayload.Usage.TotalTokens != 37 || usagePayload.Usage.Requests != 1 || usagePayload.Active {
		t.Fatalf("usage 接口不符: %#v", usagePayload)
	}

	// 参数/错误分支
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"sessionId": sessionID, "text": "   "})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("空文本应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": filepath.Join(t.TempDir(), "unregistered"), "text": "hi"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("未纳管工作区应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/events?sessionId=missing", "test-token")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("未知会话 events 应 404，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"sessionId": "missing", "text": "hi"})
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("未知会话 run 应 404，得到 %d", res.StatusCode)
	}
	if got := do(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", ""); got.StatusCode == http.StatusMethodNotAllowed || got.StatusCode == http.StatusOK {
		t.Fatalf("空 body POST run 不应成功: %d", got.StatusCode)
	}
}

func itoaTest(value int64) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestHarnessAgentCancelAndInput(t *testing.T) {
	srv, ws := setupAgentServer(t,
		provider.ScriptStep{Delay: 3 * time.Second, Response: provider.Response{Content: "late"}},
	)
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "slow"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	turnID, _ := body["turnId"].(string)

	// 等 model.request 出现后取消
	deadline := time.Now().Add(2 * time.Second)
	for {
		events, _ := srv.Agent.Store.Read(sessionID)
		ready := false
		for _, item := range events {
			if item.Type == event.ModelRequest {
				ready = true
			}
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待 model.request 超时")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// 并发 run 应 409
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"sessionId": sessionID, "text": "second"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("并发 run 应 409，得到 %d", res.StatusCode)
	}

	res, cancelled := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/cancel", map[string]any{"sessionId": sessionID, "turnId": turnID})
	if res.StatusCode != http.StatusOK || cancelled["ok"] != true {
		t.Fatalf("取消失败: %d %#v", res.StatusCode, cancelled)
	}
	_ = srv.Agent.Wait(sessionID)
	events, _ := srv.Agent.Store.Read(sessionID)
	aborted := false
	for _, item := range events {
		if item.Type == event.TurnAborted {
			aborted = true
		}
	}
	if !aborted {
		t.Fatal("取消后应有 turn.aborted")
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/cancel", map[string]any{"sessionId": sessionID, "turnId": turnID})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("空闲取消应 409，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/input", map[string]any{"sessionId": sessionID, "text": "x", "kind": "steer"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("空闲 steer 应 409，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/input", map[string]any{"sessionId": sessionID, "text": "  ", "kind": "followup"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("空输入应 400，得到 %d", res.StatusCode)
	}
}

func TestHarnessAgentIdleFollowupStartsTurn(t *testing.T) {
	srv, ws := setupAgentServer(t,
		provider.ScriptStep{Response: provider.Response{Content: "第一轮"}},
		provider.ScriptStep{Response: provider.Response{Content: "第二轮"}},
	)
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "第一问"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d", res.StatusCode)
	}
	sessionID, _ := body["sessionId"].(string)
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatal(err)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/input", map[string]any{"sessionId": sessionID, "text": "第二问", "kind": "followup"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("空闲 followup 应启动新 turn，得到 %d", res.StatusCode)
	}
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatal(err)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	starts, completes, responses := 0, 0, 0
	for _, item := range events {
		switch item.Type {
		case event.TurnStarted:
			starts++
		case event.TurnCompleted:
			completes++
		case event.ModelResponse:
			responses++
		}
	}
	if starts != 2 || completes != 2 || responses != 2 {
		t.Fatalf("应有 2 个 turn: starts=%d completes=%d responses=%d", starts, completes, responses)
	}
}

func TestHarnessAgentEventsSSE(t *testing.T) {
	srv, ws := setupAgentServer(t, provider.ScriptStep{Delay: 60 * time.Millisecond, Response: provider.Response{Content: "流式回复内容"}})
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "hi"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d", res.StatusCode)
	}
	sessionID, _ := body["sessionId"].(string)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.baseURL()+"/api/v1/harness/sessions/events?sessionId="+sessionID+"&since=0&follow=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE 连接失败: %v", err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK || !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE 响应头不符: %d %s", stream.StatusCode, stream.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(stream.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	sawResponse, sawCompleted := false, false
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var item event.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &item); err != nil {
			t.Fatalf("SSE 事件解析失败: %v (%s)", err, line)
		}
		if item.Type == event.ModelResponse {
			sawResponse = true
			if event.String(item.Data, "text") != "流式回复内容" {
				t.Fatalf("SSE model.response 不符: %#v", item.Data)
			}
		}
		if item.Type == event.TurnCompleted {
			sawCompleted = true
			break
		}
	}
	if !sawResponse || !sawCompleted {
		t.Fatalf("SSE 未收到完整事件序列: response=%v completed=%v", sawResponse, sawCompleted)
	}
	// 取消上下文应让服务端 SSE handler 退出
	_ = srv.Agent.Wait(sessionID)
}

func TestHarnessAgentNotConfigured(t *testing.T) {
	srv, ws := setupAgentServer(t) // 无脚本步骤，provider 由 setupAgentServer 注入；先置空
	srv.Agent.Provider = nil
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "hi"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("未配置模型应 400，得到 %d %#v", res.StatusCode, body)
	}
	msg, _ := body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "未配置模型") {
		t.Fatalf("错误提示不符: %q", msg)
	}
}

func TestHarnessAgentAssetHandlerDispatch(t *testing.T) {
	srv, ws := setupAgentServer(t, provider.ScriptStep{Response: provider.Response{Content: "desktop ok"}})
	handler := NewAssetHandler(srv.Service, t.TempDir())
	// 通过 AssetHandler 启动 run（桌面端同源 HTTP，不带 token）
	body := strings.NewReader(`{"workspace":"` + strings.ReplaceAll(ws, `\`, `\\`) + `","text":"desktop hi"}`)
	req, _ := http.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/harness/sessions/run", body)
	req.Header.Set("Content-Type", "application/json")
	rec := &statusRecorder{header: http.Header{}}
	handler.ServeHTTP(rec, req)
	if rec.status != http.StatusOK {
		t.Fatalf("AssetHandler run 失败: %d %s", rec.status, rec.body.String())
	}
	var payload HarnessRunPayload
	if err := json.Unmarshal(rec.body.Bytes(), &payload); err != nil || payload.SessionID == "" {
		t.Fatalf("响应解析失败: %s %v", rec.body.String(), err)
	}
	if err := srv.Agent.Wait(payload.SessionID); err != nil {
		t.Fatal(err)
	}
	fsReq, _ := http.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/harness/sessions/usage?sessionId="+payload.SessionID, nil)
	fsRec := &statusRecorder{header: http.Header{}}
	handler.ServeHTTP(fsRec, fsReq)
	if fsRec.status != http.StatusOK {
		t.Fatalf("AssetHandler usage 失败: %d", fsRec.status)
	}
}

func waitForEvent(t *testing.T, srv *Server, sessionID string, typ event.Type, timeout time.Duration) event.Event {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		events, _ := srv.Agent.Store.Read(sessionID)
		for _, item := range events {
			if item.Type == typ {
				return item
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待事件 %s 超时", typ)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHarnessAgentApprovalAPIAllowAndReject(t *testing.T) {
	t.Run("allow_once_executes_command", func(t *testing.T) {
		srv, ws := setupAgentServer(t,
			provider.ScriptStep{Response: provider.Response{ToolCalls: []provider.ToolCall{{ID: "rc1", Name: "run_command", Arguments: `{"command":"git --version"}`}}}},
			provider.ScriptStep{Response: provider.Response{Content: "审批后完成"}},
		)
		res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "检查 git 版本"})
		if res.StatusCode != http.StatusOK {
			t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
		}
		sessionID, _ := body["sessionId"].(string)
		requested := waitForEvent(t, srv, sessionID, event.ToolApprovalRequest, 2*time.Second)
		approvalID := event.String(requested.Data, "approvalId")
		if approvalID == "" || event.String(requested.Data, "tool") != "run_command" || event.String(requested.Data, "command") != "git --version" {
			t.Fatalf("审批请求事件不完整: %#v", requested.Data)
		}
		if event.String(requested.Data, "risk") == "" || event.String(requested.Data, "expiresAt") == "" {
			t.Fatalf("审批事件缺少 risk/expiresAt: %#v", requested.Data)
		}
		// 等待期间事件 JSON 里 active=true，且没有 tool.result
		res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/events?sessionId="+sessionID, "test-token")
		var eventsPayload HarnessEventsPayload
		if err := json.NewDecoder(res.Body).Decode(&eventsPayload); err != nil {
			t.Fatal(err)
		}
		if !eventsPayload.Active {
			t.Fatal("等待审批时 active 应为 true")
		}
		// 错误 session / 非法 decision / 不存在审批
		res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/approvals", map[string]any{"sessionId": "other", "approvalId": approvalID, "decision": "allowed-once"})
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("session 不匹配应 409，得到 %d", res.StatusCode)
		}
		res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/approvals", map[string]any{"sessionId": sessionID, "approvalId": approvalID, "decision": "maybe"})
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法 decision 应 400，得到 %d", res.StatusCode)
		}
		res, payload := doJSON(t, srv, http.MethodPost, "/api/v1/harness/approvals", map[string]any{"sessionId": sessionID, "approvalId": approvalID, "decision": "allowed-once"})
		if res.StatusCode != http.StatusOK || payload["decision"] != "allowed-once" {
			t.Fatalf("审批提交失败: %d %#v", res.StatusCode, payload)
		}
		// 重复提交应 409
		res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/approvals", map[string]any{"sessionId": sessionID, "approvalId": approvalID, "decision": "allowed-once"})
		if res.StatusCode != http.StatusConflict {
			t.Fatalf("重复审批应 409，得到 %d", res.StatusCode)
		}
		if err := srv.Agent.Wait(sessionID); err != nil {
			t.Fatalf("等待 turn 失败: %v", err)
		}
		events, _ := srv.Agent.Store.Read(sessionID)
		sawResolved, sawFinal, sawError := false, false, false
		for _, item := range events {
			switch item.Type {
			case event.ToolApprovalResolved:
				if event.String(item.Data, "approvalId") == approvalID && event.String(item.Data, "decision") == "allowed-once" {
					sawResolved = true
				}
			case event.ModelResponse:
				if event.String(item.Data, "text") == "审批后完成" {
					sawFinal = true
				}
			case event.TurnFailed:
				sawError = true
			}
		}
		if !sawResolved || !sawFinal || sawError {
			t.Fatalf("审批允许后事件不符: resolved=%v final=%v failed=%v", sawResolved, sawFinal, sawError)
		}
	})

	t.Run("reject_blocks_command", func(t *testing.T) {
		srv, ws := setupAgentServer(t,
			provider.ScriptStep{Response: provider.Response{ToolCalls: []provider.ToolCall{{ID: "rc1", Name: "run_command", Arguments: `{"command":"git --version"}`}}}},
			provider.ScriptStep{Response: provider.Response{Content: "已取消执行"}},
		)
		res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "检查 git 版本"})
		if res.StatusCode != http.StatusOK {
			t.Fatalf("run 失败: %d", res.StatusCode)
		}
		sessionID, _ := body["sessionId"].(string)
		requested := waitForEvent(t, srv, sessionID, event.ToolApprovalRequest, 2*time.Second)
		approvalID := event.String(requested.Data, "approvalId")
		res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/approvals", map[string]any{"sessionId": sessionID, "approvalId": approvalID, "decision": "rejected"})
		if res.StatusCode != http.StatusOK {
			t.Fatalf("拒绝审批提交失败: %d", res.StatusCode)
		}
		if err := srv.Agent.Wait(sessionID); err != nil {
			t.Fatalf("等待 turn 失败: %v", err)
		}
		events, _ := srv.Agent.Store.Read(sessionID)
		var resultEvent *event.Event
		for index := range events {
			if events[index].Type == event.ToolResult && event.String(events[index].Data, "toolCallId") == "rc1" {
				resultEvent = &events[index]
			}
		}
		if resultEvent == nil || event.BoolDefault(resultEvent.Data, "ok", true) || event.String(resultEvent.Data, "errorCode") != "approval_rejected" {
			t.Fatalf("拒绝后工具结果应为 approval_rejected: %#v", resultEvent)
		}
		if event.String(resultEvent.Data, "render") == "" || !strings.Contains(event.String(resultEvent.Data, "render"), "拒绝") {
			t.Fatalf("工具结果应告知模型被拒绝: %#v", resultEvent.Data)
		}
	})
}

func TestHarnessAgentOpenAICompatibleEndToEnd(t *testing.T) {
	var mu sync.Mutex
	requests := make([]map[string]any, 0, 2)
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("模型请求路径不符: %s", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		requests = append(requests, body)
		index := len(requests)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if index == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_read","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":10,"total_tokens":60}}`+"\n\n")
		} else {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"读取完成：hello"},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":80,"completion_tokens":8,"total_tokens":88}}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer llm.Close()

	srv, ws := setupAgentServer(t)
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := provider.NewOpenAI(provider.OpenAIConfig{BaseURL: llm.URL, APIKey: "k", Model: "mock-model"})
	srv.Agent.Provider = p
	srv.Agent.Compactor = compact.NewEngine(srv.Agent.Store, p, compact.DefaultConfig())
	srv.Agent.Config.Model = "mock-model"

	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "读取 a.txt"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatalf("运行失败: %v", err)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	toolOK, completed := false, false
	var finalText string
	for _, item := range events {
		switch item.Type {
		case event.ToolResult:
			if event.String(item.Data, "name") == "read_file" && event.BoolDefault(item.Data, "ok", false) &&
				strings.Contains(event.String(item.Data, "render"), "1\thello") {
				toolOK = true
			}
		case event.ModelResponse:
			if text := event.String(item.Data, "text"); text != "" {
				finalText = text
			}
		case event.TurnCompleted:
			completed = true
		}
	}
	if !toolOK || !completed || finalText != "读取完成：hello" {
		t.Fatalf("端到端结果不符: toolOK=%v completed=%v final=%q", toolOK, completed, finalText)
	}
	mu.Lock()
	count := len(requests)
	var secondMessages []any
	if count >= 2 {
		secondMessages, _ = requests[1]["messages"].([]any)
	}
	mu.Unlock()
	if count != 2 {
		t.Fatalf("模型应被调用 2 次，得到 %d", count)
	}
	sawTool := false
	for _, item := range secondMessages {
		obj, _ := item.(map[string]any)
		if obj["role"] == "tool" && strings.Contains(fmt.Sprint(obj["content"]), "1\thello") {
			sawTool = true
		}
	}
	if !sawTool {
		t.Fatalf("第二次模型请求应包含 read_file 工具结果: %#v", secondMessages)
	}
	session, _ := harness.Load(sessionID)
	if len(session.Messages) < 3 {
		t.Fatalf("会话投影应包含用户/工具/助手消息: %#v", session.Messages)
	}
}
