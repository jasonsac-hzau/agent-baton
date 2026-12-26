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
	"strings"
	"time"
)

// AnthropicConfig 是 Anthropic Messages API（及兼容网关）配置。
type AnthropicConfig struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTPClient *http.Client
	MaxRetries int
	RetryDelay time.Duration
	Version    string
	Headers    map[string]string
}

// Anthropic 调用 Anthropic Messages API（/v1/messages，流式 SSE）。
// ZCode 的 anthropic-messages 预设（Anthropic / Kimi / MiniMax / Z.ai 等）共用该协议。
type Anthropic struct {
	cfg AnthropicConfig
}

// NewAnthropic 构造 provider 并填充默认值。
func NewAnthropic(cfg AnthropicConfig) *Anthropic {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = "https://api.anthropic.com/v1"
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
		cfg.MaxRetries = 2
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 500 * time.Millisecond
	}
	if cfg.Version == "" {
		cfg.Version = "2023-06-01"
	}
	return &Anthropic{cfg: cfg}
}

// Name 实现 Provider。
func (a *Anthropic) Name() string { return "anthropic-messages" }

func (a *Anthropic) endpoint() string {
	base := a.cfg.BaseURL
	if strings.HasSuffix(base, "/messages") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	MaxTokens   int                `json:"max_tokens"`
	Temperature *float64           `json:"temperature,omitempty"`
	Stream      bool               `json:"stream"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

func textBlock(text string) map[string]any {
	return map[string]any{"type": "text", "text": text}
}

func buildAnthropicMessages(messages []Message) []anthropicMessage {
	out := make([]anthropicMessage, 0, len(messages)+2)
	pendingRole := ""
	pending := make([]any, 0, 4)
	flush := func() {
		if pendingRole != "" && len(pending) > 0 {
			out = append(out, anthropicMessage{Role: pendingRole, Content: pending})
		}
		pending = make([]any, 0, 4)
	}
	appendBlocks := func(role string, blocks ...any) {
		if len(blocks) == 0 {
			return
		}
		if pendingRole != "" && pendingRole != role {
			flush()
		}
		pendingRole = role
		pending = append(pending, blocks...)
	}
	toolIndex := 0
	for _, msg := range messages {
		switch msg.Role {
		case RoleSystem:
			// System 由 Request.System 传入；兼容消息里混入的 system 就并入用户文本
			if strings.TrimSpace(msg.Content) != "" {
				appendBlocks("user", textBlock(msg.Content))
			}
		case RoleUser:
			if strings.TrimSpace(msg.Content) != "" {
				appendBlocks("user", textBlock(msg.Content))
			}
		case RoleAssistant:
			blocks := make([]any, 0, 1+len(msg.ToolCalls))
			if strings.TrimSpace(msg.Content) != "" {
				blocks = append(blocks, textBlock(msg.Content))
			}
			for _, call := range msg.ToolCalls {
				id := call.ID
				if id == "" {
					toolIndex++
					id = fmt.Sprintf("toolu_%d", toolIndex)
				}
				input := map[string]any{}
				if strings.TrimSpace(call.Arguments) != "" {
					var parsed any
					if err := json.Unmarshal([]byte(call.Arguments), &parsed); err == nil {
						if obj, ok := parsed.(map[string]any); ok {
							input = obj
						}
					}
				}
				blocks = append(blocks, map[string]any{
					"type": "tool_use", "id": id, "name": call.Name, "input": input,
				})
			}
			appendBlocks("assistant", blocks...)
		case RoleTool:
			appendBlocks("user", map[string]any{
				"type": "tool_result", "tool_use_id": msg.ToolCallID, "content": msg.Content,
			})
		}
	}
	flush()
	return out
}

func buildAnthropicRequest(cfg AnthropicConfig, req Request) anthropicRequest {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = cfg.Model
	}
	maxTokens := req.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	tools := make([]anthropicTool, 0, len(req.Tools))
	for _, spec := range req.Tools {
		schema := spec.Parameters
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, anthropicTool{Name: spec.Name, Description: spec.Description, InputSchema: schema})
	}
	return anthropicRequest{
		Model: model, System: req.System, Messages: buildAnthropicMessages(req.Messages),
		Tools: tools, MaxTokens: maxTokens, Temperature: req.Temperature, Stream: true,
	}
}

// Stream 发起带重试的 Anthropic Messages 流式调用。
func (a *Anthropic) Stream(ctx context.Context, req Request, onDelta StreamFunc) (Response, error) {
	body, err := json.Marshal(buildAnthropicRequest(a.cfg, req))
	if err != nil {
		return Response{}, err
	}
	var lastErr error
	attempts := a.cfg.MaxRetries + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		resp, err := a.attempt(ctx, body, onDelta)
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
		delay := a.cfg.RetryDelay * time.Duration(1<<attempt)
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

func (a *Anthropic) attempt(ctx context.Context, body []byte, onDelta StreamFunc) (Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint(), bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	httpReq.Header.Set("anthropic-version", a.cfg.Version)
	if a.cfg.APIKey != "" {
		httpReq.Header.Set("x-api-key", a.cfg.APIKey)
		// 部分 Anthropic 兼容网关只认 Bearer；同时携带以兼容网关。
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.APIKey)
	}
	for name, value := range a.cfg.Headers {
		httpReq.Header.Set(name, value)
	}
	res, err := a.cfg.HTTPClient.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, &APIError{Message: err.Error(), Retryable: true}
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64*1024))
		message := extractAnthropicError(raw)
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
		resp, parseErr := parseAnthropicSSE(ctx, res.Body, onDelta)
		if parseErr == nil {
			resp.RateLimits = ParseRateLimits(res.Header, time.Now())
		}
		return resp, parseErr
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32*1024*1024))
	if err != nil {
		return Response{}, err
	}
	resp, parseErr := parseAnthropicJSON(raw, onDelta)
	if parseErr == nil {
		resp.RateLimits = ParseRateLimits(res.Header, time.Now())
	}
	return resp, parseErr
}

func extractAnthropicError(raw []byte) string {
	var parsed struct {
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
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

type anthropicUsagePayload struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

type anthropicStreamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Model string                 `json:"model"`
		Usage *anthropicUsagePayload `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type     string `json:"type"`
		ID       string `json:"id"`
		Name     string `json:"name"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsagePayload `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type anthropicToolBlock struct {
	id   string
	name string
	args strings.Builder
}

func mapAnthropicStopReason(reason string, hasTools bool) string {
	switch reason {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "end_turn", "stop_sequence", "pause_turn", "refusal":
		return "stop"
	case "":
		if hasTools {
			return "tool_calls"
		}
		return "stop"
	default:
		return reason
	}
}

func anthropicUsageToUsage(input, cacheRead, cacheCreation, output int) Usage {
	totalInput := input + cacheRead + cacheCreation
	return Usage{
		InputTokens: totalInput, CachedInputTokens: cacheRead, OutputTokens: output,
		TotalTokens: totalInput + output,
	}
}

func parseAnthropicSSE(ctx context.Context, body io.Reader, onDelta StreamFunc) (Response, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var out Response
	var text strings.Builder
	var reasoning strings.Builder
	toolBlocks := map[int]*anthropicToolBlock{}
	toolOrder := []int{}
	stopReason := ""
	startInput, startCacheRead, startCacheCreation, outputTokens := 0, 0, 0, 0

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
		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return Response{}, fmt.Errorf("解析 Anthropic 流式响应失败: %w", err)
		}
		switch event.Type {
		case "message_start":
			if event.Message != nil {
				out.Model = event.Message.Model
				if event.Message.Usage != nil {
					startInput = event.Message.Usage.InputTokens
					startCacheRead = event.Message.Usage.CacheReadInputTokens
					startCacheCreation = event.Message.Usage.CacheCreationInputTokens
					outputTokens = event.Message.Usage.OutputTokens
				}
			}
		case "content_block_start":
			if event.ContentBlock != nil {
				switch event.ContentBlock.Type {
				case "text":
					if event.ContentBlock.Text != "" {
						text.WriteString(event.ContentBlock.Text)
						emitDelta(onDelta, DeltaText, event.ContentBlock.Text)
					}
				case "thinking":
					if event.ContentBlock.Thinking != "" {
						reasoning.WriteString(event.ContentBlock.Thinking)
						emitDelta(onDelta, DeltaReasoning, event.ContentBlock.Thinking)
					}
				case "tool_use":
					block := &anthropicToolBlock{id: event.ContentBlock.ID, name: event.ContentBlock.Name}
					toolBlocks[event.Index] = block
					toolOrder = append(toolOrder, event.Index)
				}
			}
		case "content_block_delta":
			if event.Delta != nil {
				switch event.Delta.Type {
				case "text_delta":
					if event.Delta.Text != "" {
						text.WriteString(event.Delta.Text)
						emitDelta(onDelta, DeltaText, event.Delta.Text)
					}
				case "thinking_delta":
					thinking := event.Delta.Thinking
					if thinking == "" {
						thinking = event.Delta.Text
					}
					if thinking != "" {
						reasoning.WriteString(thinking)
						emitDelta(onDelta, DeltaReasoning, thinking)
					}
				case "input_json_delta":
					if block := toolBlocks[event.Index]; block != nil {
						block.args.WriteString(event.Delta.PartialJSON)
					}
				}
			}
		case "message_delta":
			if event.Delta != nil && event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
			if event.Usage != nil {
				if event.Usage.OutputTokens > outputTokens {
					outputTokens = event.Usage.OutputTokens
				}
				if event.Usage.InputTokens > 0 && startInput == 0 {
					startInput = event.Usage.InputTokens
				}
			}
		case "error":
			if event.Error != nil {
				return Response{}, &APIError{Code: event.Error.Type, Message: event.Error.Message}
			}
		case "message_stop":
			// 结束
		}
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, err
	}
	out.Reasoning = reasoning.String()
	out.Content = text.String()
	for _, index := range toolOrder {
		block := toolBlocks[index]
		if block == nil || (block.name == "" && block.id == "") {
			continue
		}
		id := block.id
		if id == "" {
			id = fmt.Sprintf("toolu_%d", index)
		}
		args := strings.TrimSpace(block.args.String())
		if args == "" {
			args = "{}"
		}
		out.ToolCalls = append(out.ToolCalls, ToolCall{ID: id, Name: block.name, Arguments: args})
	}
	out.FinishReason = mapAnthropicStopReason(stopReason, len(out.ToolCalls) > 0)
	out.Usage = anthropicUsageToUsage(startInput, startCacheRead, startCacheCreation, outputTokens)
	return out, nil
}

func parseAnthropicJSON(raw []byte, onDelta StreamFunc) (Response, error) {
	var parsed struct {
		Model   string `json:"model"`
		Content []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string                 `json:"stop_reason"`
		Usage      *anthropicUsagePayload `json:"usage"`
		Error      *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Response{}, fmt.Errorf("解析 Anthropic 响应失败: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Response{}, &APIError{Code: parsed.Error.Type, Message: parsed.Error.Message}
	}
	out := Response{Model: parsed.Model}
	var text strings.Builder
	var reasoning strings.Builder
	for _, block := range parsed.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			reasoning.WriteString(block.Thinking)
		case "tool_use":
			args := "{}"
			if len(block.Input) > 0 {
				args = string(block.Input)
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: block.ID, Name: block.Name, Arguments: args})
		}
	}
	out.Reasoning = reasoning.String()
	out.Content = text.String()
	emitDelta(onDelta, DeltaReasoning, out.Reasoning)
	emitDelta(onDelta, DeltaText, out.Content)
	out.FinishReason = mapAnthropicStopReason(parsed.StopReason, len(out.ToolCalls) > 0)
	if parsed.Usage != nil {
		out.Usage = anthropicUsageToUsage(parsed.Usage.InputTokens, parsed.Usage.CacheReadInputTokens, parsed.Usage.CacheCreationInputTokens, parsed.Usage.OutputTokens)
	}
	return out, nil
}

var _ = errors.Is
