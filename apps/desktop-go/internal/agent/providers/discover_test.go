package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiscoverModelsAndConnectivity(t *testing.T) {
	var gotAuth, gotTeam, gotTrace string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("models 路径不符: %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotTeam = r.Header.Get("X-Team")
		gotTrace = r.Header.Get("X-Trace")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
		  "object":"list",
		  "data":[
		    {"id":"chat-a","name":"Chat A","type":"chat","limit":{"context":128000,"output":4096}},
		    {"id":"chat-b","type":"model","display_name":"Chat B","context_window":32000,"max_output_tokens":2000},
		    {"id":"tiny","limit":{"context":100,"output":100}},
		    {"id":"embed","type":"embedding"},
		    {"id":"decision","type":"decision"},
		    {"id":"chat-a","type":"chat"}
		  ]
		}`)
	}))
	defer mock.Close()
	env := map[string]string{"TRACE_ENV": "trace-value"}
	m, _ := newTestManager(t, env)
	res, err := m.Discover(context.Background(), DiscoverRequest{
		ProviderID: "myrelay", BaseURL: mock.URL, Kind: "openai-compatible",
		APIKey: "sk-discover", Headers: map[string]string{"X-Team": "core"},
		EnvHeaders: map[string]string{"X-Trace": "TRACE_ENV"}, TimeoutMs: intPtr(3000),
	})
	if err != nil {
		t.Fatalf("Discover 失败: %v", err)
	}
	if !res.Connected || res.Error != "" || res.LatencyMs < 0 || !strings.HasSuffix(res.Endpoint, "/v1/models") {
		t.Fatalf("探测结果不符: %#v", res)
	}
	if gotAuth != "Bearer sk-discover" || gotTeam != "core" || gotTrace != "trace-value" {
		t.Fatalf("探测请求头不符: auth=%q team=%q trace=%q", gotAuth, gotTeam, gotTrace)
	}
	if len(res.Models) != 3 {
		t.Fatalf("应过滤非 chat 模型并去重为 3 个，得到 %#v", res.Models)
	}
	first := res.Models[0]
	if first.Slug != "chat-a" || first.DisplayName != "Chat A" || first.ContextWindow != 128000 ||
		first.MaxOutputTokens != 4096 || first.Source != "discovered" {
		t.Fatalf("模型元数据不符: %#v", first)
	}
	if res.Models[1].DisplayName != "Chat B" || res.Models[1].ContextWindow != 32000 {
		t.Fatalf("display/context 解析不符: %#v", res.Models[1])
	}
	if res.Models[2].MaxOutputTokens != 0 {
		t.Fatalf("最大输出不小于上下文窗口时应清零: %#v", res.Models[2])
	}
}

func TestDiscoverUsesSavedConfigAndReturnsProbeError(t *testing.T) {
	var seen []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		if strings.Contains(r.Header.Get("Authorization"), "bad") {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"saved-model"}]}`)
	}))
	defer mock.Close()
	m, _ := newTestManager(t, map[string]string{})
	if _, err := m.Update(UpdateRequest{
		Provider:   &ProviderPatch{ID: "openai", BaseURL: strPtr(mock.URL), Models: []string{"saved-model"}},
		Credential: &CredentialPatch{ProviderID: "openai", APIKey: strPtr("sk-saved")},
	}); err != nil {
		t.Fatal(err)
	}
	// 省略表单字段时回退已保存 baseUrl/key。
	res, err := m.Discover(context.Background(), DiscoverRequest{ProviderID: "openai"})
	if err != nil || !res.Connected || len(res.Models) != 1 || res.Models[0].Slug != "saved-model" {
		t.Fatalf("已保存配置探测不符: %#v %v", res, err)
	}
	if len(seen) != 1 || seen[0] != "Bearer sk-saved" {
		t.Fatalf("已保存 key 未使用: %#v", seen)
	}
	// 连不通/鉴权失败：作为探测结果返回而非顶层 error。
	res, err = m.Discover(context.Background(), DiscoverRequest{ProviderID: "openai", APIKey: "bad-key"})
	if err != nil {
		t.Fatalf("探测失败不应返回顶层错误: %v", err)
	}
	if res.Connected || res.Error == "" || !strings.Contains(res.Error, "HTTP 401") {
		t.Fatalf("失败结果不符: %#v", res)
	}
	if _, err := m.Discover(context.Background(), DiscoverRequest{ProviderID: "deepseek"}); err == nil {
		t.Fatal("无 key 应返回参数错误")
	}
	if _, err := m.Discover(context.Background(), DiscoverRequest{ProviderID: "myrelay"}); err == nil {
		t.Fatal("缺少 baseUrl 应返回参数错误")
	}
}

func TestModelListEndpointAndOpenCodeGoHelpers(t *testing.T) {
	cases := map[string]string{
		"https://opencode.ai/zen/go/v1":            "https://opencode.ai/zen/go/v1/models",
		"https://api.openai.com/v1/":               "https://api.openai.com/v1/models",
		"https://api.anthropic.com/v1":             "https://api.anthropic.com/v1/models",
		"https://example.test/v1/chat/completions": "https://example.test/v1/models",
		"https://example.test":                     "https://example.test/v1/models",
	}
	for input, want := range cases {
		if got := modelListEndpoint(input); got != want {
			t.Fatalf("modelListEndpoint(%q)=%q want %q", input, got, want)
		}
	}
	if !isOpenCodeGoBaseURL("https://opencode.ai/zen/go/v1") ||
		!isOpenCodeGoBaseURL("https://opencode.ai/inference/go/v1") ||
		isOpenCodeGoBaseURL("https://opencode.ai/zen/v1") ||
		isOpenCodeGoBaseURL("https://example.test/zen/go/v1") {
		t.Fatal("isOpenCodeGoBaseURL 判断不符")
	}
}

func TestOpenCodeGoQuotaAccount(t *testing.T) {
	p, ok := presetByID("opencode-go")
	if !ok || p.BaseURL != "https://opencode.ai/zen/go/v1" || p.DefaultModel != "deepseek-v4.1-flash" || len(p.Models) == 0 {
		t.Fatalf("OpenCode Go 预设不符: %#v ok=%v", p, ok)
	}
	rollingReset := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	weeklyReset := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	monthlyReset := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/usage" || r.Header.Get("Authorization") != "Bearer oc_sk_test" {
			t.Errorf("Go usage 请求不符: path=%s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"usage":{"rolling":{"status":"ok","percent":4,"resetsAt":%q},"weekly":{"status":"rate-limited","percent":100,"resetsAt":%q},"monthly":{"status":"ok","percent":94,"resetsAt":%q}}}`,
			rollingReset, weeklyReset, monthlyReset)
	}))
	defer mock.Close()
	m, _ := newTestManager(t, map[string]string{})
	if _, err := m.Update(UpdateRequest{
		Provider:   &ProviderPatch{ID: "opencode-go", BaseURL: strPtr(mock.URL + "/v1")},
		Credential: &CredentialPatch{ProviderID: "opencode-go", APIKey: strPtr("oc_sk_test")},
	}); err != nil {
		t.Fatal(err)
	}
	account, err := m.Account(context.Background(), "opencode-go")
	if err != nil {
		t.Fatal(err)
	}
	if account.Kind != "subscription" || account.Balance != nil || account.Subscription == nil {
		t.Fatalf("OpenCode Go 账户类型不符: %#v", account)
	}
	sub := account.Subscription
	if sub.PlanType != "OpenCode Go" || len(sub.Quotas) != 3 || sub.NextResetAt == "" {
		t.Fatalf("OpenCode Go 订阅信息不符: %#v", sub)
	}
	byID := map[string]SubscriptionQuota{}
	for _, q := range sub.Quotas {
		byID[q.ID] = q
	}
	if q := byID["rolling"]; q.Label != "5 小时" || q.UsedPercent != 4 || q.RemainingPercent != 96 || q.ResetsAt != rollingReset {
		t.Fatalf("rolling 额度不符: %#v", q)
	}
	if q := byID["weekly"]; q.Status != "rate-limited" || q.RemainingPercent != 0 {
		t.Fatalf("weekly 额度不符: %#v", q)
	}
	if q := byID["monthly"]; q.RemainingPercent != 6 {
		t.Fatalf("monthly 额度不符: %#v", q)
	}
	resetAt, err := time.Parse(time.RFC3339, sub.NextResetAt)
	if err != nil || resetAt.After(time.Now().Add(3*time.Hour)) {
		t.Fatalf("NextResetAt 应为最早的 rolling 重置时间: %q %v", sub.NextResetAt, err)
	}
}
