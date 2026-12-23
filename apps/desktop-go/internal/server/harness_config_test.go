package server

import (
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

	"baton/internal/agent/event"
)

func clearProviderEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"BATON_HARNESS_API_KEY", "BATON_HARNESS_BASE_URL", "BATON_HARNESS_MODEL",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
		"DEEPSEEK_API_KEY", "DEEPSEEK_BASE_URL", "ZAI_API_KEY", "ZHIPU_API_KEY", "ZHIPUAI_API_KEY", "BIGMODEL_API_KEY",
		"MOONSHOT_API_KEY", "KIMI_API_KEY", "MINIMAX_API_KEY", "DASHSCOPE_API_KEY", "QWEN_API_KEY",
		"OPENROUTER_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "SILICONFLOW_API_KEY", "XAI_API_KEY",
		"CODEX_HOME", "CLAUDE_CONFIG_DIR",
	} {
		t.Setenv(key, "")
	}
}

func setupConfigServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	clearProviderEnv(t)
	ws := filepath.Join(root, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, t.TempDir())
	res, _ := doJSON(t, srv, http.MethodPost, "/api/v1/workspaces", map[string]any{"path": ws})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("纳管工作区失败: %d", res.StatusCode)
	}
	return srv, ws
}

type mockLLMRecord struct {
	Auth  string
	Model string
	Body  map[string]any
}

func newMockLLM(t *testing.T, content string, headers map[string]string) (*httptest.Server, func() []mockLLMRecord) {
	t.Helper()
	var mu sync.Mutex
	records := []mockLLMRecord{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		model, _ := body["model"].(string)
		mu.Lock()
		records = append(records, mockLLMRecord{Auth: r.Header.Get("Authorization"), Model: model, Body: body})
		mu.Unlock()
		for key, value := range headers {
			w.Header().Set(key, value)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"model\":%q,\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", model, content)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":5,\"total_tokens\":45}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv, func() []mockLLMRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]mockLLMRecord(nil), records...)
	}
}

func findProvider(t *testing.T, catalog HarnessConfigPayload, id string) map[string]any {
	raw, _ := json.Marshal(catalog)
	_ = raw
	for _, p := range catalog.Config.Providers {
		if p.ID == id {
			encoded, _ := json.Marshal(p)
			var m map[string]any
			_ = json.Unmarshal(encoded, &m)
			return m
		}
	}
	t.Fatalf("配置里找不到提供商 %s", id)
	return nil
}

func TestHarnessConfigAPIAndRunRouting(t *testing.T) {
	srv, ws := setupConfigServer(t)
	const secret = "sk-config-secret-123456"
	llm, records := newMockLLM(t, "配置路由成功", nil)

	// 初始：未配置任何 key，自动检测为空并给出 warning
	res, body := doJSON(t, srv, http.MethodGet, "/api/v1/harness/config", nil)
	if res.StatusCode != http.StatusOK || body["ok"] != true {
		t.Fatalf("GET config 失败: %d %#v", res.StatusCode, body)
	}
	var payload HarnessConfigPayload
	if err := json.Unmarshal(mustJSON(t, body), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Config.Providers) < 13 || payload.Config.ActiveProvider != "" || len(payload.Config.Warnings) == 0 {
		t.Fatalf("初始配置不符: active=%q providers=%d warnings=%v", payload.Config.ActiveProvider, len(payload.Config.Providers), payload.Config.Warnings)
	}
	if openai := findProvider(t, payload, "openai"); openai["keyConfigured"] != false {
		t.Fatalf("初始 openai 不应有 key: %#v", openai)
	}

	// PUT 配置 openai key/base/model 并设为当前
	res, body = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{
		"activeProvider": "openai", "activeModel": "mock-model",
		"provider": map[string]any{
			"id": "openai", "baseUrl": llm.URL, "apiKey": secret,
			"models": []string{"mock-model", "mock-model-2"}, "model": "mock-model",
		},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT config 失败: %d %#v", res.StatusCode, body)
	}
	rawResponse, _ := json.Marshal(body)
	if strings.Contains(string(rawResponse), secret) {
		t.Fatal("配置响应不应包含明文 API key")
	}
	var updated HarnessConfigPayload
	if err := json.Unmarshal(mustJSON(t, body), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Config.ActiveProvider != "openai" || updated.Config.ActiveModel != "mock-model" {
		t.Fatalf("更新后的 active 不符: %#v", updated.Config)
	}
	openai := findProvider(t, updated, "openai")
	if openai["keyConfigured"] != true || openai["keySource"] != "settings" || openai["baseUrl"] != llm.URL {
		t.Fatalf("openai 配置不符: %#v", openai)
	}
	masked, _ := openai["keyMasked"].(string)
	if masked == secret || masked == "" {
		t.Fatalf("keyMasked 应脱敏: %q", masked)
	}
	if configPath := filepath.Join(os.Getenv("HOME"), ".baton", "harness", "providers.json"); func() bool { _, err := os.Stat(configPath); return err != nil }() {
		t.Fatalf("providers.json 应已保存: %s", configPath)
	}

	// 不带 provider/model 运行：使用活动配置并在响应/事件中回填解析结果
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "你好"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	if body["provider"] != "openai" || body["model"] != "mock-model" {
		t.Fatalf("run 响应应回填 provider/model: %#v", body)
	}
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatal(err)
	}
	recs := records()
	if len(recs) != 1 || recs[0].Auth != "Bearer "+secret || recs[0].Model != "mock-model" {
		t.Fatalf("LLM 请求未按配置路由: %#v", recs)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	sawCheckpoint, finalText := false, ""
	for _, item := range events {
		if item.Type == event.MetricsCheckpoint {
			sawCheckpoint = true
		}
		if item.Type == event.ModelResponse {
			finalText = event.String(item.Data, "text")
			if event.Float64(item.Data, "tokensPerSecond") <= 0 || event.Int64(item.Data, "durationMs") <= 0 {
				t.Fatalf("model.response 应记录 token 速率: %#v", item.Data)
			}
			if event.String(item.Data, "provider") != "openai" {
				t.Fatalf("model.response provider 不符: %#v", item.Data)
			}
		}
	}
	if !sawCheckpoint || finalText != "配置路由成功" {
		t.Fatalf("运行结果不符: checkpoint=%v text=%q", sawCheckpoint, finalText)
	}

	// 账户接口：OpenAI 无余额接口 → note，不报错
	res = do(t, srv, http.MethodGet, "/api/v1/harness/account?providerId=openai", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("account 查询失败: %d", res.StatusCode)
	}
	var accountPayload HarnessAccountPayload
	if err := json.NewDecoder(res.Body).Decode(&accountPayload); err != nil {
		t.Fatal(err)
	}
	if accountPayload.Account.Kind != "api-key" || accountPayload.Account.Balance != nil || !strings.Contains(accountPayload.Account.Note, "未提供 API key 余额查询接口") {
		t.Fatalf("account 响应不符: %#v", accountPayload.Account)
	}

	// 参数错误
	res, _ = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{"activeProvider": "nope"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("未知 activeProvider 应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{"provider": map[string]any{"id": "Bad ID!"}})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 id 应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{"provider": map[string]any{"id": "openai", "baseUrl": "ftp://bad"}})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 baseUrl 应 400，得到 %d", res.StatusCode)
	}

	// 清除 settings key（环境也为空）→ 后续运行/账户查询 400
	res, body = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{
		"provider": map[string]any{"id": "openai", "clearKey": true},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("clearKey 失败: %d %#v", res.StatusCode, body)
	}
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "再来"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("无 key 运行应 400，得到 %d %#v", res.StatusCode, body)
	}
	if msg := errorMessage(body); !strings.Contains(msg, "未配置 API key") {
		t.Fatalf("错误提示应说明缺少 key: %q", msg)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/account?providerId=openai", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("无 key 账户查询应 400，得到 %d", res.StatusCode)
	}
}

func TestHarnessConfigEnvDetectionAndSubscriptionAccount(t *testing.T) {
	srv, ws := setupConfigServer(t)
	t.Setenv("DEEPSEEK_API_KEY", "sk-ds-env-secret-1234")

	res, body := doJSON(t, srv, http.MethodGet, "/api/v1/harness/config", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET config 失败: %d", res.StatusCode)
	}
	var payload HarnessConfigPayload
	if err := json.Unmarshal(mustJSON(t, body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Config.ActiveProvider != "deepseek" || payload.Config.ActiveModel != "deepseek-chat" {
		t.Fatalf("应自动检测 DEEPSEEK_API_KEY 并选 deepseek: %#v", payload.Config)
	}
	ds := findProvider(t, payload, "deepseek")
	if ds["keySource"] != "env:DEEPSEEK_API_KEY" || ds["keyConfigured"] != true || !strings.Contains(fmt.Sprint(ds["keyMasked"]), "…") {
		t.Fatalf("deepseek 检测状态不符: %#v", ds)
	}

	// 订阅计划：响应头 x-codex-* → 事件记录 rateLimits；account 只显示下次刷新时间
	llm, _ := newMockLLM(t, "订阅回复", map[string]string{
		"x-codex-plan-type":                 "plus",
		"x-codex-primary-used-percent":      "20",
		"x-codex-primary-resets-in-seconds": "600",
	})
	res, body = doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{
		"activeProvider": "openai", "activeModel": "sub-model",
		"provider": map[string]any{"id": "openai", "baseUrl": llm.URL, "apiKey": "sk-sub-test", "models": []string{"sub-model"}, "model": "sub-model"},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT config 失败: %d %#v", res.StatusCode, body)
	}
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "hi"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatal(err)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	foundLimits := false
	for _, item := range events {
		if item.Type == event.ModelResponse {
			limits := event.Map(item.Data, "rateLimits")
			if limits != nil && event.Bool(limits, "isSubscription") && event.String(limits, "planType") == "plus" {
				foundLimits = true
			}
		}
	}
	if !foundLimits {
		t.Fatal("model.response 事件应包含 rateLimits 快照")
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/account?providerId=openai", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("account 查询失败: %d", res.StatusCode)
	}
	var accountPayload HarnessAccountPayload
	if err := json.NewDecoder(res.Body).Decode(&accountPayload); err != nil {
		t.Fatal(err)
	}
	account := accountPayload.Account
	if account.Kind != "subscription" || account.Balance != nil || account.Subscription == nil || account.Subscription.NextResetAt == "" {
		t.Fatalf("订阅账户响应不符: %#v", account)
	}
	resetAt, err := time.Parse(time.RFC3339, account.Subscription.NextResetAt)
	if err != nil || resetAt.Before(time.Now().Add(500*time.Second)) {
		t.Fatalf("下次刷新时间不符: %q %v", account.Subscription.NextResetAt, err)
	}
}

func TestHarnessConfigRunWithoutAnyKey(t *testing.T) {
	srv, ws := setupConfigServer(t)
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "hi"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("无任何 key 运行应 400，得到 %d body=%#v", res.StatusCode, body)
	}
	if msg := errorMessage(body); !strings.Contains(msg, "未配置模型") {
		t.Fatalf("错误提示不符: %q", msg)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/account?providerId=openai", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("无 key 账户查询应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodPost, "/api/v1/harness/config", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST config 缺 body 应 400，得到 %d", res.StatusCode)
	}
}

func mustJSON(t *testing.T, body map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func errorMessage(body map[string]any) string {
	if errObj, ok := body["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok {
			return msg
		}
	}
	return ""
}
