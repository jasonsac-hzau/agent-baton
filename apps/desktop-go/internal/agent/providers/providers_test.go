package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/provider"
)

func newTestManager(t *testing.T, env map[string]string) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	m := NewManager()
	m.Path = filepath.Join(home, ".baton", "harness", "providers.json")
	m.HomeDir = func() (string, error) { return home, nil }
	m.Getenv = func(key string) string {
		if env == nil {
			return ""
		}
		return env[key]
	}
	return m, home
}

func strPtr(s string) *string { return &s }

func providerByID(t *testing.T, catalog Catalog, id string) ProviderState {
	t.Helper()
	for _, p := range catalog.Providers {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("找不到提供商 %s: %#v", id, catalog.Providers)
	return ProviderState{}
}

func TestEnvDetectionPriorityAndMasking(t *testing.T) {
	env := map[string]string{
		"OPENAI_API_KEY":      "sk-openai-secret-123456",
		"DEEPSEEK_API_KEY":    "sk-deepseek-secret-9876",
		"OPENAI_BASE_URL":     "https://proxy.example/v1",
		"BATON_HARNESS_MODEL": "baton-model-x",
	}
	m, _ := newTestManager(t, env)
	catalog := m.State()
	if catalog.ActiveProvider != "openai" {
		t.Fatalf("未设置 baton key 时应自动选第一个已配置的 openai，得到 %q", catalog.ActiveProvider)
	}
	if catalog.ActiveModel != "gpt-6-astra" {
		t.Fatalf("活动模型应为 openai 默认模型，得到 %q", catalog.ActiveModel)
	}
	openai := providerByID(t, catalog, "openai")
	if !openai.KeyConfigured || openai.KeySource != "env:OPENAI_API_KEY" || openai.KeyMasked != "sk-…3456" {
		t.Fatalf("openai key 检测/脱敏不符: %#v", openai)
	}
	if openai.BaseURL != "https://proxy.example/v1" || openai.SelectedModel != "gpt-6-astra" {
		t.Fatalf("openai base/model 不符: %#v", openai)
	}
	deepseek := providerByID(t, catalog, "deepseek")
	if !deepseek.KeyConfigured || deepseek.KeySource != "env:DEEPSEEK_API_KEY" || deepseek.BaseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("deepseek 检测不符: %#v", deepseek)
	}
	if deepseek.Active {
		t.Fatal("非活动提供商不应标记 active")
	}
	// 确保 State 永远不泄露明文 key
	raw, _ := json.Marshal(catalog)
	if strings.Contains(string(raw), "sk-openai-secret-123456") || strings.Contains(string(raw), "sk-deepseek-secret-9876") {
		t.Fatal("Catalog 序列化泄露了明文 key")
	}

	// BATON_HARNESS_API_KEY 存在时优先选 baton（兼容旧环境变量），模型来自 BATON_HARNESS_MODEL
	env["BATON_HARNESS_API_KEY"] = "baton-env-key-0001"
	env["BATON_HARNESS_BASE_URL"] = "http://127.0.0.1:9999/v1"
	bat := newTestManagerWithEnv(t, env, m.Path, m.HomeDir)
	batCatalog := bat.State()
	if batCatalog.ActiveProvider != "baton" || batCatalog.ActiveModel != "baton-model-x" {
		t.Fatalf("baton 环境变量应优先且模型来自 BATON_HARNESS_MODEL: %#v", batCatalog)
	}
	batonState := providerByID(t, batCatalog, "baton")
	if batonState.BaseURL != "http://127.0.0.1:9999/v1" || batonState.KeySource != "env:BATON_HARNESS_API_KEY" {
		t.Fatalf("baton 状态不符: %#v", batonState)
	}
}

func newTestManagerWithEnv(t *testing.T, env map[string]string, path string, home func() (string, error)) *Manager {
	t.Helper()
	m := NewManager()
	m.Path = path
	m.HomeDir = home
	m.Getenv = func(key string) string { return env[key] }
	return m
}

func TestExternalAuthDetection(t *testing.T) {
	m, home := newTestManager(t, map[string]string{})
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte(`{"OPENAI_API_KEY":"sk-codex-key-abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{"ANTHROPIC_AUTH_TOKEN":"sk-claude-token-xyz","ANTHROPIC_BASE_URL":"https://claude.proxy"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := m.State()
	openai := providerByID(t, catalog, "openai")
	if !openai.KeyConfigured || openai.KeySource != "codex-auth" || openai.KeyMasked != "sk-…cdef" {
		t.Fatalf("应从 ~/.codex/auth.json 检测 OPENAI_API_KEY: %#v", openai)
	}
	anthropic := providerByID(t, catalog, "anthropic")
	if !anthropic.KeyConfigured || anthropic.KeySource != "claude-settings" || anthropic.BaseURL != "https://claude.proxy" {
		t.Fatalf("应从 ~/.claude/settings.json 检测 Anthropic key/base: %#v", anthropic)
	}
	if catalog.ActiveProvider != "openai" {
		t.Fatalf("外部检测后应自动选 openai（预设顺序靠前），得到 %q", catalog.ActiveProvider)
	}
}

func TestUpdateSaveClearAndCustom(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "sk-openai-env-111111"}
	m, _ := newTestManager(t, env)
	catalog, err := m.Update(UpdateRequest{
		ActiveProvider: "deepseek", ActiveModel: "deepseek-reasoner",
		Provider: &ProviderPatch{
			ID: "deepseek", BaseURL: strPtr("https://ds.example/v1"), APIKey: strPtr("sk-ds-saved-secret-9999"),
			Models: []string{"deepseek-reasoner", "deepseek-custom"}, Model: "deepseek-reasoner",
		},
	})
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if catalog.ActiveProvider != "deepseek" || catalog.ActiveModel != "deepseek-reasoner" {
		t.Fatalf("活动选择不符: %#v", catalog)
	}
	ds := providerByID(t, catalog, "deepseek")
	if !ds.KeyConfigured || ds.KeySource != "settings" || ds.BaseURL != "https://ds.example/v1" || ds.SelectedModel != "deepseek-reasoner" {
		t.Fatalf("保存后的 deepseek 状态不符: %#v", ds)
	}
	if ds.KeyMasked == "sk-ds-saved-secret-9999" || strings.Contains(ds.KeyMasked, "secret") {
		t.Fatalf("keyMasked 不应泄露明文: %q", ds.KeyMasked)
	}
	if _, err := os.Stat(m.Path); err != nil {
		t.Fatalf("应写入 providers.json: %v", err)
	}

	// 清空 settings key 后回退到环境变量（此处 deepseek 环境为空 → 未配置）
	catalog, err = m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "deepseek", ClearKey: true}})
	if err != nil {
		t.Fatal(err)
	}
	ds = providerByID(t, catalog, "deepseek")
	if ds.KeyConfigured {
		t.Fatalf("清空后应未配置 key: %#v", ds)
	}
	if _, err := m.Resolve("deepseek", ""); err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
		t.Fatalf("未配置 key 的 Resolve 错误应提示环境变量: %v", err)
	}
	env["DEEPSEEK_API_KEY"] = "sk-ds-env-222222"
	catalog = m.State()
	ds = providerByID(t, catalog, "deepseek")
	if !ds.KeyConfigured || ds.KeySource != "env:DEEPSEEK_API_KEY" {
		t.Fatalf("settings 清空后应回退 env key: %#v", ds)
	}

	// 切回 openai（模型改为 gpt-4.1）
	catalog, err = m.Update(UpdateRequest{ActiveProvider: "openai", ActiveModel: "gpt-4.1"})
	if err != nil || catalog.ActiveProvider != "openai" || catalog.ActiveModel != "gpt-4.1" {
		t.Fatalf("切换 active 失败: %#v %v", catalog, err)
	}

	// 新增自定义提供商
	catalog, err = m.Update(UpdateRequest{
		ActiveProvider: "myrelay", ActiveModel: "relay-model",
		Provider: &ProviderPatch{
			ID: "myrelay", Label: "我的中转", BaseURL: strPtr("https://relay.example/v1"),
			APIKey: strPtr("sk-relay-secret-123456"), Models: []string{"relay-model"}, Model: "relay-model",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	relay := providerByID(t, catalog, "myrelay")
	if !relay.IsCustom || relay.Label != "我的中转" || relay.Kind != "openai-compatible" || !relay.KeyConfigured {
		t.Fatalf("自定义提供商状态不符: %#v", relay)
	}
	resolved, err := m.Resolve("myrelay", "")
	if err != nil || resolved.Model != "relay-model" || resolved.BalanceProbe != "generic" || resolved.BaseURL != "https://relay.example/v1" {
		t.Fatalf("自定义提供商 Resolve 不符: %#v %v", resolved, err)
	}

	// 校验错误
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "Bad ID!", BaseURL: strPtr("https://x")}}); err == nil {
		t.Fatal("非法 id 应报错")
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "newone", APIKey: strPtr("k")}}); err == nil {
		t.Fatal("新增自定义提供商缺少 baseUrl 应报错")
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openai", BaseURL: strPtr("ftp://bad")}}); err == nil {
		t.Fatal("非法 baseUrl 应报错")
	}
	if _, err := m.Update(UpdateRequest{ActiveProvider: "nope"}); err == nil {
		t.Fatal("未知 activeProvider 应报错")
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "newone2", BaseURL: strPtr("https://ok.test"), Kind: "google"}}); err == nil {
		t.Fatal("不支持的 kind 应报错")
	}
}

func TestResolveModelRefsAndDefaultSelection(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "sk-openai-111111", "DEEPSEEK_API_KEY": "sk-ds-222222"}
	m, _ := newTestManager(t, env)

	resolved, err := m.Resolve("", "")
	if err != nil || resolved.ProviderID != "openai" || resolved.Model != "gpt-6-astra" {
		t.Fatalf("默认解析不符: %#v %v", resolved, err)
	}
	// provider::model 形式
	resolved, err = m.Resolve("", "deepseek::deepseek-chat")
	if err != nil || resolved.ProviderID != "deepseek" || resolved.Model != "deepseek-chat" || resolved.Kind != "openai-compatible" {
		t.Fatalf("provider::model 解析不符: %#v %v", resolved, err)
	}
	// 显式 provider + 未列出的自定义模型名允许
	resolved, err = m.Resolve("openai", "my-custom-model")
	if err != nil || resolved.Model != "my-custom-model" || resolved.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("显式 provider/model 解析不符: %#v %v", resolved, err)
	}
	if _, err := m.Resolve("unknown", ""); err == nil {
		t.Fatal("未知 provider 应报错")
	}
	env["DEEPSEEK_API_KEY"] = ""
	if _, err := m.Resolve("deepseek", "deepseek-chat"); err == nil || !strings.Contains(err.Error(), "未配置 API key") {
		t.Fatalf("缺少 key 应报错: %v", err)
	}
}

func sseReply(w http.ResponseWriter, content string, extraHeaders map[string]string) {
	for k, v := range extraHeaders {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"model\":\"mock-model\",\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", content)
	fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestRouterStreamAndSubscriptionAccount(t *testing.T) {
	var authSeen, modelSeen string
	openaiMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("OpenAI 路径不符: %s", r.URL.Path)
		}
		authSeen = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		modelSeen, _ = body["model"].(string)
		sseReply(w, "router ok", map[string]string{
			"x-codex-plan-type":                 "plus",
			"x-codex-primary-used-percent":      "35",
			"x-codex-primary-resets-in-seconds": "600",
		})
	}))
	defer openaiMock.Close()

	anthMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "sk-anth-test" {
			t.Errorf("Anthropic 请求不符: path=%s key=%s", r.URL.Path, r.Header.Get("x-api-key"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-x\",\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"anthropic ok\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer anthMock.Close()

	m, _ := newTestManager(t, map[string]string{})
	if _, err := m.Update(UpdateRequest{
		ActiveProvider: "openai", ActiveModel: "mock-model",
		Provider: &ProviderPatch{ID: "openai", BaseURL: strPtr(openaiMock.URL), APIKey: strPtr("sk-openai-test"), Models: []string{"mock-model"}, Model: "mock-model"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{
		ID: "anthtest", Label: "Anthropic 测试", Kind: "anthropic", BaseURL: strPtr(anthMock.URL), APIKey: strPtr("sk-anth-test"), Models: []string{"claude-x"},
	}}); err != nil {
		t.Fatal(err)
	}

	resp, err := m.Stream(context.Background(), provider.Request{
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}},
	}, nil)
	if err != nil || resp.Content != "router ok" || authSeen != "Bearer sk-openai-test" || modelSeen != "mock-model" {
		t.Fatalf("Router OpenAI 调用不符: resp=%#v err=%v auth=%q model=%q", resp, err, authSeen, modelSeen)
	}
	if resp.RateLimits == nil || resp.RateLimits.PlanType != "plus" || !resp.RateLimits.IsSubscription {
		t.Fatalf("响应限流快照未透传: %#v", resp.RateLimits)
	}
	if latest := m.LatestRateLimits("openai"); latest == nil || latest.PlanType != "plus" {
		t.Fatalf("Manager 未记录限流快照: %#v", latest)
	}

	// 订阅计划账户：显示下次刷新时间与额度窗口
	account, err := m.Account(context.Background(), "openai")
	if err != nil {
		t.Fatal(err)
	}
	if account.Kind != "subscription" || account.Balance != nil || account.Subscription == nil || account.Subscription.NextResetAt == "" {
		t.Fatalf("订阅账户信息不符: %#v", account)
	}
	if len(account.Subscription.Quotas) == 0 || account.Subscription.Quotas[0].RemainingPercent < 60 {
		t.Fatalf("订阅额度窗口不符: %#v", account.Subscription.Quotas)
	}
	resetAt, err := time.Parse(time.RFC3339, account.Subscription.NextResetAt)
	if err != nil || resetAt.Before(time.Now().Add(500*time.Second)) {
		t.Fatalf("NextResetAt 应约为 600 秒后: %q %v", account.Subscription.NextResetAt, err)
	}

	// 显式路由到 Anthropic 自定义提供商
	resp, err = m.Stream(context.Background(), provider.Request{
		Provider: "anthtest", Model: "claude-x", Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}},
	}, nil)
	if err != nil || resp.Content != "anthropic ok" {
		t.Fatalf("Router Anthropic 调用不符: resp=%#v err=%v", resp, err)
	}
}

func TestAccountBalanceProbesAndQuotaReset(t *testing.T) {
	t.Run("deepseek_balance", func(t *testing.T) {
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/user/balance" || r.Header.Get("Authorization") != "Bearer sk-ds" {
				t.Errorf("DeepSeek 余额请求不符: path=%s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
			}
			fmt.Fprint(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.34","granted_balance":"2.00","topped_up_balance":"10.34"}]}`)
		}))
		defer mock.Close()
		m, _ := newTestManager(t, map[string]string{})
		if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "deepseek", BaseURL: strPtr(mock.URL), APIKey: strPtr("sk-ds")}}); err != nil {
			t.Fatal(err)
		}
		account, err := m.Account(context.Background(), "deepseek")
		if err != nil {
			t.Fatal(err)
		}
		if account.Kind != "api-key" || account.Balance == nil || account.Balance.Display != "CNY 12.34" ||
			account.Balance.Amount == nil || *account.Balance.Amount != 12.34 || account.Error != "" {
			t.Fatalf("DeepSeek 余额结果不符: %#v", account)
		}
	})

	t.Run("openrouter_balance", func(t *testing.T) {
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/key" || r.Header.Get("Authorization") != "Bearer sk-or" {
				t.Errorf("OpenRouter 请求不符: path=%s auth=%s", r.URL.Path, r.Header.Get("Authorization"))
			}
			fmt.Fprint(w, `{"data":{"label":"key","limit":10,"limit_remaining":7.5,"usage":2.5,"limit_reset":"monthly"}}`)
		}))
		defer mock.Close()
		m, _ := newTestManager(t, map[string]string{})
		if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openrouter", BaseURL: strPtr(mock.URL + "/api/v1"), APIKey: strPtr("sk-or")}}); err != nil {
			t.Fatal(err)
		}
		account, err := m.Account(context.Background(), "openrouter")
		if err != nil {
			t.Fatal(err)
		}
		if account.Kind != "api-key" || account.Balance == nil || account.Balance.Display != "$7.50 可用" ||
			!strings.Contains(account.Note, "已用 $2.50") || !strings.Contains(account.Note, "monthly") {
			t.Fatalf("OpenRouter 余额结果不符: %#v", account)
		}
	})

	t.Run("generic_relay_balance", func(t *testing.T) {
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/dashboard/billing/subscription":
				fmt.Fprint(w, `{"hard_limit_usd":10}`)
			case "/v1/dashboard/billing/usage":
				if r.URL.Query().Get("start_date") == "" || r.URL.Query().Get("end_date") == "" {
					t.Error("usage 查询缺少日期参数")
				}
				fmt.Fprint(w, `{"total_usage":250}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer mock.Close()
		m, _ := newTestManager(t, map[string]string{})
		if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "relay", Label: "Relay", BaseURL: strPtr(mock.URL), APIKey: strPtr("sk-relay")}}); err != nil {
			t.Fatal(err)
		}
		account, err := m.Account(context.Background(), "relay")
		if err != nil {
			t.Fatal(err)
		}
		if account.Kind != "api-key" || account.Balance == nil || account.Balance.Display != "$7.50 可用" ||
			account.Balance.Amount == nil || *account.Balance.Amount != 7.5 || !strings.Contains(account.Note, "已用 $2.50") {
			t.Fatalf("通用中转余额结果不符: %#v", account)
		}
	})

	t.Run("unsupported_provider_note", func(t *testing.T) {
		m, _ := newTestManager(t, map[string]string{"OPENAI_API_KEY": "sk-openai-123456"})
		account, err := m.Account(context.Background(), "openai")
		if err != nil {
			t.Fatal(err)
		}
		if account.Kind != "api-key" || account.Balance != nil || !strings.Contains(account.Note, "未提供 API key 余额查询接口") {
			t.Fatalf("未提供余额接口的说明不符: %#v", account)
		}
	})

	t.Run("quota_reset_from_error_message", func(t *testing.T) {
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stamp := time.Now().Add(2 * time.Hour).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprintf(w, `{"error":{"message":"您的限额将在 %s 重置"}}`, stamp)
		}))
		defer mock.Close()
		m, _ := newTestManager(t, map[string]string{})
		if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openai", BaseURL: strPtr(mock.URL), APIKey: strPtr("sk-x")}}); err != nil {
			t.Fatal(err)
		}
		_, err := m.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}}}, nil)
		if err == nil {
			t.Fatal("429 应返回错误")
		}
		account, err := m.Account(context.Background(), "openai")
		if err != nil {
			t.Fatal(err)
		}
		if account.Subscription == nil || account.Subscription.NextResetAt == "" {
			t.Fatalf("错误原文的重置时间应进入账户信息: %#v", account)
		}
	})

	t.Run("account_requires_key", func(t *testing.T) {
		m, _ := newTestManager(t, map[string]string{})
		if _, err := m.Account(context.Background(), "deepseek"); err == nil || !strings.Contains(err.Error(), "未配置 API key") {
			t.Fatalf("无 key 的 Account 应报错: %v", err)
		}
	})
}
