// Package tool 定义 Harness 工具框架：类型化 schema、校验、执行管线、截断/spill 与并行调度。
package tool

import (
	"context"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
)

// Error 是结构化工具错误（canonical output 的一部分）。
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

// Meta 是执行元信息（不直接展示给模型）。
type Meta struct {
	Truncated   bool   `json:"truncated,omitempty"`
	SpillPath   string `json:"spillPath,omitempty"`
	Bytes       int    `json:"bytes,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	Sandbox     string `json:"sandbox,omitempty"` // full | partial
	SandboxDeny bool   `json:"-"`                 // 内部：触发审批重试标记
	Retryable   bool   `json:"-"`
}

// Outcome 是工具执行结果（canonical output + model render）。
type Outcome struct {
	CallID  string `json:"toolCallId"`
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Data    any    `json:"data,omitempty"`
	Render  string `json:"render"`
	Error   *Error `json:"error,omitempty"`
	Summary string `json:"summary,omitempty"`
	Target  string `json:"target,omitempty"`
	Retain  bool   `json:"retain,omitempty"`
	Pause   bool   `json:"pause,omitempty"`
	Meta    Meta   `json:"meta,omitempty"`
}

// ApprovalRequest 是交给审批器的请求。
type ApprovalRequest struct {
	ApprovalID  string         `json:"approvalId"`
	SessionID   string         `json:"sessionId"`
	TurnID      string         `json:"turnId"`
	Tool        string         `json:"tool"`
	Args        map[string]any `json:"args,omitempty"`
	Risk        string         `json:"risk"`
	Command     string         `json:"command,omitempty"`
	Workspace   string         `json:"workspace"`
	RequestedAt string         `json:"requestedAt"`
	ExpiresAt   string         `json:"expiresAt"`
}

// ApprovalDecision 是审批闭集结果。
const (
	DecisionAllowedOnce = "allowed-once"
	DecisionRejected    = "rejected"
	DecisionCancelled   = "cancelled"
	DecisionUnavailable = "unavailable"
)

// Env 是执行工具时的会话/运行时环境。
type Env struct {
	SessionID       string
	TurnID          string
	Workspace       string
	Mode            string
	MaxOutputTokens int
	SpillDir        string
	Now             func() time.Time
	// Approve 为空时所有 ask 视为 unavailable（fail-closed）。
	Approve func(ctx context.Context, req ApprovalRequest) (string, error)
	// RequestApprovalEvents 由执行器调用 emitter 写事件；为空则跳过。
	Emit func(t event.Type, data map[string]any)
	// RunSubagent 在启用 Explore 子代理时由 loop 注入（M7）。
	RunSubagent func(ctx context.Context, prompt string) (string, error)
	// SubagentActive 表示当前工具调用处于子代理内（禁止递归）。
	SubagentActive bool
	// Elevated 表示本次调用已经过审批提权（跳过沙箱拒绝重试）。
	Elevated bool
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// GateDecision 是权限/沙箱 Gate 对一次工具调用的判定。
type GateDecision struct {
	Allowed  bool
	Elevated bool    // 允许执行，但以提权（danger-full-access）重试本调用
	Result   *Result // Allowed=false 时的拒绝结果（含 Error/Render）
}

// Gate 在工具执行前/沙箱拒绝时做权限、审批与沙箱判定（M5 的 policy.Engine 实现）。
type Gate interface {
	Before(ctx context.Context, call provider.ToolCall, args map[string]any, t *Tool, env Env) GateDecision
	Escalate(ctx context.Context, call provider.ToolCall, args map[string]any, t *Tool, env Env, denied Result) (bool, *Result)
}
