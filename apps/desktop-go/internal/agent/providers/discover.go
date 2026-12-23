package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DiscoverRequest 是 POST /harness/config/discover 的请求体。
// 可传入尚未保存的表单字段（baseUrl/kind/envKey/headers/envHeaders/timeoutMs/apiKey）；
// 省略时回退到已保存 provider 配置与环境检测结果。
type DiscoverRequest struct {
	ProviderID string            `json:"providerId,omitempty"`
	BaseURL    string            `json:"baseUrl,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	EnvKey     string            `json:"envKey,omitempty"`
	APIKey     string            `json:"apiKey,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	EnvHeaders map[string]string `json:"envHeaders,omitempty"`
	TimeoutMs  *int              `json:"timeoutMs,omitempty"`
}

// DiscoverResult 是模型目录检测与连通测试结果。
type DiscoverResult struct {
	ProviderID string      `json:"providerId,omitempty"`
	Endpoint   string      `json:"endpoint"`
	Connected  bool        `json:"connected"`
	LatencyMs  int64       `json:"latencyMs"`
	Models     []ModelInfo `json:"models,omitempty"`
	Error      string      `json:"error,omitempty"`
}

const discoverTimeoutDefaultMs = 15_000

// isOpenCodeGoBaseURL 判断是否 OpenCode Go 网关（/zen/go/v1 或 /inference/go/）。
func isOpenCodeGoBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(strings.TrimRight(parsed.Path, "/"))
	if host != "opencode.ai" && !strings.HasSuffix(host, ".opencode.ai") {
		return false
	}
	return strings.Contains(path, "/go/") || strings.HasSuffix(path, "/go")
}

// modelListEndpoint 从 OpenAI-compatible/Anthropic baseUrl 推导模型列表 endpoint。
func modelListEndpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/models") {
		return base
	}
	for _, suffix := range []string{"/chat/completions", "/messages", "/responses"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	if strings.HasSuffix(base, "/v1") || strings.Contains(base, "/v1/") ||
		strings.HasSuffix(base, "/openai") || strings.Contains(base, "/openai/") {
		return base + "/models"
	}
	return base + "/v1/models"
}

func clampProviderTimeout(value int) (int, error) {
	if value < 0 || value > maxProviderTimeoutMs {
		return 0, fmt.Errorf("timeoutMs 需在 0–%d 之间", maxProviderTimeoutMs)
	}
	return value, nil
}

// Discover 请求提供商模型目录并顺带完成连通测试。
// 网络/鉴权失败放在 DiscoverResult.Error 中返回；仅参数/缺少 key 返回 error。
func (m *Manager) Discover(ctx context.Context, req DiscoverRequest) (DiscoverResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	providerID := strings.ToLower(strings.TrimSpace(req.ProviderID))
	_, rawByID, _ := m.snapshot()
	rt := rawByID[providerID]

	baseURL := strings.TrimSpace(req.BaseURL)
	kind := strings.TrimSpace(req.Kind)
	envKey := strings.TrimSpace(req.EnvKey)
	apiKey := strings.TrimSpace(req.APIKey)
	headers := copyStringMap(req.Headers)
	envHeaders := copyStringMap(req.EnvHeaders)
	timeoutMs := 0
	if req.TimeoutMs != nil {
		timeoutMs = *req.TimeoutMs
	}
	if rt != nil {
		if baseURL == "" {
			baseURL = rt.state.BaseURL
		}
		if kind == "" {
			kind = rt.state.Kind
		}
		if req.Headers == nil {
			headers = copyStringMap(rt.headers)
		}
		if req.EnvHeaders == nil {
			envHeaders = copyStringMap(rt.envHeaders)
		}
		if req.TimeoutMs == nil {
			timeoutMs = rt.timeoutMs
		}
		if apiKey == "" {
			apiKey = rt.apiKey
		}
		if envKey == "" {
			envKey = rt.state.EnvKey
		}
	}
	if preset, ok := presetByID(providerID); ok && baseURL == "" {
		baseURL = preset.BaseURL
	}
	if kind == "" {
		kind = "openai-compatible"
	}
	if kind != "openai-compatible" && kind != "anthropic" {
		return DiscoverResult{}, errors.New("kind 必须是 openai-compatible 或 anthropic")
	}
	if baseURL == "" {
		return DiscoverResult{}, errors.New("缺少 baseUrl")
	}
	if err := validateBaseURL(baseURL); err != nil {
		return DiscoverResult{}, err
	}
	if _, err := clampProviderTimeout(timeoutMs); err != nil {
		return DiscoverResult{}, err
	}
	validatedHeaders, err := validateHeaders(headers, false)
	if err != nil {
		return DiscoverResult{}, err
	}
	validatedEnvHeaders, err := validateHeaders(envHeaders, true)
	if err != nil {
		return DiscoverResult{}, err
	}

	// 凭据回退：请求覆盖 > 已保存/环境解析结果 > 显式 envKey > 预设环境变量。
	if apiKey == "" {
		envs := []string{}
		if envKey != "" {
			envs = []string{envKey}
		} else if preset, ok := presetByID(providerID); ok {
			envs = preset.KeyEnvs
		}
		for _, name := range envs {
			if value := m.getenv(name); value != "" {
				apiKey = value
				break
			}
		}
	}
	if apiKey == "" {
		return DiscoverResult{}, errors.New("未配置 API key")
	}

	requestHeaders := make(map[string]string, len(validatedHeaders)+len(validatedEnvHeaders)+2)
	for name, value := range validatedHeaders {
		requestHeaders[name] = value
	}
	for name, envName := range validatedEnvHeaders {
		if value := m.getenv(envName); value != "" {
			requestHeaders[name] = value
		}
	}
	if isOpenCodeGoBaseURL(baseURL) {
		if _, ok := requestHeaders["x-opencode-session"]; !ok {
			sid := fmt.Sprintf("baton-%d", m.now().UnixNano())
			requestHeaders["x-opencode-session"] = sid
			if _, ok := requestHeaders["x-session-id"]; !ok {
				requestHeaders["x-session-id"] = sid
			}
		}
	}

	effectiveTimeout := timeoutMs
	if effectiveTimeout <= 0 {
		effectiveTimeout = discoverTimeoutDefaultMs
	}
	client := m.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	copiedClient := *client
	copiedClient.Timeout = time.Duration(effectiveTimeout) * time.Millisecond

	endpoint := modelListEndpoint(baseURL)
	result := DiscoverResult{ProviderID: providerID, Endpoint: endpoint}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return DiscoverResult{}, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("User-Agent", "Baton/0.1")
	for name, value := range requestHeaders {
		httpReq.Header.Set(name, value)
	}
	started := time.Now()
	res, err := copiedClient.Do(httpReq)
	result.LatencyMs = time.Since(started).Milliseconds()
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4*1024*1024))
	if err != nil {
		result.Error = "读取模型列表失败: " + err.Error()
		return result, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		message := strings.TrimSpace(string(raw))
		if len(message) > 300 {
			message = message[:300] + "…"
		}
		result.Error = fmt.Sprintf("HTTP %d: %s", res.StatusCode, message)
		return result, nil
	}
	models, err := parseDiscoveredModels(raw)
	if err != nil {
		result.Error = "模型列表解析失败: " + err.Error()
		return result, nil
	}
	result.Connected = true
	result.Models = models
	return result, nil
}

type rawDiscoveredModel struct {
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	DisplayName    string `json:"display_name"`
	Type           string `json:"type"`
	ContextWindow  int    `json:"context_window"`
	ContextLength  int    `json:"context_length"`
	MaxOutput      int    `json:"max_output_tokens"`
	MaxInputTokens int    `json:"max_input_tokens"`
	Limit          *struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
}

func isNonChatModelType(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "embedding", "embeddings", "decision", "decision_model", "image", "images",
		"video", "videos", "audio", "tts", "speech", "transcription", "transcribe",
		"moderation", "rerank", "reranker":
		return true
	default:
		return false
	}
}

func parseDiscoveredModels(raw []byte) ([]ModelInfo, error) {
	var items []json.RawMessage
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err == nil {
		if data, ok := envelope["data"]; ok {
			if err := json.Unmarshal(data, &items); err == nil {
				goto decode
			}
		}
		if models, ok := envelope["models"]; ok {
			if err := json.Unmarshal(models, &items); err == nil {
				goto decode
			}
		}
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}

decode:
	seen := map[string]bool{}
	models := make([]ModelInfo, 0, len(items))
	for _, itemRaw := range items {
		var item rawDiscoveredModel
		if err := json.Unmarshal(itemRaw, &item); err != nil {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.Slug)
		}
		if id == "" || isNonChatModelType(item.Type) {
			continue
		}
		key := strings.ToLower(id)
		if seen[key] {
			continue
		}
		seen[key] = true
		displayName := strings.TrimSpace(item.DisplayName)
		if displayName == "" {
			displayName = strings.TrimSpace(item.Name)
		}
		if displayName == id {
			displayName = ""
		}
		contextWindow := item.ContextWindow
		if contextWindow <= 0 {
			contextWindow = item.ContextLength
		}
		if contextWindow <= 0 && item.Limit != nil {
			contextWindow = item.Limit.Context
		}
		maxOutput := item.MaxOutput
		if maxOutput <= 0 && item.Limit != nil {
			maxOutput = item.Limit.Output
		}
		if contextWindow > 0 && maxOutput >= contextWindow {
			maxOutput = 0
		}
		models = append(models, ModelInfo{
			Slug: id, DisplayName: displayName, ContextWindow: contextWindow,
			MaxOutputTokens: maxOutput, Source: "discovered",
		})
	}
	return models, nil
}
