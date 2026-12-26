// Package provider 定义模型调用抽象与 OpenAI-compatible 实现。
package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Role 是模型消息角色。
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall 是模型请求的工具调用（Arguments 为原始 JSON 字符串）。
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Message 是发给模型的一条消息。
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ToolSpec 是暴露给模型的工具定义。
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Request 是一次模型请求。
type Request struct {
	// Provider 是模型提供商 id（空则使用当前活动/provider 管理器默认）。
	Provider        string            `json:"provider,omitempty"`
	Model           string            `json:"model,omitempty"`
	System          string            `json:"system,omitempty"`
	Messages        []Message         `json:"messages"`
	Tools           []ToolSpec        `json:"tools,omitempty"`
	MaxOutputTokens int               `json:"maxOutputTokens,omitempty"`
	Temperature     *float64          `json:"temperature,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// Usage 是 token 用量。
type Usage struct {
	InputTokens       int `json:"inputTokens"`
	CachedInputTokens int `json:"cachedInputTokens"`
	OutputTokens      int `json:"outputTokens"`
	TotalTokens       int `json:"totalTokens"`
}

// Response 是一次模型调用结果。
type Response struct {
	Content      string      `json:"content"`
	Reasoning    string      `json:"reasoning,omitempty"`
	ToolCalls    []ToolCall  `json:"toolCalls,omitempty"`
	Usage        Usage       `json:"usage"`
	FinishReason string      `json:"finishReason"`
	Model        string      `json:"model,omitempty"`
	RateLimits   *RateLimits `json:"rateLimits,omitempty"`
}

// StreamDeltaKind 标识流式增量的种类（正文 / 思考过程）。
type StreamDeltaKind string

const (
	DeltaText      StreamDeltaKind = "text"
	DeltaReasoning StreamDeltaKind = "reasoning"
)

// StreamDelta 是模型流式返回的一段内容。
type StreamDelta struct {
	Kind StreamDeltaKind
	Text string
}

// StreamFunc 接收流式增量（正文或思考过程）。
type StreamFunc func(delta StreamDelta)

// Provider 是模型提供方接口。
type Provider interface {
	// Stream 发起一次调用；onDelta 可能为 nil。
	Stream(ctx context.Context, req Request, onDelta StreamFunc) (Response, error)
	// Name 返回实现名（用于事件记录）。
	Name() string
}

// APIError 是 provider 返回的可分类错误。
type APIError struct {
	Status      int
	Code        string
	Message     string
	Retryable   bool
	ContextFull bool
	RetryAfter  time.Duration
	ResetAt     string // 额度重置时刻（RFC3339，来自 Retry-After/响应头/错误原文）
}

func (e *APIError) Error() string {
	if e.Status > 0 {
		return fmt.Sprintf("model provider HTTP %d: %s", e.Status, e.Message)
	}
	return "model provider: " + e.Message
}

// IsContextOverflow 判断错误是否属于上下文超限（应走溢出阶梯）。
func IsContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.ContextFull
	}
	return false
}

// IsRetryable 判断错误是否可重试。
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable
	}
	return false
}

// NormalizeError 把 HTTP 状态码/消息分类为 APIError。
func NormalizeError(status int, body string) *APIError {
	message := strings.TrimSpace(body)
	if len(message) > 600 {
		message = message[:600] + "…"
	}
	lower := strings.ToLower(message)
	contextFull := strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "context length") ||
		strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "input is too long") ||
		strings.Contains(lower, "too many tokens")
	retryable := status == 429 || status == 408 || status >= 500
	code := ""
	if status == 400 && contextFull {
		code = "context_length_exceeded"
	}
	if message == "" {
		message = fmt.Sprintf("empty error body (status %d)", status)
	}
	return &APIError{Status: status, Code: code, Message: message, Retryable: retryable, ContextFull: contextFull}
}

// ---------------------------------------------------------------------------
// 确定性脚本 provider（golden / 单测用）
// ---------------------------------------------------------------------------

// ScriptStep 是脚本里的一步。Err 非空时返回错误；Delay 用于取消测试。
type ScriptStep struct {
	Response Response
	Err      error
	Delay    time.Duration
}

// Scripted 是按序返回固定结果的 Provider，并记录收到的全部请求。
type Scripted struct {
	mu       sync.Mutex
	queue    []ScriptStep
	requests []Request
	Handler  func(req Request) (Response, error)
}

// NewScripted 用给定响应序列构造脚本 provider。
func NewScripted(steps ...ScriptStep) *Scripted {
	return &Scripted{queue: append([]ScriptStep(nil), steps...)}
}

// Responses 便捷构造：每个 Response 作为一步。
func Responses(responses ...Response) *Scripted {
	steps := make([]ScriptStep, 0, len(responses))
	for _, item := range responses {
		steps = append(steps, ScriptStep{Response: item})
	}
	return NewScripted(steps...)
}

// Name 实现 Provider。
func (s *Scripted) Name() string { return "scripted" }

// Requests 返回已接收的请求副本。
func (s *Scripted) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Remaining 返回脚本剩余步数。
func (s *Scripted) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

// Stream 实现 Provider。
func (s *Scripted) Stream(ctx context.Context, req Request, onDelta StreamFunc) (Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	handler := s.Handler
	var step ScriptStep
	hasStep := len(s.queue) > 0
	if hasStep {
		step = s.queue[0]
		s.queue = s.queue[1:]
	}
	s.mu.Unlock()

	if handler != nil {
		resp, err := handler(req)
		if err == nil {
			emitDelta(onDelta, DeltaReasoning, resp.Reasoning)
			emitDelta(onDelta, DeltaText, resp.Content)
		}
		return resp, err
	}
	if !hasStep {
		return Response{}, &APIError{Code: "script_exhausted", Message: "scripted provider ran out of responses"}
	}
	if step.Delay > 0 {
		timer := time.NewTimer(step.Delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Response{}, ctx.Err()
		case <-timer.C:
		}
	}
	if step.Err != nil {
		return Response{}, step.Err
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	resp := step.Response
	emitDelta(onDelta, DeltaReasoning, resp.Reasoning)
	emitDelta(onDelta, DeltaText, resp.Content)
	if resp.Usage.TotalTokens == 0 {
		resp.Usage.TotalTokens = resp.Usage.InputTokens + resp.Usage.OutputTokens
	}
	if resp.FinishReason == "" {
		if len(resp.ToolCalls) > 0 {
			resp.FinishReason = "tool_calls"
		} else {
			resp.FinishReason = "stop"
		}
	}
	return resp, nil
}

// emitDelta 把文本按块发给 onDelta，模拟流式输出。
func emitDelta(onDelta StreamFunc, kind StreamDeltaKind, content string) {
	if onDelta == nil || content == "" {
		return
	}
	runes := []rune(content)
	const chunk = 24
	for start := 0; start < len(runes); start += chunk {
		end := start + chunk
		if end > len(runes) {
			end = len(runes)
		}
		onDelta(StreamDelta{Kind: kind, Text: string(runes[start:end])})
	}
}
