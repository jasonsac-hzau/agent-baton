package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baton/internal/agent/event"
)

func TestHarnessConfigModelMetaAppliedToRun(t *testing.T) {
	srv, ws := setupConfigServer(t)
	llm, records := newMockLLM(t, "模型窗口已应用", nil)

	const secret = "sk-model-meta-secret-123456"
	res, body := doJSON(t, srv, http.MethodPut, "/api/v1/harness/config", map[string]any{
		"activeProvider": "openai", "activeModel": "mock-model",
		"provider": map[string]any{
			"id": "openai", "baseUrl": llm.URL,
			"models": []string{"mock-model"}, "model": "mock-model",
			"envKey":  "MODEL_META_TEST_KEY",
			"headers": map[string]any{"X-Team": "baton"},
			"modelMeta": map[string]any{
				"mock-model": map[string]any{"displayName": "Mock", "contextWindow": 100000, "maxOutputTokens": 2048},
			},
		},
		"credential": map[string]any{"providerId": "openai", "apiKey": secret},
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("PUT config 失败: %d %#v", res.StatusCode, body)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), secret) {
		t.Fatal("config 响应泄露 key")
	}
	var payload HarnessConfigPayload
	if err := json.Unmarshal(mustJSON(t, body), &payload); err != nil {
		t.Fatal(err)
	}
	openai := findProvider(t, payload, "openai")
	if openai["credentialSaved"] != true || openai["envKey"] != "MODEL_META_TEST_KEY" {
		t.Fatalf("provider 状态不符: %#v", openai)
	}
	catalogInfo := openai["modelCatalog"].([]any)
	if len(catalogInfo) != 1 {
		t.Fatalf("modelCatalog 条目不符: %#v", catalogInfo)
	}
	first := catalogInfo[0].(map[string]any)
	if first["slug"] != "mock-model" || first["contextWindow"] != float64(100000) || first["maxOutputTokens"] != float64(2048) {
		t.Fatalf("modelCatalog 元数据不符: %#v", first)
	}

	// providers.json 不含 key，auth.json 保存 key。
	providersRaw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".baton", "harness", "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(providersRaw), secret) || strings.Contains(string(providersRaw), `"apiKey"`) {
		t.Fatalf("providers.json 不应保存 key: %s", providersRaw)
	}
	authRaw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".baton", "harness", "auth.json"))
	if err != nil || !strings.Contains(string(authRaw), secret) {
		t.Fatalf("auth.json 未保存 key: %s %v", authRaw, err)
	}

	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{"workspace": ws, "text": "你好"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatal(err)
	}
	recs := records()
	if len(recs) != 1 {
		t.Fatalf("请求次数不符: %d", len(recs))
	}
	if recs[0].Auth != "Bearer "+secret {
		t.Fatalf("auth 不符: %q", recs[0].Auth)
	}
	if maxTokens, _ := recs[0].Body["max_tokens"].(float64); maxTokens != 2048 {
		t.Fatalf("模型元数据 maxOutputTokens 未应用到请求: %#v", recs[0].Body)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	sawMetrics := false
	for _, item := range events {
		if item.Type == event.MetricsCheckpoint {
			sawMetrics = true
			if got := event.Int64(item.Data, "contextWindow"); got != 100000 {
				t.Fatalf("metrics contextWindow 不符: %d (%#v)", got, item.Data)
			}
			if got := event.Int64(item.Data, "usableTokens"); got != 94952 {
				t.Fatalf("usableTokens 应为 100000-2048-3000=94952，得到 %d", got)
			}
		}
	}
	if !sawMetrics {
		t.Fatal("缺少 metrics.checkpoint 事件")
	}
}
