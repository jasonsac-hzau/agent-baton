package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"baton/internal/agent/provider"
)

// Name 实现 provider.Provider。
func (m *Manager) Name() string { return "provider-manager" }

// Stream 实现 provider.Provider：按 req.Provider / req.Model（可含 "provider::model"）路由到
// OpenAI-compatible 或 Anthropic Messages 适配器，并记录响应中的限流/订阅快照与额度重置时刻。
func (m *Manager) Stream(ctx context.Context, req provider.Request, onDelta provider.StreamFunc) (provider.Response, error) {
	resolved, err := m.Resolve(req.Provider, req.Model)
	if err != nil {
		return provider.Response{}, &provider.APIError{Code: "provider_config", Message: err.Error()}
	}
	baseReq := req
	baseReq.Provider = resolved.ProviderID
	baseReq.Model = resolved.Model
	httpClient := m.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	if resolved.TimeoutMs > 0 {
		copied := *httpClient
		copied.Timeout = time.Duration(resolved.TimeoutMs) * time.Millisecond
		httpClient = &copied
	}
	headers := make(map[string]string, len(resolved.Headers)+len(resolved.EnvHeaders))
	for name, value := range resolved.Headers {
		headers[name] = value
	}
	// envHeaders 在请求时解析：环境变量不存在或为空时不发送该头（Codex 语义）。
	for name, envName := range resolved.EnvHeaders {
		if value := m.getenv(envName); value != "" {
			headers[name] = value
		}
	}
	// OpenCode Go 建议每个会话带稳定 session 头，部分模型（如 Gemini）缺失会返回 400。
	if isOpenCodeGoBaseURL(resolved.BaseURL) && req.Metadata != nil {
		sid := strings.TrimSpace(req.Metadata["sessionId"])
		if sid == "" {
			sid = strings.TrimSpace(req.Metadata["session_id"])
		}
		if sid != "" {
			if _, ok := headers["x-opencode-session"]; !ok {
				headers["x-opencode-session"] = sid
			}
			if _, ok := headers["x-session-id"]; !ok {
				headers["x-session-id"] = sid
			}
		}
	}
	var client provider.Provider
	switch resolved.Kind {
	case "anthropic":
		client = provider.NewAnthropic(provider.AnthropicConfig{
			BaseURL: resolved.BaseURL, APIKey: resolved.APIKey, Model: resolved.Model,
			HTTPClient: httpClient, MaxRetries: m.MaxRetries, RetryDelay: m.RetryDelay,
			Headers: headers,
		})
	default:
		client = provider.NewOpenAI(provider.OpenAIConfig{
			BaseURL: resolved.BaseURL, APIKey: resolved.APIKey, Model: resolved.Model,
			HTTPClient: httpClient, MaxRetries: m.MaxRetries, RetryDelay: m.RetryDelay,
			Headers: headers,
		})
	}
	resp, callErr := client.Stream(ctx, baseReq, onDelta)
	if callErr != nil {
		var apiErr *provider.APIError
		if errors.As(callErr, &apiErr) && apiErr.ResetAt != "" {
			m.RecordQuotaReset(resolved.ProviderID, apiErr.ResetAt)
		}
		var missingKey *provider.APIError
		if errors.As(callErr, &missingKey) && missingKey.Code == "provider_config" {
			return provider.Response{}, fmt.Errorf("provider configuration: %w", callErr)
		}
		return provider.Response{}, callErr
	}
	if resp.RateLimits != nil {
		m.RecordRateLimits(resolved.ProviderID, resp.RateLimits)
	}
	return resp, nil
}
