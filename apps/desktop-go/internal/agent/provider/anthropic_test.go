package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRateLimitHeaderParsing(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	headers := http.Header{}
	headers.Set("x-codex-plan-type", "plus")
	headers.Set("x-codex-primary-used-percent", "42.5")
	headers.Set("x-codex-primary-window-minutes", "300")
	headers.Set("x-codex-primary-resets-in-seconds", "120")
	headers.Set("x-codex-secondary-used-percent", "10")
	headers.Set("x-codex-secondary-window-minutes", "10080")
	headers.Set("x-codex-secondary-resets-at", fmt.Sprint(now.Unix()+3600))
	headers.Set("x-codex-credits-balance", "12.5")
	limits := ParseRateLimits(headers, now)
	if limits == nil || !limits.IsSubscription || limits.PlanType != "plus" || limits.Primary == nil || limits.Secondary == nil {
		t.Fatalf("解析结果不符: %#v", limits)
	}
	if limits.Primary.UsedPercent != 42.5 || limits.Primary.WindowMinutes != 300 || limits.Primary.ResetsAt != now.Unix()+120 {
		t.Fatalf("primary 不符: %#v", limits.Primary)
	}
	if limits.Secondary.ResetsAt != now.Unix()+3600 || limits.CreditsBalance != "12.5" {
		t.Fatalf("secondary/credits 不符: %#v", limits)
	}
	if reset, ok := limits.NextResetAt(now); !ok || reset != now.Unix()+120 {
		t.Fatalf("NextResetAt 应取最近的 primary: %d %v", reset, ok)
	}
	if ParseRateLimits(http.Header{}, now) != nil {
		t.Fatal("无相关响应头应返回 nil")
	}
	if ParseRateLimits(nil, now) != nil {
		t.Fatal("nil 头应返回 nil")
	}
}

func TestQuotaResetAndRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC) // 北京时间 18:00
	msg := "[1308][您的限额将在 2026-10-15 18:50:42 重置。][20261015175300]"
	at, ok := ParseQuotaResetAt(msg, now)
	if !ok || at.UTC().Format(time.RFC3339) != "2026-10-15T10:50:42Z" {
		t.Fatalf("配额重置时间解析不符: %v %v", at, ok)
	}
	if _, ok := ParseQuotaResetAt("额度不足，请充值", now); ok {
		t.Fatal("没有重置词不应解析")
	}
	if _, ok := ParseQuotaResetAt("reset at 2030-01-01 00:00:00", now); ok {
		t.Fatal("超出 35 天窗口应忽略")
	}
	if at, ok := ParseQuotaResetAt("limit exhausted; reset at 2026-10-15T11:00:00Z", now); !ok || at.UTC().Format(time.RFC3339) != "2026-10-15T11:00:00Z" {
		t.Fatalf("RFC3339 重置时间解析失败: %v %v", at, ok)
	}
	if at, ok := ParseRetryAfter("120", now); !ok || at.Sub(now) != 120*time.Second {
		t.Fatalf("Retry-After 秒数解析失败: %v %v", at, ok)
	}
	if _, ok := ParseRetryAfter("not-a-date", now); ok {
		t.Fatal("非法 Retry-After 应忽略")
	}
	httpDate := now.Add(90 * time.Second).Format(http.TimeFormat)
	if at, ok := ParseRetryAfter(httpDate, now); !ok || at.Unix() != now.Add(90*time.Second).Unix() {
		t.Fatalf("Retry-After HTTP 日期解析失败: %v %v", at, ok)
	}
}

func TestOpenAIRateLimitsAndQuotaResetErrors(t *testing.T) {
	now := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			if strings.Contains(r.Header.Get("X-Test-Mode"), "rate") {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("x-codex-plan-type", "plus")
				w.Header().Set("x-codex-primary-used-percent", "30")
				w.Header().Set("x-codex-primary-resets-in-seconds", "600")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			if strings.Contains(r.Header.Get("X-Test-Mode"), "quota") {
				w.WriteHeader(http.StatusTooManyRequests)
				w.Header().Set("Retry-After", "90")
				fmt.Fprint(w, `{"error":{"message":"quota exceeded"}}`)
				return
			}
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"您的限额将在 `+now.Add(3*time.Hour).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")+` 重置"}}`)
		}
	}))
	defer srv.Close()
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", MaxRetries: 0, RetryDelay: time.Millisecond})

	// 默认重试次数为 0 时 NewOpenAI 会变成默认 2；这里允许重试但只需检查最终结果
	req := Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}
	// 通过自定义 header 区分模式不可行（provider 不转发自定义头），改为直接请求成功路径 + 直接验证错误分类
	_ = req
	_ = p
	// 成功路径：模拟响应头
	success := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("x-codex-plan-type", "pro")
		w.Header().Set("x-codex-primary-resets-in-seconds", "300")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer success.Close()
	okProvider := NewOpenAI(OpenAIConfig{BaseURL: success.URL, APIKey: "k", Model: "m", MaxRetries: 1, RetryDelay: time.Millisecond})
	resp, err := okProvider.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	if err != nil || resp.Content != "ok" || resp.RateLimits == nil || !resp.RateLimits.IsSubscription || resp.RateLimits.PlanType != "pro" {
		t.Fatalf("响应限流头解析失败: %#v %v", resp.RateLimits, err)
	}
	if reset, ok := resp.RateLimits.NextResetAt(time.Now()); !ok || reset < time.Now().Unix()+200 {
		t.Fatalf("NextResetAt 不符: %d %v", reset, ok)
	}

	// Retry-After 头
	retrySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "90")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
	}))
	defer retrySrv.Close()
	retryProvider := NewOpenAI(OpenAIConfig{BaseURL: retrySrv.URL, APIKey: "k", Model: "m", MaxRetries: 1, RetryDelay: time.Millisecond})
	_, err = retryProvider.Stream(context.Background(), Request{}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 90*time.Second || apiErr.ResetAt == "" {
		t.Fatalf("Retry-After 错误字段不符: %#v", err)
	}

	// 错误原文中的重置时间
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stamp := time.Now().Add(2 * time.Hour).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprintf(w, `{"error":{"message":"您的限额将在 %s 重置"}}`, stamp)
	}))
	defer quotaSrv.Close()
	quotaProvider := NewOpenAI(OpenAIConfig{BaseURL: quotaSrv.URL, APIKey: "k", Model: "m", MaxRetries: 1, RetryDelay: time.Millisecond})
	_, err = quotaProvider.Stream(context.Background(), Request{}, nil)
	var quotaErr *APIError
	if !errors.As(err, &quotaErr) || quotaErr.Code != "quota_exhausted" || quotaErr.ResetAt == "" {
		t.Fatalf("错误原文重置时间解析失败: %#v", err)
	}
}

func anthropicSSE(chunks ...string) string {
	var b strings.Builder
	for _, chunk := range chunks {
		b.WriteString("event: " + chunk[:strings.Index(chunk, "\n")] + "\n")
		b.WriteString("data: " + chunk[strings.Index(chunk, "\n")+1:] + "\n\n")
	}
	return b.String()
}

func TestAnthropicStreamRequestAndResponse(t *testing.T) {
	var gotBody map[string]any
	var gotPath, gotKey, gotVersion, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("x-codex-plan-type", "max")
		w.Header().Set("x-codex-primary-resets-in-seconds", "900")
		fmt.Fprint(w, anthropicSSE(
			`message_start
{"type":"message_start","message":{"model":"claude-test","usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":5,"output_tokens":1}}}`,
			`content_block_start
{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`content_block_delta
{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
			`content_block_delta
{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Claude"}}`,
			`content_block_stop
{"type":"content_block_stop","index":0}`,
			`content_block_start
{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file","input":{}}}`,
			`content_block_delta
{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
			`content_block_delta
{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"a.txt\"}"}}`,
			`content_block_stop
{"type":"content_block_stop","index":1}`,
			`message_delta
{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30}}`,
			`message_stop
{"type":"message_stop"}`,
		))
	}))
	defer srv.Close()

	p := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, APIKey: "sk-ant-test", Model: "claude-test"})
	var deltas []string
	resp, err := p.Stream(context.Background(), Request{
		System: "system prompt", MaxOutputTokens: 2048,
		Messages: []Message{
			{Role: RoleUser, Content: "read a.txt"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "toolu_0", Name: "read_file", Arguments: `{"path":"old.txt"}`}}},
			{Role: RoleTool, ToolCallID: "toolu_0", Name: "read_file", Content: "file body"},
		},
		Tools: []ToolSpec{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
	}, func(delta StreamDelta) {
		if delta.Kind == DeltaText {
			deltas = append(deltas, delta.Text)
		}
	})
	if err != nil {
		t.Fatalf("Anthropic 调用失败: %v", err)
	}
	if gotPath != "/v1/messages" || gotKey != "sk-ant-test" || gotVersion == "" || gotAuth != "Bearer sk-ant-test" {
		t.Fatalf("请求头/路径不符: path=%s key=%s version=%s auth=%s", gotPath, gotKey, gotVersion, gotAuth)
	}
	if gotBody["model"] != "claude-test" || gotBody["system"] != "system prompt" || gotBody["stream"] != true || gotBody["max_tokens"].(float64) != 2048 {
		t.Fatalf("请求体不符: %#v", gotBody)
	}
	tools, _ := gotBody["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "read_file" {
		t.Fatalf("tools 序列化不符: %#v", gotBody["tools"])
	}
	msgs, _ := gotBody["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("消息数不符: %d (%#v)", len(msgs), msgs)
	}
	first := msgs[0].(map[string]any)
	if first["role"] != "user" {
		t.Fatalf("第一条角色不符: %#v", first)
	}
	assistant := msgs[1].(map[string]any)
	assistantBlocks, _ := assistant["content"].([]any)
	if assistant["role"] != "assistant" || len(assistantBlocks) != 1 || assistantBlocks[0].(map[string]any)["type"] != "tool_use" ||
		assistantBlocks[0].(map[string]any)["id"] != "toolu_0" {
		t.Fatalf("assistant tool_use 转换不符: %#v", assistant)
	}
	toolMsg := msgs[2].(map[string]any)
	toolBlocks, _ := toolMsg["content"].([]any)
	if toolMsg["role"] != "user" || len(toolBlocks) != 1 || toolBlocks[0].(map[string]any)["type"] != "tool_result" ||
		toolBlocks[0].(map[string]any)["tool_use_id"] != "toolu_0" || toolBlocks[0].(map[string]any)["content"] != "file body" {
		t.Fatalf("tool_result 转换不符: %#v", toolMsg)
	}

	if resp.Content != "Hello Claude" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "toolu_1" ||
		resp.ToolCalls[0].Name != "read_file" || resp.ToolCalls[0].Arguments != `{"path":"a.txt"}` {
		t.Fatalf("响应内容不符: %#v", resp)
	}
	if resp.FinishReason != "tool_calls" || resp.Model != "claude-test" {
		t.Fatalf("finish/model 不符: %#v", resp)
	}
	if resp.Usage.InputTokens != 125 || resp.Usage.CachedInputTokens != 20 || resp.Usage.OutputTokens != 30 || resp.Usage.TotalTokens != 155 {
		t.Fatalf("usage 不符: %#v", resp.Usage)
	}
	if strings.Join(deltas, "") != "Hello Claude" {
		t.Fatalf("流式增量不符: %#v", deltas)
	}
	if resp.RateLimits == nil || resp.RateLimits.PlanType != "max" {
		t.Fatalf("限流头未解析: %#v", resp.RateLimits)
	}
}

func TestAnthropicJSONFallbackErrorAndEndpoint(t *testing.T) {
	if got := NewAnthropic(AnthropicConfig{BaseURL: "https://api.anthropic.com/v1"}).endpoint(); got != "https://api.anthropic.com/v1/messages" {
		t.Fatalf("endpoint(v1) 不符: %s", got)
	}
	if got := NewAnthropic(AnthropicConfig{BaseURL: "https://api.z.ai/api/anthropic"}).endpoint(); got != "https://api.z.ai/api/anthropic/v1/messages" {
		t.Fatalf("endpoint(anthropic 网关) 不符: %s", got)
	}
	if got := NewAnthropic(AnthropicConfig{BaseURL: "https://x.test/v1/messages"}).endpoint(); got != "https://x.test/v1/messages" {
		t.Fatalf("完整 endpoint 不应重复拼接: %s", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == "bad" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"claude-json","content":[{"type":"text","text":"plain"},{"type":"tool_use","id":"toolu_9","name":"list_files","input":{"path":"."}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":4}}`)
	}))
	defer srv.Close()
	p := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, APIKey: "good", Model: "claude-json"})
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	if err != nil || resp.Content != "plain" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Arguments != `{"path":"."}` || resp.FinishReason != "tool_calls" {
		t.Fatalf("JSON 回退解析失败: %#v %v", resp, err)
	}
	bad := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, APIKey: "bad", Model: "claude-json"})
	_, err = bad.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || !strings.Contains(apiErr.Message, "invalid x-api-key") {
		t.Fatalf("鉴权错误不符: %#v", err)
	}
}

func TestAnthropicRetryServerError(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"type":"overloaded_error","message":"busy"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, anthropicSSE(
			`message_start
{"type":"message_start","message":{"model":"m","usage":{"input_tokens":1,"output_tokens":0}}}`,
			`content_block_start
{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`content_block_delta
{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"retry ok"}}`,
			`message_delta
{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`message_stop
{"type":"message_stop"}`,
		))
	}))
	defer srv.Close()
	p := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", RetryDelay: time.Millisecond})
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	if err != nil || resp.Content != "retry ok" || calls != 2 || resp.FinishReason != "stop" {
		t.Fatalf("重试结果不符: %#v err=%v calls=%d", resp, err, calls)
	}
}

func TestAnthropicStreamThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `event: message_start
data: {"type":"message_start","message":{"model":"claude-test","usage":{"input_tokens":10,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先分析"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"结论"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":8}}

event: message_stop
data: {"type":"message_stop"}

`)
	}))
	defer srv.Close()

	p := NewAnthropic(AnthropicConfig{BaseURL: srv.URL, APIKey: "sk-ant-test", Model: "claude-test"})
	var kinds []StreamDeltaKind
	var reasoning, text strings.Builder
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, func(delta StreamDelta) {
		kinds = append(kinds, delta.Kind)
		if delta.Kind == DeltaReasoning {
			reasoning.WriteString(delta.Text)
		} else {
			text.WriteString(delta.Text)
		}
	})
	if err != nil {
		t.Fatalf("Anthropic 调用失败: %v", err)
	}
	if resp.Reasoning != "先分析" || resp.Content != "结论" {
		t.Fatalf("响应不符: %#v", resp)
	}
	if reasoning.String() != "先分析" || text.String() != "结论" {
		t.Fatalf("增量不符: reasoning=%q text=%q", reasoning.String(), text.String())
	}
	if len(kinds) < 2 || kinds[0] != DeltaReasoning || kinds[len(kinds)-1] != DeltaText {
		t.Fatalf("增量顺序不符: %#v", kinds)
	}
}
