package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/provider"
)

func intPtr(v int) *int { return &v }

func TestConfigAndAuthStorageSeparated(t *testing.T) {
	m, _ := newTestManager(t, map[string]string{})
	const secret = "sk-auth-only-secret-123456"
	catalog, err := m.Update(UpdateRequest{
		Provider: &ProviderPatch{
			ID: "openai", BaseURL: strPtr("https://api.openai.com/v1"),
			Models: []string{"m1"}, Model: "m1",
		},
		Credential: &CredentialPatch{ProviderID: "openai", APIKey: strPtr(secret)},
	})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	p := providerByID(t, catalog, "openai")
	if !p.KeyConfigured || !p.CredentialSaved || p.KeySource != "settings" || p.KeyMasked == secret {
		t.Fatalf("凭据状态不符: %#v", p)
	}
	raw, _ := json.Marshal(catalog)
	if strings.Contains(string(raw), secret) {
		t.Fatal("响应泄露了明文 key")
	}

	configRaw, err := os.ReadFile(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configRaw), secret) || strings.Contains(string(configRaw), `"apiKey"`) {
		t.Fatalf("providers.json 不应保存 key: %s", configRaw)
	}
	authRaw, err := os.ReadFile(m.authPath())
	if err != nil {
		t.Fatalf("auth.json 未写入: %v", err)
	}
	if !strings.Contains(string(authRaw), secret) {
		t.Fatalf("auth.json 缺少保存的 key: %s", authRaw)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(m.authPath())
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("auth.json 权限应为 0600，得到 %o", perm)
		}
	}

	// credential.clear 只清 auth.json 中的凭据。
	catalog, err = m.Update(UpdateRequest{Credential: &CredentialPatch{ProviderID: "openai", Clear: true}})
	if err != nil {
		t.Fatal(err)
	}
	p = providerByID(t, catalog, "openai")
	if p.KeyConfigured || p.CredentialSaved || p.KeySource != "none" {
		t.Fatalf("清除凭据后状态不符: %#v", p)
	}
}

func TestLegacyProvidersJSONKeyMigrated(t *testing.T) {
	m, _ := newTestManager(t, map[string]string{})
	if err := os.MkdirAll(filepath.Dir(m.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	const legacy = "sk-legacy-in-config-123456"
	legacyConfig := fmt.Sprintf(`{
  "version": 1,
  "activeProvider": "deepseek",
  "activeModel": "deepseek-chat",
  "providers": [{
    "id": "deepseek", "baseUrl": "https://api.deepseek.com/v1",
    "apiKey": %q, "models": ["deepseek-chat"], "model": "deepseek-chat"
  }]
}`, legacy)
	if err := os.WriteFile(m.Path, []byte(legacyConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := m.State()
	ds := providerByID(t, catalog, "deepseek")
	if !ds.KeyConfigured || ds.KeySource != "settings" {
		t.Fatalf("旧版 providers.json 中的 key 应仍可读: %#v", ds)
	}
	resolved, err := m.Resolve("deepseek", "")
	if err != nil || resolved.APIKey != legacy {
		t.Fatalf("旧版 key 解析失败: %#v %v", resolved, err)
	}

	if _, err := m.Update(UpdateRequest{ActiveProvider: "deepseek"}); err != nil {
		t.Fatalf("迁移更新失败: %v", err)
	}
	configRaw, _ := os.ReadFile(m.Path)
	if strings.Contains(string(configRaw), legacy) || strings.Contains(string(configRaw), `"apiKey"`) {
		t.Fatalf("迁移后 providers.json 仍含 key: %s", configRaw)
	}
	authRaw, err := os.ReadFile(m.authPath())
	if err != nil || !strings.Contains(string(authRaw), legacy) {
		t.Fatalf("迁移后 auth.json 未包含 key: %s %v", authRaw, err)
	}
}

func TestEnvKeyPrecedenceAndHeaders(t *testing.T) {
	env := map[string]string{
		"OPENAI_API_KEY":      "sk-openai-preset-env",
		"CUSTOM_OPENAI_KEY":   "sk-custom-env-key",
		"TRACE_ENV":           "trace-123",
		"BATON_HARNESS_MODEL": "",
	}
	var seen []http.Header
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		sseReply(w, "ok", nil)
	}))
	defer mock.Close()

	m, _ := newTestManager(t, env)
	m.MaxRetries = -1
	catalog, err := m.Update(UpdateRequest{
		ActiveProvider: "openai", ActiveModel: "m1",
		Provider: &ProviderPatch{
			ID: "openai", BaseURL: strPtr(mock.URL), Models: []string{"m1"}, Model: "m1",
			EnvKey:     strPtr("CUSTOM_OPENAI_KEY"),
			Headers:    map[string]string{"X-Team": "core"},
			EnvHeaders: map[string]string{"X-Trace": "TRACE_ENV"},
			TimeoutMs:  intPtr(2000),
		},
	})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	openai := providerByID(t, catalog, "openai")
	if openai.KeySource != "env:CUSTOM_OPENAI_KEY" || openai.EnvKey != "CUSTOM_OPENAI_KEY" ||
		openai.DefaultEnvKey != "OPENAI_API_KEY" || openai.TimeoutMs != 2000 ||
		openai.Headers["X-Team"] != "core" || openai.EnvHeaders["X-Trace"] != "TRACE_ENV" {
		t.Fatalf("envKey/headers 状态不符: %#v", openai)
	}
	resp, err := m.Stream(context.Background(), provider.Request{
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}},
	}, nil)
	if err != nil || resp.Content != "ok" {
		t.Fatalf("调用失败: %#v %v", resp, err)
	}
	if len(seen) != 1 || seen[0].Get("Authorization") != "Bearer sk-custom-env-key" ||
		seen[0].Get("X-Team") != "core" || seen[0].Get("X-Trace") != "trace-123" {
		t.Fatalf("请求头/凭据未按 envKey 与 headers 生效: %#v", seen)
	}

	// 保存的 auth.json 凭据优先于显式 envKey。
	catalog, err = m.Update(UpdateRequest{Credential: &CredentialPatch{ProviderID: "openai", APIKey: strPtr("sk-saved-key")}})
	if err != nil {
		t.Fatal(err)
	}
	openai = providerByID(t, catalog, "openai")
	if openai.KeySource != "settings" || !openai.CredentialSaved {
		t.Fatalf("本地凭据应优先于环境变量: %#v", openai)
	}
	resolved, err := m.Resolve("openai", "")
	if err != nil || resolved.APIKey != "sk-saved-key" {
		t.Fatalf("本地凭据解析不符: %#v %v", resolved, err)
	}

	// 环境变量缺失时不发送 envHeaders。
	delete(env, "TRACE_ENV")
	if _, err := m.Update(UpdateRequest{Credential: &CredentialPatch{ProviderID: "openai", Clear: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stream(context.Background(), provider.Request{
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}},
	}, nil); err != nil {
		t.Fatalf("回退 envKey 调用失败: %v", err)
	}
	if seen[1].Get("X-Trace") != "" || seen[1].Get("Authorization") != "Bearer sk-custom-env-key" {
		t.Fatalf("缺失环境变量不应发送该头或应回退 envKey: %#v", seen[1])
	}

	// 显式 envKey 无效值 / 请求头非法应拒绝。
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openai", EnvKey: strPtr("BAD-KEY")}}); err == nil {
		t.Fatal("非法 envKey 应报错")
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openai", Headers: map[string]string{"Bad Header": "x"}}}); err == nil {
		t.Fatal("非法请求头名应报错")
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "openai", TimeoutMs: intPtr(-1)}}); err == nil {
		t.Fatal("负数 timeoutMs 应报错")
	}
}

func TestProviderHeadersApplyToAnthropic(t *testing.T) {
	var got http.Header
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-x\",\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer mock.Close()
	m, _ := newTestManager(t, map[string]string{"ANTHROPIC_API_KEY": "sk-anth"})
	m.MaxRetries = -1
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{
		ID: "anthropic-test", Label: "Anthropic Test", Kind: "anthropic",
		BaseURL: strPtr(mock.URL), Models: []string{"claude-x"},
		Headers: map[string]string{"X-Gateway": "baton"},
	}}); err != nil {
		t.Fatal(err)
	}
	// 自定义提供商没有预设的 ANTHROPIC_API_KEY 候选，用显式 envKey 指向它。
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{ID: "anthropic-test", EnvKey: strPtr("ANTHROPIC_API_KEY")}}); err != nil {
		t.Fatal(err)
	}
	resp, err := m.Stream(context.Background(), provider.Request{
		Provider: "anthropic-test", Model: "claude-x",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}},
	}, nil)
	if err != nil || resp.Content != "ok" {
		t.Fatalf("Anthropic 调用失败: %#v %v", resp, err)
	}
	if got.Get("X-Gateway") != "baton" || got.Get("x-api-key") != "sk-anth" {
		t.Fatalf("Anthropic 请求头不符: %#v", got)
	}
}

func TestProviderTimeoutApplied(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		sseReply(w, "late", nil)
	}))
	defer mock.Close()
	m, _ := newTestManager(t, map[string]string{"OPENAI_API_KEY": "sk-key"})
	m.MaxRetries = -1
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{
		ID: "openai", BaseURL: strPtr(mock.URL), Models: []string{"m"}, TimeoutMs: intPtr(25),
	}}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := m.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}}}, nil)
	if err == nil {
		t.Fatal("超时应返回错误")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时未生效，耗时 %v", elapsed)
	}
}

func TestModelCatalogMetadataAndLimits(t *testing.T) {
	m, _ := newTestManager(t, map[string]string{"DEEPSEEK_API_KEY": "sk-ds"})
	catalog, err := m.Update(UpdateRequest{
		ActiveProvider: "deepseek", ActiveModel: "deepseek-reasoner",
		Provider: &ProviderPatch{
			ID: "deepseek", Models: []string{"deepseek-chat", "deepseek-reasoner", "custom-model"}, Model: "deepseek-reasoner",
			ModelMeta: map[string]ModelMeta{
				"deepseek-reasoner": {DisplayName: "DeepSeek Reasoner", ContextWindow: 64000, MaxOutputTokens: 2048},
				"custom-model":      {ContextWindow: 32000},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ds := providerByID(t, catalog, "deepseek")
	if len(ds.ModelCatalog) != 3 {
		t.Fatalf("模型目录条目不符: %#v", ds.ModelCatalog)
	}
	bySlug := map[string]ModelInfo{}
	for _, info := range ds.ModelCatalog {
		bySlug[info.Slug] = info
	}
	if meta := bySlug["deepseek-reasoner"]; meta.Source != "config" || meta.ContextWindow != 64000 ||
		meta.MaxOutputTokens != 2048 || meta.DisplayName != "DeepSeek Reasoner" {
		t.Fatalf("config 模型元数据不符: %#v", meta)
	}
	if preset := bySlug["deepseek-chat"]; preset.Source != "preset" || preset.ContextWindow != 0 {
		t.Fatalf("预设模型元数据不符: %#v", preset)
	}
	if custom := bySlug["custom-model"]; custom.Source != "config" || custom.ContextWindow != 32000 {
		t.Fatalf("自定义模型元数据不符: %#v", custom)
	}
	if cw, out := m.ModelLimits("deepseek", "deepseek-reasoner"); cw != 64000 || out != 2048 {
		t.Fatalf("ModelLimits 不符: %d %d", cw, out)
	}
	if cw, out := m.ModelLimits("", "deepseek-reasoner"); cw != 64000 || out != 2048 {
		t.Fatalf("空 provider 应按活动提供商解析: %d %d", cw, out)
	}
	if cw, out := m.ModelLimits("deepseek", "unknown"); cw != 0 || out != 0 {
		t.Fatalf("未知模型应返回 0: %d %d", cw, out)
	}

	// 空 meta 清除该模型覆盖；非法 meta 拒绝。
	catalog, err = m.Update(UpdateRequest{Provider: &ProviderPatch{
		ID: "deepseek", ModelMeta: map[string]ModelMeta{"deepseek-reasoner": {}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if cw, _ := m.ModelLimits("deepseek", "deepseek-reasoner"); cw != 0 {
		t.Fatalf("空 meta 应清除覆盖: %d", cw)
	}
	if _, err := m.Update(UpdateRequest{Provider: &ProviderPatch{
		ID: "deepseek", ModelMeta: map[string]ModelMeta{"deepseek-chat": {ContextWindow: 100, MaxOutputTokens: 200}},
	}}); err == nil {
		t.Fatal("最大输出不小于上下文窗口应报错")
	}
}
