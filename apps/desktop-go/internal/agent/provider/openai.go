package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// OpenAIConfig 是 OpenAI-compatible provider 配置。
type OpenAIConfig struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTPClient *http.Client
	MaxRetries int
	RetryDelay time.Duration
	Headers    map[string]string
}

// OpenAI 调用 OpenAI-compatible /chat/completions（流式）。
type OpenAI struct {
	cfg OpenAIConfig
}

// NewOpenAI 构造 provider 并填充默认值。
func NewOpenAI(cfg OpenAIConfig) *OpenAI {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	} else if cfg.MaxRetries == 0 {
		cfg.MaxRetries = 2 // 共 3 次尝试
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 500 * time.Millisecond
	}
	return &OpenAI{cfg: cfg}
}

// ConfigFromEnv 从环境变量读取配置。
//
// BATON_HARNESS_BASE_URL / BATON_HARNESS_API_KEY / BATON_HARNESS_MODEL；
// API key 缺失时回退 OPENAI_API_KEY；base URL 缺失时回退 OPENAI_BASE_URL。
func ConfigFromEnv() (OpenAIConfig, error) {
	cfg := OpenAIConfig{
		BaseURL: firstNonEmpty(os.Getenv("BATON_HARNESS_BASE_URL"), os.Getenv("OPENAI_BASE_URL")),
		APIKey:  firstNonEmpty(os.Getenv("BATON_HARNESS_API_KEY"), os.Getenv("OPENAI_API_KEY")),
		Model:   strings.TrimSpace(os.Getenv("BATON_HARNESS_MODEL")),
	}
	if cfg.Model == "" {
		return cfg, errors.New("未配置模型：请设置 BATON_HARNESS_MODEL")
	}
	if cfg.APIKey == "" && !isLocalBaseURL(cfg.BaseURL) {
		return cfg, errors.New("未配置模型 API key：请设置 BATON_HARNESS_API_KEY")
	}
	return cfg, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func isLocalBaseURL(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "127.0.0.1") || strings.Contains(lower, "localhost") || strings.HasPrefix(lower, "http://[::1]")
}

// Name 实现 Provider。
func (o *OpenAI) Name() string { return "openai-compatible" }

func (o *OpenAI) endpoint() string {
	base := o.cfg.BaseURL
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	if strings.HasSuffix(base, "/v1") || strings.Contains(base, "/v1/") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

// ---- 请求/响应 JSON 结构 ----

type openAIRequest struct {
	Model         string            `json:"model"`
	Messages      []openAIMessage   `json:"messages"`
	Tools         []openAITool      `json:"tools,omitempty"`
	MaxTokens     int               `json:"max_tokens,omitempty"`
	Temperature   *float64          `json:"temperature,omitempty"`
	Stream        bool              `json:"stream"`
	StreamOptions *openAIStreamOpts `json:"stream_options,omitempty"`
}

type openAIStreamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIMessage struct {
	Role             string           `json:"role"`
	Content          string           `json:"content"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	Reasoning        string           `json:"reasoning,omitempty"`
	ToolCalls        []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string           `json:"tool_call_id,omitempty"`
	Name             string           `json:"name,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id,omitempty"`
	Index    *int               `json:"index,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

type openAITool struct {
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type openAIUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details,omitempty"`
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens,omitempty"`
}

func toUsage(raw *openAIUsage) Usage {
	if raw == nil {
		return Usage{}
	}
	cached := raw.PromptCacheHitTokens
	if raw.PromptTokensDetails != nil && raw.PromptTokensDetails.CachedTokens > cached {
		cached = raw.PromptTokensDetails.CachedTokens
	}
	total := raw.TotalTokens
	if total == 0 {
		total = raw.PromptTokens + raw.CompletionTokens
	}
	return Usage{InputTokens: raw.PromptTokens, CachedInputTokens: cached, OutputTokens: raw.CompletionTokens, TotalTokens: total}
}

func buildOpenAIRequest(cfg OpenAIConfig, req Request) openAIRequest {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = cfg.Model
	}
	messages := make([]openAIMessage, 0, len(req.Messages)+1)
	if strings.TrimSpace(req.System) != "" {
		messages = append(messages, openAIMessage{Role: "system", Content: req.System})
	}
	for _, msg := range req.Messages {
		out := openAIMessage{Role: string(msg.Role), Content: msg.Content, ToolCallID: msg.ToolCallID, Name: msg.Name}
		for _, call := range msg.ToolCalls {
			out.ToolCalls = append(out.ToolCalls, openAIToolCall{
				ID: call.ID, Type: "function", Function: openAIFunctionCall{Name: call.Name, Arguments: call.Arguments},
			})
		}
		messages = append(messages, out)
	}
	tools := make([]openAITool, 0, len(req.Tools))
	for _, spec := range req.Tools {
		tools = append(tools, openAITool{
			Type: "function",
			Function: openAIToolFunction{
				Name: spec.Name, Description: spec.Description, Parameters: spec.Parameters,
			},
		})
	}
	out := openAIRequest{
		Model: model, Messages: messages, Tools: tools,
		MaxTokens: req.MaxOutputTokens, Temperature: req.Temperature, Stream: true,
		StreamOptions: &openAIStreamOpts{IncludeUsage: true},
	}
	return out
}

// Stream 发起带重试的流式调用。
func (o *OpenAI) Stream(ctx context.Context, req Request, onDelta StreamFunc) (Response, error) {
	body, err := json.Marshal(buildOpenAIRequest(o.cfg, req))
	if err != nil {
		return Response{}, err
	}
	var lastErr error
	attempts := o.cfg.MaxRetries + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		resp, err := o.attempt(ctx, body, onDelta)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		if !IsRetryable(err) || attempt == attempts-1 {
			break
		}
		delay := o.cfg.RetryDelay * time.Duration(1<<attempt)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Response{}, ctx.Err()
		case <-timer.C:
		}
	}
	return Response{}, lastErr
}

func (o *OpenAI) attempt(ctx context.Context, body []byte, onDelta StreamFunc) (Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint(), bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	if o.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}
	for name, value := range o.cfg.Headers {
		httpReq.Header.Set(name, value)
	}
	res, err := o.cfg.HTTPClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, &APIError{Message: err.Error(), Retryable: true}
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64*1024))
		message := extractErrorMessage(raw)
		apiErr := NormalizeError(res.StatusCode, message)
		now := time.Now()
		if parsed, ok := ParseRetryAfter(res.Header.Get("Retry-After"), now); ok {
			apiErr.RetryAfter = parsed.Sub(now)
			apiErr.ResetAt = parsed.UTC().Format(time.RFC3339)
		}
		if apiErr.ResetAt == "" {
			if limits := ParseRateLimits(res.Header, now); limits != nil {
				if resetUnix, ok := limits.NextResetAt(now); ok {
					apiErr.ResetAt = time.Unix(resetUnix, 0).UTC().Format(time.RFC3339)
				}
			}
		}
		if apiErr.ResetAt == "" {
			if parsed, ok := ParseQuotaResetAt(message, now); ok {
				apiErr.ResetAt = parsed.UTC().Format(time.RFC3339)
				apiErr.Code = "quota_exhausted"
			}
		}
		return Response{}, apiErr
	}
	contentType := strings.ToLower(res.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") {
		resp, err := parseSSEStream(ctx, res.Body, onDelta)
		if err == nil {
			resp.RateLimits = ParseRateLimits(res.Header, time.Now())
		}
		return resp, err
	}
	// 某些网关会忽略 stream=true 直接返回 JSON；兼容解析。
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32*1024*1024))
	if err != nil {
		return Response{}, err
	}
	resp, err := parseNonStreamJSON(raw, onDelta)
	if err == nil {
		resp.RateLimits = ParseRateLimits(res.Header, time.Now())
	}
	return resp, err
}

func extractErrorMessage(raw []byte) string {
	var parsed struct {
		Error *struct {
			Message string `json:"message"`
			Code    string `json:"code"`
			Type    string `json:"type"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &parsed) == nil {
		if parsed.Error != nil && parsed.Error.Message != "" {
			return parsed.Error.Message
		}
		if parsed.Message != "" {
			return parsed.Message
		}
	}
	return string(raw)
}

type sseChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Message      *openAIMessage `json:"message"`
		FinishReason *string        `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

func parseSSEStream(ctx context.Context, body io.Reader, onDelta StreamFunc) (Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var out Response
	var builder strings.Builder
	var reasoning strings.Builder
	toolByIndex := map[int]*ToolCall{}
	toolOrder := []int{}

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if payload == "[DONE]" {
			break
		}
		var chunk sseChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return Response{}, fmt.Errorf("解析流式响应失败: %w", err)
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return Response{}, &APIError{Code: chunk.Error.Code, Message: chunk.Error.Message, Retryable: false}
		}
		if chunk.Model != "" {
			out.Model = chunk.Model
		}
		if chunk.Usage != nil {
			out.Usage = toUsage(chunk.Usage)
		}
		for _, choice := range chunk.Choices {
			deltaReasoning := choice.Delta.ReasoningContent
			if deltaReasoning == "" {
				deltaReasoning = choice.Delta.Reasoning
			}
			if deltaReasoning != "" {
				reasoning.WriteString(deltaReasoning)
				emitDelta(onDelta, DeltaReasoning, deltaReasoning)
			}
			if choice.Delta.Content != "" {
				builder.WriteString(choice.Delta.Content)
				emitDelta(onDelta, DeltaText, choice.Delta.Content)
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := toolByIndex[delta.Index]
				if call == nil {
					call = &ToolCall{}
					toolByIndex[delta.Index] = call
					toolOrder = append(toolOrder, delta.Index)
				}
				if delta.ID != "" {
					call.ID = delta.ID
				}
				if delta.Function.Name != "" {
					call.Name += delta.Function.Name
				}
				call.Arguments += delta.Function.Arguments
			}
			if choice.Message != nil {
				messageReasoning := choice.Message.ReasoningContent
				if messageReasoning == "" {
					messageReasoning = choice.Message.Reasoning
				}
				if messageReasoning != "" && reasoning.Len() == 0 {
					reasoning.WriteString(messageReasoning)
					emitDelta(onDelta, DeltaReasoning, messageReasoning)
				}
				if choice.Message.Content != "" && builder.Len() == 0 {
					builder.WriteString(choice.Message.Content)
					emitDelta(onDelta, DeltaText, choice.Message.Content)
				}
				for index, call := range choice.Message.ToolCalls {
					item := toolByIndex[index]
					if item == nil {
						item = &ToolCall{}
						toolByIndex[index] = item
						toolOrder = append(toolOrder, index)
					}
					item.ID = call.ID
					item.Name = call.Function.Name
					item.Arguments = call.Function.Arguments
				}
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				out.FinishReason = *choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, err
	}
	out.Reasoning = reasoning.String()
	out.Content = builder.String()
	for _, index := range toolOrder {
		call := toolByIndex[index]
		if call == nil {
			continue
		}
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_%d", index)
		}
		out.ToolCalls = append(out.ToolCalls, *call)
	}
	if out.FinishReason == "" {
		if len(out.ToolCalls) > 0 {
			out.FinishReason = "tool_calls"
		} else {
			out.FinishReason = "stop"
		}
	}
	if out.Usage.TotalTokens == 0 {
		out.Usage.TotalTokens = out.Usage.InputTokens + out.Usage.OutputTokens
	}
	return out, nil
}

func parseNonStreamJSON(raw []byte, onDelta StreamFunc) (Response, error) {
	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message      openAIMessage `json:"message"`
			FinishReason string        `json:"finish_reason"`
		} `json:"choices"`
		Usage *openAIUsage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Response{}, fmt.Errorf("解析模型响应失败: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Response{}, &APIError{Code: parsed.Error.Code, Message: parsed.Error.Message}
	}
	out := Response{Model: parsed.Model, Usage: toUsage(parsed.Usage)}
	if len(parsed.Choices) > 0 {
		choice := parsed.Choices[0]
		out.Content = choice.Message.Content
		out.Reasoning = choice.Message.ReasoningContent
		if out.Reasoning == "" {
			out.Reasoning = choice.Message.Reasoning
		}
		out.FinishReason = choice.FinishReason
		for index, call := range choice.Message.ToolCalls {
			id := call.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", index)
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: id, Name: call.Function.Name, Arguments: call.Function.Arguments})
		}
	}
	if out.FinishReason == "" {
		if len(out.ToolCalls) > 0 {
			out.FinishReason = "tool_calls"
		} else {
			out.FinishReason = "stop"
		}
	}
	if out.Usage.TotalTokens == 0 {
		out.Usage.TotalTokens = out.Usage.InputTokens + out.Usage.OutputTokens
	}
	emitDelta(onDelta, DeltaReasoning, out.Reasoning)
	emitDelta(onDelta, DeltaText, out.Content)
	return out, nil
}
