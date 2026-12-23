package policy

import (
	stdctx "context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"baton/internal/agent/provider"
	"baton/internal/agent/sandbox"
	"baton/internal/agent/tool"
)

// Engine 实现 tool.Gate：权限模式 + exec policy + 沙箱预检 + 审批（fail-closed）。
type Engine struct {
	DefaultMode     string
	ApprovalTimeout time.Duration
	Now             func() time.Time

	mu            sync.Mutex
	sessionAllows map[string]map[string]bool
	seq           uint64
}

// NewEngine 构造 Gate 引擎。
func NewEngine(defaultMode string) *Engine {
	if defaultMode == "" {
		defaultMode = "guarded"
	}
	return &Engine{
		DefaultMode: defaultMode, ApprovalTimeout: 10 * time.Minute, Now: time.Now,
		sessionAllows: map[string]map[string]bool{},
	}
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) modeFor(env tool.Env) string {
	mode := strings.ToLower(strings.TrimSpace(env.Mode))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(e.DefaultMode))
	}
	switch mode {
	case "plan", "guarded", "yolo":
		return mode
	default:
		return "guarded"
	}
}

func isWriteTool(name string) bool {
	switch name {
	case "edit_file", "apply_patch", "write_file":
		return true
	}
	return false
}

func isFreeTool(name string) bool {
	switch name {
	case "ask_user", "todo", "skill", "memory_recall":
		return true
	}
	return false
}

func resultPtr(res tool.Result) *tool.Result { return &res }

func denyResult(code, message, hint string) tool.Result {
	return tool.Result{OK: false, Error: &tool.Error{Code: code, Message: message, Hint: hint}}
}

func sandboxDeniedDecision(reason string) tool.GateDecision {
	res := tool.Result{
		OK: false, Error: &tool.Error{Code: "sandbox_denied", Message: "沙箱拒绝: " + reason, Hint: "需要用户批准后提权重试一次"},
		Meta: tool.Meta{SandboxDeny: true},
	}
	return tool.GateDecision{Allowed: false, Result: &res}
}

// Before 实现 tool.Gate：先做策略判定（deny 不可绕过），再做沙箱预检，最后按需审批。
func (e *Engine) Before(ctx stdctx.Context, call provider.ToolCall, args map[string]any, t *tool.Tool, env tool.Env) tool.GateDecision {
	name := t.Name
	if isFreeTool(name) || (t.ReadOnly && name != "run_command") {
		return tool.GateDecision{Allowed: true}
	}
	mode := e.modeFor(env)
	switch mode {
	case "plan":
		if name == "run_command" {
			return e.decideCommand(ctx, call, args, env, mode, ActionDeny)
		}
		return tool.GateDecision{Allowed: false, Result: resultPtr(denyResult("policy_denied", "plan 模式为只读，禁止写操作", "切换到 guarded/yolo 模式后再修改"))}
	case "guarded":
		if name == "run_command" {
			return e.decideCommand(ctx, call, args, env, mode, ActionAsk)
		}
		if isWriteTool(name) {
			return e.checkWriteSandbox(call, args, env, mode)
		}
		key := callAllowKey(call.Name, "", args)
		if e.sessionAllowed(env.SessionID, key) {
			return tool.GateDecision{Allowed: true}
		}
		if outcome := e.requestApprovalOutcome(ctx, call, args, env, "执行工具 "+name+" 需要授权"); outcome != nil {
			return tool.GateDecision{Allowed: false, Result: outcome}
		}
		return tool.GateDecision{Allowed: true}
	case "yolo":
		if name == "run_command" {
			return e.decideCommand(ctx, call, args, env, mode, ActionAllow)
		}
		if isWriteTool(name) {
			return e.checkWriteSandbox(call, args, env, mode)
		}
		return tool.GateDecision{Allowed: true}
	default:
		return tool.GateDecision{Allowed: false, Result: resultPtr(denyResult("policy_denied", "未知权限模式: "+mode, ""))}
	}
}

func (e *Engine) checkWriteSandbox(call provider.ToolCall, args map[string]any, env tool.Env, mode string) tool.GateDecision {
	if env.Elevated {
		return tool.GateDecision{Allowed: true, Elevated: true}
	}
	if rawPath, ok := args["path"].(string); ok && strings.TrimSpace(rawPath) != "" {
		if allowed, reason := sandbox.CheckWritePath(env.Workspace, rawPath, sandbox.ModeForPermission(mode)); !allowed {
			return sandboxDeniedDecision(reason)
		}
	}
	return tool.GateDecision{Allowed: true}
}

func (e *Engine) decideCommand(ctx stdctx.Context, call provider.ToolCall, args map[string]any, env tool.Env, mode string, defaultAction Action) tool.GateDecision {
	command, _ := args["command"].(string)
	execPolicy, _ := LoadExecPolicy(env.Workspace)
	decision := execPolicy.Evaluate(command, defaultAction)
	if decision.Action == ActionDeny {
		hint := "该命令被安全策略禁止"
		if decision.Rule != nil && decision.Rule.Source == "builtin" {
			hint = "内置策略禁止破坏性、网络或提权命令"
		}
		return tool.GateDecision{Allowed: false, Result: resultPtr(denyResult("policy_denied", "命令被策略拒绝: "+decision.Reason, hint))}
	}
	// 用户此前对同一命令选择过“始终允许”：不再重复审批或提示沙箱拒绝。
	key := CommandAllowKey(command)
	if e.sessionAllowed(env.SessionID, key) {
		return tool.GateDecision{Allowed: true, Elevated: true}
	}
	if !env.Elevated {
		if allowed, reason := sandbox.CheckCommand(env.Workspace, command, sandbox.ModeForPermission(mode)); !allowed {
			return sandboxDeniedDecision(reason)
		}
	}
	if decision.Action == ActionAllow {
		return tool.GateDecision{Allowed: true}
	}
	outcome := e.requestApprovalOutcome(ctx, call, args, env, "执行命令: "+truncateRunes(command, 200))
	if outcome != nil {
		return tool.GateDecision{Allowed: false, Result: outcome}
	}
	return tool.GateDecision{Allowed: true}
}

func truncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

func callAllowKey(toolName, command string, args map[string]any) string {
	if command != "" {
		return CommandAllowKey(command)
	}
	encoded, _ := json.Marshal(args)
	return "tool|" + toolName + "|" + string(encoded)
}

func (e *Engine) requestApprovalOutcome(ctx stdctx.Context, call provider.ToolCall, args map[string]any, env tool.Env, risk string) *tool.Result {
	if env.Approve == nil {
		return resultPtr(denyResult("approval_unavailable", "没有可用的审批界面，按拒绝处理（fail-closed）", ""))
	}
	now := e.now()
	timeout := e.ApprovalTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	command, _ := args["command"].(string)
	req := tool.ApprovalRequest{
		ApprovalID: fmt.Sprintf("ap-%d-%d", now.UnixNano(), atomic.AddUint64(&e.seq, 1)),
		SessionID:  env.SessionID, TurnID: env.TurnID, Tool: call.Name, Args: args, Risk: risk, Command: command,
		Workspace: env.Workspace, RequestedAt: now.UTC().Format("2006-01-02T15:04:05.000Z"),
		ExpiresAt: now.Add(timeout).UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	decision, err := env.Approve(ctx, req)
	if err != nil {
		return resultPtr(denyResult("approval_unavailable", "审批过程出错，按拒绝处理: "+err.Error(), ""))
	}
	switch decision {
	case tool.DecisionAllowedOnce:
		return nil
	case "always":
		e.addSessionAllow(env.SessionID, callAllowKey(call.Name, command, args))
		return nil
	case tool.DecisionRejected:
		return resultPtr(denyResult("approval_rejected", "用户拒绝了该操作", "请换一种方式或询问用户"))
	case tool.DecisionCancelled:
		return resultPtr(denyResult("approval_cancelled", "审批已取消", ""))
	default:
		return resultPtr(denyResult("approval_unavailable", "审批不可用或超时（fail-closed）", ""))
	}
}

func (e *Engine) addSessionAllow(sessionID, key string) {
	if sessionID == "" || key == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	set := e.sessionAllows[sessionID]
	if set == nil {
		set = map[string]bool{}
		e.sessionAllows[sessionID] = set
	}
	set[key] = true
}

func (e *Engine) sessionAllowed(sessionID, key string) bool {
	if sessionID == "" || key == "" {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessionAllows[sessionID][key]
}

// SessionAllowCount 返回会话里的 always 白名单条数（测试/可观测用）。
func (e *Engine) SessionAllowCount(sessionID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sessionAllows[sessionID])
}

// Escalate 实现 tool.Gate：沙箱拒绝后请求一次审批，允许则提权重试一次。
func (e *Engine) Escalate(ctx stdctx.Context, call provider.ToolCall, args map[string]any, t *tool.Tool, env tool.Env, denied tool.Result) (bool, *tool.Result) {
	reason := "沙箱拒绝该操作"
	if denied.Error != nil && denied.Error.Message != "" {
		reason = denied.Error.Message
	}
	if env.Approve == nil {
		return false, resultPtr(denyResult("sandbox_denied", reason+"；没有可用的审批界面，按拒绝处理（fail-closed）", ""))
	}
	outcome := e.requestApprovalOutcome(ctx, call, args, env, "沙箱拒绝："+reason+"。是否允许本次提权重试一次？")
	if outcome != nil {
		return false, outcome
	}
	return true, nil
}
