package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"baton/internal/agent/provider"
)

// DefaultMaxOutputTokens 是单次工具结果进入上下文的默认上限（约 8000 字符）。
const DefaultMaxOutputTokens = 2000

// Result 是工具处理函数的返回值（由 Registry 补充 CallID/Name/Meta 等）。
type Result struct {
	OK      bool
	Data    any
	Render  string
	Error   *Error
	Summary string
	Target  string
	Retain  bool
	Pause   bool
	Meta    Meta
}

// Handler 是工具处理函数。
type Handler func(ctx context.Context, args map[string]any, env Env) Result

// Tool 是注册到 Registry 的工具定义。
type Tool struct {
	Name            string
	Description     string
	Parameters      map[string]any
	ReadOnly        bool
	ConcurrencySafe bool
	MaxOutputTokens int
	Timeout         time.Duration
	Handler         Handler
}

// Registry 管理工具定义与执行（校验、超时、输出截断/spill、并行调度）。
type Registry struct {
	mu              sync.RWMutex
	tools           map[string]*Tool
	order           []string
	maxParallel     int
	MaxResultTokens int
	gate            Gate
}

// SetGate 注入权限/审批/沙箱 Gate（M5 的 policy.Engine）。
func (r *Registry) SetGate(gate Gate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gate = gate
}

func (r *Registry) currentGate() Gate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.gate
}

// NewRegistry 构造注册表；默认并行上限 8、单工具结果上限 2000 tokens。
func NewRegistry() *Registry {
	return &Registry{tools: map[string]*Tool{}, maxParallel: 8, MaxResultTokens: DefaultMaxOutputTokens}
}

// SetMaxParallel 设置只读并发安全工具的最大并行度。
func (r *Registry) SetMaxParallel(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > 0 {
		r.maxParallel = n
	}
}

// Register 注册一个工具。
func (r *Registry) Register(t Tool) error {
	if strings.TrimSpace(t.Name) == "" || t.Handler == nil {
		return fmt.Errorf("tool name and handler are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Name]; exists {
		return fmt.Errorf("tool already registered: %s", t.Name)
	}
	if t.Timeout <= 0 {
		t.Timeout = 30 * time.Second
	}
	if t.MaxOutputTokens <= 0 {
		t.MaxOutputTokens = r.MaxResultTokens
		if t.MaxOutputTokens <= 0 {
			t.MaxOutputTokens = DefaultMaxOutputTokens
		}
	}
	copyTool := t
	r.tools[t.Name] = &copyTool
	r.order = append(r.order, t.Name)
	return nil
}

// Get 查询工具。
func (r *Registry) Get(name string) (*Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Names 返回注册顺序的工具名。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.order...)
}

// Specs 返回注册顺序的 provider.ToolSpec。
func (r *Registry) Specs() []provider.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]provider.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		out = append(out, provider.ToolSpec{Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	return out
}

// Execute 执行单次调用（无 callID）。
func (r *Registry) Execute(ctx context.Context, name, rawArgs string, env Env) Outcome {
	return r.executeCall(ctx, provider.ToolCall{Name: name, Arguments: rawArgs}, env)
}

func (r *Registry) executeCall(ctx context.Context, call provider.ToolCall, env Env) Outcome {
	start := time.Now()
	outcome := Outcome{CallID: call.ID, Name: call.Name}
	finish := func(res Result) Outcome {
		outcome.OK = res.OK
		outcome.Data = res.Data
		outcome.Render = res.Render
		outcome.Error = res.Error
		outcome.Summary = res.Summary
		outcome.Target = res.Target
		outcome.Retain = res.Retain
		outcome.Pause = res.Pause
		outcome.Meta = res.Meta
		outcome.Meta.DurationMs = time.Since(start).Milliseconds()
		if outcome.Target == "" {
			outcome.Target = defaultTarget(call.Name, nil)
		}
		if outcome.Summary == "" {
			if outcome.OK {
				outcome.Summary = "完成"
			} else if outcome.Error != nil {
				outcome.Summary = outcome.Error.Message
			} else {
				outcome.Summary = "失败"
			}
		}
		if outcome.Render == "" && outcome.Data != nil {
			if raw, err := json.Marshal(outcome.Data); err == nil {
				outcome.Render = string(raw)
			}
		}
		if outcome.Error != nil {
			outcome.OK = false
			prefix := "Error [" + outcome.Error.Code + "]: " + outcome.Error.Message
			if outcome.Error.Hint != "" {
				prefix += "\nHint: " + outcome.Error.Hint
			}
			if outcome.Render != "" {
				prefix += "\n" + outcome.Render
			}
			outcome.Render = prefix
		}
		if outcome.Render == "" {
			if outcome.OK {
				outcome.Render = "OK"
			} else {
				outcome.Render = "Error [failed]: 工具执行失败"
				if outcome.Error == nil {
					outcome.Error = &Error{Code: "failed", Message: "工具执行失败"}
				}
			}
		}
		return outcome
	}

	tool, ok := r.Get(call.Name)
	if !ok {
		return finish(Result{OK: false, Error: &Error{Code: "unknown_tool", Message: "未知工具: " + call.Name, Hint: "请只使用当前可用的工具"}})
	}
	if err := ctx.Err(); err != nil {
		return finish(Result{OK: false, Error: &Error{Code: "cancelled", Message: "工具执行已取消"}})
	}
	args, err := ParseArgs(call.Arguments)
	if err != nil {
		return finish(Result{OK: false, Error: &Error{Code: "invalid_args", Message: err.Error(), Hint: "请传入合法 JSON 对象"}})
	}
	if issues := ValidateArgs(tool.Parameters, args); len(issues) > 0 {
		return finish(Result{OK: false, Error: &Error{
			Code: "invalid_args", Message: "参数校验失败: " + strings.Join(issues, "; "),
			Hint: "请修正参数后重试", Retryable: true,
		}})
	}
	if resolved := defaultTarget(call.Name, args); resolved != "" {
		outcome.Target = resolved
	}

	gate := r.currentGate()
	if gate != nil {
		decision := gate.Before(ctx, call, args, tool, env)
		if !decision.Allowed {
			if decision.Result != nil && decision.Result.Error != nil && decision.Result.Error.Code == "sandbox_denied" && !env.Elevated {
				retry, escalated := gate.Escalate(ctx, call, args, tool, env, *decision.Result)
				if retry {
					env.Elevated = true
				} else if escalated != nil {
					return finish(*escalated)
				} else {
					return finish(Result{OK: false, Error: &Error{Code: "sandbox_denied", Message: "沙箱拒绝"}})
				}
			} else if decision.Result != nil {
				return finish(*decision.Result)
			} else {
				return finish(Result{OK: false, Error: &Error{Code: "policy_denied", Message: "策略拒绝"}})
			}
		} else if decision.Elevated {
			env.Elevated = true
		}
	}

	runHandler := func() Result {
		runCtx := ctx
		var cancel context.CancelFunc
		if tool.Timeout > 0 {
			runCtx, cancel = context.WithTimeout(ctx, tool.Timeout)
			defer cancel()
		}
		res := invokeHandler(runCtx, tool, args, env)
		if err := runCtx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				res.OK = false
				res.Error = &Error{Code: "timeout", Message: "工具执行超时", Retryable: true}
			} else if ctx.Err() != nil {
				res.OK = false
				res.Error = &Error{Code: "cancelled", Message: "工具执行已取消"}
			}
		}
		return res
	}
	res := runHandler()
	// 处理器运行期发现沙箱拒绝（如子进程权限错误）：审批一次后以提权环境重试一次。
	if gate != nil && !env.Elevated && ctx.Err() == nil &&
		(res.Meta.SandboxDeny || (res.Error != nil && res.Error.Code == "sandbox_denied")) {
		retry, escalated := gate.Escalate(ctx, call, args, tool, env, res)
		if retry {
			env.Elevated = true
			res = runHandler()
		} else if escalated != nil {
			res = *escalated
		}
	}
	if res.Error == nil && !res.OK && res.Render == "" {
		res.Error = &Error{Code: "failed", Message: "工具返回失败"}
	}
	// 输出上限：按 rune 计数（maxTokens*4 字符），超出则头尾截断并 spill 到文件。
	maxChars := tool.MaxOutputTokens * 4
	if maxChars <= 0 {
		maxChars = DefaultMaxOutputTokens * 4
	}
	res.Render, res.Meta = limitOutput(res.Render, maxChars, call.ID, env, res.Meta)
	if res.Target == "" {
		res.Target = defaultTarget(call.Name, args)
	}
	if res.Summary == "" {
		res.Summary = outcome.Summary
	}
	return finish(res)
}

func invokeHandler(ctx context.Context, tool *Tool, args map[string]any, env Env) (result Result) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = Result{OK: false, Error: &Error{Code: "internal", Message: fmt.Sprintf("工具内部错误: %v", recovered)}}
		}
	}()
	return tool.Handler(ctx, args, env)
}

func defaultTarget(name string, args map[string]any) string {
	if args != nil {
		for _, key := range []string{"path", "file", "command", "query", "name", "question"} {
			if raw, ok := args[key].(string); ok && strings.TrimSpace(raw) != "" {
				return truncateText(strings.TrimSpace(raw), 96)
			}
		}
	}
	return name
}

func truncateText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// limitOutput 对模型可见输出做头尾截断；完整内容落盘 spill。
func limitOutput(render string, maxChars int, callID string, env Env, meta Meta) (string, Meta) {
	if maxChars < 128 {
		maxChars = 128
	}
	if utf8.RuneCountInString(render) <= maxChars {
		return render, meta
	}
	runes := []rune(render)
	meta.Truncated = true
	meta.Bytes = len(render)
	spillPath := ""
	if strings.TrimSpace(env.SpillDir) != "" {
		if err := os.MkdirAll(env.SpillDir, 0o755); err == nil {
			name := sanitizeFilePart(callID)
			if name == "" {
				name = "output"
			}
			candidate := filepath.Join(env.SpillDir, name+".log")
			// 避免同一 callID 复用（重复调用时追加序号）
			for suffix := 1; ; suffix++ {
				if _, statErr := os.Stat(candidate); os.IsNotExist(statErr) {
					break
				}
				candidate = filepath.Join(env.SpillDir, fmt.Sprintf("%s-%d.log", name, suffix))
			}
			if err := os.WriteFile(candidate, []byte(render), 0o644); err == nil {
				spillPath = candidate
				meta.SpillPath = candidate
			}
		}
	}
	head := maxChars * 3 / 4
	tail := maxChars / 4
	if head < 1 {
		head = 1
	}
	if tail < 0 {
		tail = 0
	}
	omitted := len(runes) - head - tail
	if omitted < 0 {
		omitted = 0
	}
	location := "未落盘"
	if spillPath != "" {
		location = spillPath
	}
	marker := fmt.Sprintf("\n...[output truncated: %d chars omitted; full output: %s]...\n", omitted, location)
	limited := string(runes[:head]) + marker
	if tail > 0 {
		limited += string(runes[len(runes)-tail:])
	}
	return limited, meta
}

func sanitizeFilePart(raw string) string {
	var builder strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			builder.WriteRune(r)
		}
	}
	if builder.Len() > 64 {
		return builder.String()[:64]
	}
	return builder.String()
}

// ExecuteBatch 执行一批工具调用：连续的只读并发安全调用并行执行（上限 maxParallel），
// 写入/非并发安全调用作为屏障串行执行；结果按调用原始顺序返回。
func (r *Registry) ExecuteBatch(ctx context.Context, calls []provider.ToolCall, env Env) []Outcome {
	outcomes := make([]Outcome, len(calls))
	if len(calls) == 0 {
		return outcomes
	}
	r.mu.RLock()
	maxParallel := r.maxParallel
	r.mu.RUnlock()
	if maxParallel <= 0 {
		maxParallel = 8
	}

	index := 0
	for index < len(calls) {
		if !r.isParallelizable(calls[index].Name) {
			outcomes[index] = r.executeCall(ctx, calls[index], env)
			index++
			continue
		}
		// 收集连续的只读并发安全调用
		end := index
		for end < len(calls) && r.isParallelizable(calls[end].Name) {
			end++
		}
		if end-index == 1 {
			outcomes[index] = r.executeCall(ctx, calls[index], env)
			index++
			continue
		}
		sem := make(chan struct{}, maxParallel)
		var wg sync.WaitGroup
		for i := index; i < end; i++ {
			wg.Add(1)
			go func(position int, call provider.ToolCall) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				outcomes[position] = r.executeCall(ctx, call, env)
			}(i, calls[i])
		}
		wg.Wait()
		index = end
	}
	return outcomes
}

func (r *Registry) isParallelizable(name string) bool {
	tool, ok := r.Get(name)
	return ok && tool.ReadOnly && tool.ConcurrencySafe
}

// Filtered 返回只包含满足 keep 条件的工具的新注册表（共享同一批 handler 定义副本与 Gate）。
// 用于只读子代理：限制可用工具集，不能修改/执行命令。
func (r *Registry) Filtered(keep func(*Tool) bool) *Registry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := NewRegistry()
	out.maxParallel = r.maxParallel
	out.MaxResultTokens = r.MaxResultTokens
	out.gate = r.gate
	for _, name := range r.order {
		tool := r.tools[name]
		if keep == nil || keep(tool) {
			copied := *tool
			out.tools[name] = &copied
			out.order = append(out.order, name)
		}
	}
	return out
}
