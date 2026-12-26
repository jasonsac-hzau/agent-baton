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
	"sync/atomic"
	"testing"
	"time"
)

func TestScriptedProvider(t *testing.T) {
	p := Responses(
		Response{Content: "你好，世界", Usage: Usage{InputTokens: 10, OutputTokens: 4}},
		Response{ToolCalls: []ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
	)
	var deltas []string
	first, err := p.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: RoleUser, Content: "hi"}}}, func(delta StreamDelta) {
		if delta.Kind == DeltaText {
			deltas = append(deltas, delta.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Content != "你好，世界" || first.Usage.TotalTokens != 14 || first.FinishReason != "stop" {
		t.Fatalf("响应不符: %#v", first)
	}
	if strings.Join(deltas, "") != "你好，世界" {
		t.Fatalf("流式增量拼接不符: %#v", deltas)
	}
	second, err := p.Stream(context.Background(), Request{}, nil)
	if err != nil || second.FinishReason != "tool_calls" || len(second.ToolCalls) != 1 {
		t.Fatalf("第二步响应不符: %#v %v", second, err)
	}
	if p.Remaining() != 0 || len(p.Requests()) != 2 {
		t.Fatalf("请求记录/剩余步数不符")
	}
	if _, err := p.Stream(context.Background(), Request{}, nil); err == nil {
		t.Fatal("脚本耗尽应报错")
	}
}

func TestScriptedCancellation(t *testing.T) {
	p := NewScripted(ScriptStep{Delay: 2 * time.Second, Response: Response{Content: "late"}})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := p.Stream(ctx, Request{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("期望 context.Canceled，得到 %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("取消应立即返回")
	}
}

func TestOpenAIStreamTextToolCallsAndUsage(t *testing.T) {
	var gotBody map[string]any
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("请求路径不符: %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"model":"test-model","choices":[{"delta":{"content":"Hello "},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"content":"world"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":null}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":64}}}`,
		}
		for _, chunk := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	temp := 0.2
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "secret", Model: "default-model"})
	var deltas []string
	resp, err := p.Stream(context.Background(), Request{
		System:      "system prompt",
		Messages:    []Message{{Role: RoleUser, Content: "read a.txt"}},
		Tools:       []ToolSpec{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
		Temperature: &temp,
	}, func(delta StreamDelta) {
		if delta.Kind == DeltaText {
			deltas = append(deltas, delta.Text)
		}
	})
	if err != nil {
		t.Fatalf("调用失败: %v", err)
	}
	if resp.Content != "Hello world" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "call_a" ||
		resp.ToolCalls[0].Name != "read_file" || resp.ToolCalls[0].Arguments != `{"path":"a.txt"}` {
		t.Fatalf("响应不符: %#v", resp)
	}
	if resp.Usage.InputTokens != 100 || resp.Usage.OutputTokens != 20 || resp.Usage.TotalTokens != 120 || resp.Usage.CachedInputTokens != 64 {
		t.Fatalf("usage 不符: %#v", resp.Usage)
	}
	if resp.FinishReason != "tool_calls" || resp.Model != "test-model" {
		t.Fatalf("finish/model 不符: %#v", resp)
	}
	if strings.Join(deltas, "") != "Hello world" {
		t.Fatalf("增量不符: %#v", deltas)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("Authorization 不符: %q", gotAuth)
	}
	if gotBody["model"] != "default-model" || gotBody["stream"] != true {
		t.Fatalf("请求体不符: %#v", gotBody)
	}
	messages, _ := gotBody["messages"].([]any)
	if len(messages) != 2 || messages[0].(map[string]any)["role"] != "system" {
		t.Fatalf("system 消息应置顶: %#v", gotBody["messages"])
	}
	tools, _ := gotBody["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools 未发送: %#v", gotBody["tools"])
	}
}

func TestOpenAINonStreamJSONFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"plain reply"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`)
	}))
	defer srv.Close()
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m"})
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	if err != nil || resp.Content != "plain reply" || resp.Usage.TotalTokens != 7 {
		t.Fatalf("非流式回退解析失败: %#v %v", resp, err)
	}
}

func TestOpenAIRetriesServerErrorThenSucceeds(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"message":"temporary"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", RetryDelay: time.Millisecond})
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, nil)
	if err != nil || resp.Content != "ok" {
		t.Fatalf("重试后应成功: %#v %v", resp, err)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("应重试一次，调用次数 %d", calls)
	}
}

func TestOpenAIContextOverflowNotRetried(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`)
	}))
	defer srv.Close()
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", RetryDelay: time.Millisecond})
	_, err := p.Stream(context.Background(), Request{}, nil)
	if err == nil || !IsContextOverflow(err) || IsRetryable(err) {
		t.Fatalf("上下文超限应分类且不可重试: %v", err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("上下文超限不应重试，调用次数 %d", calls)
	}
}

func TestOpenAIStreamErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"bad things\",\"code\":\"invalid_request\"}}\n\n")
	}))
	defer srv.Close()
	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", RetryDelay: time.Millisecond})
	if _, err := p.Stream(context.Background(), Request{}, nil); err == nil || !strings.Contains(err.Error(), "bad things") {
		t.Fatalf("流式错误事件应返回错误: %v", err)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("BATON_HARNESS_MODEL", "my-model")
	t.Setenv("BATON_HARNESS_API_KEY", "my-key")
	t.Setenv("BATON_HARNESS_BASE_URL", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	cfg, err := ConfigFromEnv()
	if err != nil || cfg.Model != "my-model" || cfg.APIKey != "my-key" {
		t.Fatalf("配置读取失败: %#v %v", cfg, err)
	}

	t.Setenv("BATON_HARNESS_MODEL", "")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("缺少模型应报错")
	}
	t.Setenv("BATON_HARNESS_MODEL", "my-model")
	t.Setenv("BATON_HARNESS_API_KEY", "")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("缺少 key 应报错")
	}
	t.Setenv("BATON_HARNESS_BASE_URL", "http://127.0.0.1:9999/v1")
	if _, err := ConfigFromEnv(); err != nil {
		t.Fatalf("本地 base URL 不应强制要求 key: %v", err)
	}
}

func TestEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"https://api.openai.com/v1":                 "https://api.openai.com/v1/chat/completions",
		"https://api.openai.com/v1/":                "https://api.openai.com/v1/chat/completions",
		"http://127.0.0.1:1234/v1/chat/completions": "http://127.0.0.1:1234/v1/chat/completions",
		"http://127.0.0.1:1234":                     "http://127.0.0.1:1234/v1/chat/completions",
	}
	for base, want := range cases {
		p := NewOpenAI(OpenAIConfig{BaseURL: base})
		if got := p.endpoint(); got != want {
			t.Fatalf("endpoint(%q)=%q，期望 %q", base, got, want)
		}
	}
}

func TestScriptedProviderReasoning(t *testing.T) {
	p := Responses(Response{Reasoning: "先思考", Content: "再回答"})
	var kinds []StreamDeltaKind
	var text, reasoning strings.Builder
	resp, err := p.Stream(context.Background(), Request{Model: "m"}, func(delta StreamDelta) {
		kinds = append(kinds, delta.Kind)
		if delta.Kind == DeltaReasoning {
			reasoning.WriteString(delta.Text)
		} else {
			text.WriteString(delta.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Reasoning != "先思考" || resp.Content != "再回答" {
		t.Fatalf("响应不符: %#v", resp)
	}
	if reasoning.String() != "先思考" || text.String() != "再回答" {
		t.Fatalf("增量拼接不符: reasoning=%q text=%q", reasoning.String(), text.String())
	}
	if len(kinds) < 2 || kinds[0] != DeltaReasoning || kinds[len(kinds)-1] != DeltaText {
		t.Fatalf("增量顺序不符: %#v", kinds)
	}
}

func TestOpenAIStreamReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"choices":[{"delta":{"reasoning_content":"先想"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"reasoning":"一下"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"content":"答案"},"finish_reason":"stop"}]}`,
		}
		for _, chunk := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m"})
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
		t.Fatalf("调用失败: %v", err)
	}
	if resp.Reasoning != "先想一下" || resp.Content != "答案" {
		t.Fatalf("响应不符: %#v", resp)
	}
	if reasoning.String() != "先想一下" || text.String() != "答案" {
		t.Fatalf("增量不符: reasoning=%q text=%q", reasoning.String(), text.String())
	}
	if len(kinds) < 2 || kinds[0] != DeltaReasoning || kinds[len(kinds)-1] != DeltaText {
		t.Fatalf("增量顺序不符: %#v", kinds)
	}
}

func TestOpenAINonStreamJSONReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"content":"结论","reasoning_content":"思考"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	p := NewOpenAI(OpenAIConfig{BaseURL: srv.URL, APIKey: "k", Model: "m"})
	var kinds []StreamDeltaKind
	resp, err := p.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Content: "hi"}}}, func(delta StreamDelta) {
		kinds = append(kinds, delta.Kind)
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Reasoning != "思考" || resp.Content != "结论" {
		t.Fatalf("响应不符: %#v", resp)
	}
	if len(kinds) < 2 || kinds[0] != DeltaReasoning {
		t.Fatalf("非流式 JSON 也应回放 reasoning 增量: %#v", kinds)
	}
}
