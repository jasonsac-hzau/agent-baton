package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHarnessConfigDiscoverAPI(t *testing.T) {
	srv, _ := setupConfigServer(t)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer oc_sk_discover" {
			t.Errorf("discover 请求不符: path=%s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"chat-a","name":"Chat A","type":"chat","limit":{"context":100000,"output":4096}},{"id":"embed","type":"embedding"}]}`)
	}))
	defer mock.Close()

	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/config/discover", map[string]any{
		"providerId": "opencode-go", "baseUrl": mock.URL + "/v1", "kind": "openai-compatible",
		"apiKey": "oc_sk_discover",
	})
	if res.StatusCode != http.StatusOK || body["ok"] != true {
		t.Fatalf("discover 失败: %d %#v", res.StatusCode, body)
	}
	var payload HarnessDiscoverPayload
	if err := json.Unmarshal(mustJSON(t, body), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Result.Connected || payload.Result.Endpoint != mock.URL+"/v1/models" || len(payload.Result.Models) != 1 {
		t.Fatalf("discover 响应不符: %#v", payload.Result)
	}
	if m := payload.Result.Models[0]; m.Slug != "chat-a" || m.ContextWindow != 100000 || m.MaxOutputTokens != 4096 || m.Source != "discovered" {
		t.Fatalf("discover 模型元数据不符: %#v", m)
	}

	// 缺 key / 非法 kind -> 400。
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/config/discover", map[string]any{
		"providerId": "opencode-go", "baseUrl": mock.URL + "/v1",
	})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺 key 应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/config/discover", map[string]any{
		"baseUrl": mock.URL, "apiKey": "k", "kind": "bad",
	})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 kind 应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/config/discover", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET discover 应 400，得到 %d", res.StatusCode)
	}
}
