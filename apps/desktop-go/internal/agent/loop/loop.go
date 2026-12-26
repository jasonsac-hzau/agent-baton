// Package loop 实现 Harness 的 turn/step 状态机、事件落盘、模型调用、工具调度与压缩钩子。
package loop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	agentctx "baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/memory"
	"baton/internal/agent/policy"
	"baton/internal/agent/provider"
	"baton/internal/agent/tool"
	"baton/internal/harness"
	"baton/internal/workspace"
)

// 常见错误。
var (
	ErrBusy          = errors.New("harness session has an active turn")
	ErrNoWorkspace   = errors.New("workspace is required")
	ErrNotConfigured = errors.New("model provider is not configured")
	ErrNoActiveTurn  = errors.New("no active turn")
)

// Config 是 loop 的运行时配置。
type Config struct {
	Provider           string
	Model              string
	Mode               string
	MaxSteps           int
	MaxWallTime        time.Duration
	MaxOutputTokens    int
	ContextWindow      int
	SafetyMarginRatio  float64
	SummaryThreshold   float64
	EmergencyThreshold float64
	SubagentMaxSteps   int
	SubagentMaxActive  int
	// MemoryExtractMode：off | rules（默认：仅规则提取） | hybrid（规则未命中时调用模型）
	MemoryExtractMode string
	// MemoryDreamInterval：自动 dream 最小间隔；默认 24h，<=0 关闭自动 dream。
	MemoryDreamInterval time.Duration
	Now                 func() time.Time
}

// DefaultConfig 返回默认配置（DESIGN §4/§5）。
func DefaultConfig() Config {
	return Config{
		Mode: "guarded", MaxSteps: 80, MaxWallTime: 30 * time.Minute,
		MaxOutputTokens: 4096, ContextWindow: 200000, SafetyMarginRatio: 0.03,
		SummaryThreshold: 0.8, EmergencyThreshold: 0.9,
		SubagentMaxSteps: 20, SubagentMaxActive: 8,
		MemoryExtractMode: "rules", MemoryDreamInterval: 24 * time.Hour, Now: time.Now,
	}
}

func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// UsableTokens 计算可用输入窗口：窗口 − 输出预留 − 安全边际。
func (c Config) UsableTokens() int {
	return usableTokensFor(c.ContextWindow, c.MaxOutputTokens, c.SafetyMarginRatio)
}

func usableTokensFor(contextWindow, maxOutputTokens int, safetyMarginRatio float64) int {
	if contextWindow <= 0 {
		contextWindow = DefaultConfig().ContextWindow
	}
	if maxOutputTokens <= 0 {
		maxOutputTokens = DefaultConfig().MaxOutputTokens
	}
	margin := int(float64(contextWindow) * safetyMarginRatio)
	usable := contextWindow - maxOutputTokens - margin
	if usable < 1 {
		usable = 1
	}
	return usable
}

// WatermarkLevel 把利用率映射为 UI/事件用的水位档位（不写入模型上下文）。
func WatermarkLevel(u float64) string {
	switch {
	case u >= 0.9:
		return "emergency"
	case u >= 0.8:
		return "compact"
	case u >= 0.7:
		return "critical"
	case u >= 0.6:
		return "warning"
	case u >= 0.5:
		return "notice"
	default:
		return "ok"
	}
}

// ToolRunner 是工具执行器接口（M2 的 tool.Executor 实现）。
type ToolRunner interface {
	Specs() []provider.ToolSpec
	ExecuteBatch(ctx context.Context, calls []provider.ToolCall, env tool.Env) []tool.Outcome
}

// ModelLimitsProvider 由 provider 实现，用于按模型目录解析上下文窗口/最大输出覆盖。
type ModelLimitsProvider interface {
	ModelLimits(providerID, model string) (contextWindow, maxOutputTokens int)
}

// CompactRequest 是压缩钩子的输入。
type CompactRequest struct {
	SessionID       string
	TurnID          string
	Workspace       string
	Mode            string
	Provider        string
	Model           string
	Events          []event.Event
	Prompt          agentctx.Prompt
	Tools           []provider.ToolSpec
	UsableTokens    int
	ContextWindow   int
	MaxOutputTokens int
	// Emit 追加事件并通知订阅者（由 loop 注入；为空时压缩器可用 Store.Append 兜底）。
	Emit func(t event.Type, data map[string]any) (event.Event, error)
}

// CompactResult 表示压缩钩子是否修改了上下文。
type CompactResult struct {
	Changed  bool
	Overflow bool
	Reason   string
}

// Compactor 是压缩引擎接口（M4 的 compact.Engine 实现）。
type Compactor interface {
	Prepare(ctx context.Context, req CompactRequest) (CompactResult, error)
	Overflow(ctx context.Context, req CompactRequest) (CompactResult, error)
}

// RunRequest 是启动一轮执行的输入。
type RunRequest struct {
	SessionID string
	Workspace string
	Text      string
	Mode      string
	Provider  string
	Model     string
	MaxSteps  int
	// ContextWindow / MaxOutputTokens 为本次 turn 的显式覆盖；0 时按模型目录 Metadata 或 Runner 默认值。
	ContextWindow   int
	MaxOutputTokens int
	// Subagent 为 true 时不创建用户可见会话（内部使用）。
	Subagent bool
}

// RunResult 是启动/执行结果。
type RunResult struct {
	SessionID string `json:"sessionId"`
	TurnID    string `json:"turnId"`
	Workspace string `json:"workspace"`
	Mode      string `json:"mode"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
}

type queuedInput struct {
	Text string
	Kind string // steer | inject | followup
}

type activeTurn struct {
	turnID string
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	queue  []queuedInput
	err    error
}

type job struct {
	runner          *Runner
	sessionID       string
	workspace       string
	mode            string
	provider        string
	model           string
	maxSteps        int
	contextWindow   int
	maxOutputTokens int
	turnID          string
	ctx             context.Context
	active          *activeTurn
	turnText        string
	subagent        bool
}

func (j *job) usableTokens() int {
	return usableTokensFor(j.contextWindow, j.maxOutputTokens, j.runner.Config.SafetyMarginRatio)
}

// Runner 持有模型、事件存储、工具、压缩器与活动 turn 表。
type Runner struct {
	Provider  provider.Provider
	Store     *event.Store
	Assembler *agentctx.Assembler
	Tools     ToolRunner
	// SubagentTools 是只读 Explore 子代理可用工具集（不含写工具/命令/explore）。
	SubagentTools ToolRunner
	Compactor     Compactor
	Approvals     *policy.Broker
	Config        Config

	subagentSem chan struct{}
	background  sync.WaitGroup

	mu     sync.Mutex
	active map[string]*activeTurn
	subs   map[string]map[chan event.Event]struct{}
}

// NewRunner 构造 Runner；Provider 可为 nil（运行时返回 ErrNotConfigured）。
func NewRunner(p provider.Provider, store *event.Store, assembler *agentctx.Assembler, cfg Config) *Runner {
	defaults := DefaultConfig()
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = defaults.MaxSteps
	}
	if cfg.MaxWallTime <= 0 {
		cfg.MaxWallTime = defaults.MaxWallTime
	}
	if cfg.MaxOutputTokens <= 0 {
		cfg.MaxOutputTokens = defaults.MaxOutputTokens
	}
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = defaults.ContextWindow
	}
	if cfg.SafetyMarginRatio <= 0 {
		cfg.SafetyMarginRatio = defaults.SafetyMarginRatio
	}
	if cfg.SummaryThreshold <= 0 {
		cfg.SummaryThreshold = defaults.SummaryThreshold
	}
	if cfg.EmergencyThreshold <= 0 {
		cfg.EmergencyThreshold = defaults.EmergencyThreshold
	}
	if cfg.SubagentMaxSteps <= 0 {
		cfg.SubagentMaxSteps = defaults.SubagentMaxSteps
	}
	if cfg.SubagentMaxActive <= 0 {
		cfg.SubagentMaxActive = defaults.SubagentMaxActive
	}
	if cfg.MemoryExtractMode == "" {
		cfg.MemoryExtractMode = defaults.MemoryExtractMode
	}
	if cfg.MemoryDreamInterval == 0 {
		cfg.MemoryDreamInterval = defaults.MemoryDreamInterval
	}
	if cfg.Mode == "" {
		cfg.Mode = defaults.Mode
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if assembler == nil {
		assembler = agentctx.NewAssembler()
	}
	return &Runner{
		Provider: p, Store: store, Assembler: assembler, Config: cfg,
		subagentSem: make(chan struct{}, cfg.SubagentMaxActive),
		active:      map[string]*activeTurn{}, subs: map[string]map[chan event.Event]struct{}{},
	}
}

// Subscribe 订阅某会话的新事件（SSE 用）；返回缓冲 channel 与取消函数。
func (r *Runner) Subscribe(sessionID string) (chan event.Event, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := r.subs[sessionID]
	if set == nil {
		set = map[chan event.Event]struct{}{}
		r.subs[sessionID] = set
	}
	ch := make(chan event.Event, 128)
	set[ch] = struct{}{}
	cancel := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if current := r.subs[sessionID]; current != nil {
			if _, exists := current[ch]; exists {
				delete(current, ch)
				if len(current) == 0 {
					delete(r.subs, sessionID)
				}
			}
		}
	}
	return ch, cancel
}

func (r *Runner) notify(sessionID string, item event.Event) {
	r.mu.Lock()
	set := r.subs[sessionID]
	channels := make([]chan event.Event, 0, len(set))
	for ch := range set {
		channels = append(channels, ch)
	}
	r.mu.Unlock()
	for _, ch := range channels {
		select {
		case ch <- item:
		default: // 订阅者过慢时丢弃，SSE 端可用 since 重新拉取补齐
		}
	}
}

func (r *Runner) emit(sessionID, turnID string, t event.Type, data map[string]any) (event.Event, error) {
	item, err := r.Store.Append(sessionID, turnID, t, data)
	if err == nil {
		r.notify(sessionID, item)
	}
	return item, err
}

func (r *Runner) syncProjection(sessionID string) {
	_, _ = harness.SyncProjection(r.Store, sessionID)
}

func newTurnID() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "turn-" + time.Now().UTC().Format("20060102150405.000")
	}
	return "turn-" + time.Now().UTC().Format("20060102150405") + "-" + hex.EncodeToString(buf)
}

func normalizeMode(raw, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "plan", "guarded", "yolo":
		return strings.ToLower(strings.TrimSpace(raw))
	}
	if fallback == "" {
		return "guarded"
	}
	return fallback
}

func (r *Runner) begin(ctx context.Context, req RunRequest) (*job, RunResult, error) {
	if r.Provider == nil {
		return nil, RunResult{}, ErrNotConfigured
	}
	if r.Store == nil {
		return nil, RunResult{}, errors.New("event store is nil")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, RunResult{}, errors.New("text 不能为空")
	}

	var session *harness.Session
	var err error
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID != "" && !req.Subagent {
		session, err = harness.Load(sessionID)
		if err != nil {
			return nil, RunResult{}, err
		}
		if strings.TrimSpace(req.Workspace) != "" && workspace.Key(req.Workspace) != workspace.Key(session.Workspace) {
			return nil, RunResult{}, errors.New("workspace 与会话所属工作区不一致")
		}
	} else if req.Subagent {
		ws := strings.TrimSpace(req.Workspace)
		if ws == "" {
			return nil, RunResult{}, ErrNoWorkspace
		}
		ws = workspace.Normalize(ws)
		if !workspace.IsDir(ws) {
			return nil, RunResult{}, fmt.Errorf("工作区不存在或不是目录：%s", ws)
		}
		if sessionID == "" {
			sessionID = newSubagentSessionID()
		}
		stamp := event.NowISO()
		session = &harness.Session{ID: sessionID, Workspace: ws, Title: "Explore 子代理", CreatedAt: stamp, UpdatedAt: stamp, Preview: "子代理", Messages: []harness.Message{}}
	} else {
		ws := strings.TrimSpace(req.Workspace)
		if ws == "" {
			return nil, RunResult{}, ErrNoWorkspace
		}
		ws = workspace.Normalize(ws)
		if !workspace.IsDir(ws) {
			return nil, RunResult{}, fmt.Errorf("工作区不存在或不是目录：%s", ws)
		}
		session, err = harness.Create(ws)
		if err != nil {
			return nil, RunResult{}, err
		}
		sessionID = session.ID
	}
	ws := session.Workspace

	// 同一会话同时只允许一个 turn。
	r.mu.Lock()
	if existing := r.active[sessionID]; existing != nil {
		r.mu.Unlock()
		return nil, RunResult{}, ErrBusy
	}
	jobCtx, cancel := context.WithCancel(ctx)
	turnID := newTurnID()
	active := &activeTurn{turnID: turnID, cancel: cancel, done: make(chan struct{})}
	r.active[sessionID] = active
	r.mu.Unlock()

	cleanup := func() {
		r.mu.Lock()
		delete(r.active, sessionID)
		r.mu.Unlock()
		cancel()
		close(active.done)
	}

	mode := normalizeMode(req.Mode, r.Config.Mode)
	providerName := strings.TrimSpace(req.Provider)
	if providerName == "" {
		providerName = strings.TrimSpace(r.Config.Provider)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = r.Config.Model
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = r.Config.MaxSteps
	}
	contextWindow := r.Config.ContextWindow
	maxOutputTokens := r.Config.MaxOutputTokens
	if req.ContextWindow > 0 {
		contextWindow = req.ContextWindow
	}
	if req.MaxOutputTokens > 0 {
		maxOutputTokens = req.MaxOutputTokens
	}
	if limits, ok := r.Provider.(ModelLimitsProvider); ok {
		modelContext, modelOutput := limits.ModelLimits(providerName, model)
		if req.ContextWindow <= 0 && modelContext > 0 {
			contextWindow = modelContext
		}
		if req.MaxOutputTokens <= 0 && modelOutput > 0 {
			maxOutputTokens = modelOutput
		}
	}
	if maxOutputTokens >= contextWindow {
		maxOutputTokens = min(DefaultConfig().MaxOutputTokens, max(1, contextWindow/4))
	}

	// 首次使用事件日志时写入 session.started；旧接口已写入 session.json 的消息做一次性迁移。
	events, readErr := r.Store.Read(sessionID)
	if readErr != nil {
		cleanup()
		return nil, RunResult{}, readErr
	}
	if len(events) == 0 {
		if _, err := r.emit(sessionID, turnID, event.SessionStarted, map[string]any{
			"workspace": ws, "model": model, "mode": mode, "corePromptVersion": agentctx.CorePromptVersion,
		}); err != nil {
			cleanup()
			return nil, RunResult{}, err
		}
		for _, msg := range session.Messages {
			switch msg.Role {
			case "user":
				_, _ = r.emit(sessionID, "", event.UserMessage, map[string]any{"text": msg.Text, "id": msg.ID, "seeded": true})
			case "assistant":
				_, _ = r.emit(sessionID, "", event.ModelResponse, map[string]any{"text": msg.Text, "id": msg.ID, "seeded": true})
			}
		}
	}

	if _, err := r.emit(sessionID, turnID, event.TurnStarted, map[string]any{
		"workspace": ws, "mode": mode, "model": model, "maxSteps": maxSteps,
	}); err != nil {
		cleanup()
		return nil, RunResult{}, err
	}
	if _, err := r.emit(sessionID, turnID, event.UserMessage, map[string]any{"text": text}); err != nil {
		cleanup()
		return nil, RunResult{}, err
	}
	r.syncProjection(sessionID)

	result := RunResult{SessionID: sessionID, TurnID: turnID, Workspace: ws, Mode: mode, Provider: providerName, Model: model}
	return &job{
		runner: r, sessionID: sessionID, workspace: ws, mode: mode, provider: providerName, model: model,
		maxSteps: maxSteps, contextWindow: contextWindow, maxOutputTokens: maxOutputTokens,
		turnID: turnID, ctx: jobCtx, active: active, turnText: text, subagent: req.Subagent,
	}, result, nil
}

// Start 启动一个 turn 并立即返回（HTTP 使用）；执行在后台完成。
func (r *Runner) Start(ctx context.Context, req RunRequest) (RunResult, error) {
	job, result, err := r.begin(ctx, req)
	if err != nil {
		return RunResult{}, err
	}
	go func() {
		_ = job.execute()
	}()
	return result, nil
}

// RunSync 同步执行一个完整 turn（单测/评估使用）。
func (r *Runner) RunSync(ctx context.Context, req RunRequest) (RunResult, error) {
	job, result, err := r.begin(ctx, req)
	if err != nil {
		return RunResult{}, err
	}
	return result, job.execute()
}

func (r *Runner) finishActive(sessionID string, active *activeTurn, err error) {
	r.mu.Lock()
	delete(r.active, sessionID)
	r.mu.Unlock()
	active.mu.Lock()
	active.err = err
	active.mu.Unlock()
	active.cancel()
	close(active.done)
}

// Wait 等待会话当前活动 turn 结束；没有活动 turn 时立即返回 nil。
func (r *Runner) Wait(sessionID string) error {
	r.mu.Lock()
	active := r.active[sessionID]
	r.mu.Unlock()
	if active == nil {
		return nil
	}
	<-active.done
	active.mu.Lock()
	defer active.mu.Unlock()
	return active.err
}

// WaitBackground 等待后置记忆提取/dream 等后台任务完成（测试/优雅关闭用）。
func (r *Runner) WaitBackground() { r.background.Wait() }

// Active 返回会话当前活动 turnID。
func (r *Runner) Active(sessionID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	active := r.active[sessionID]
	if active == nil {
		return "", false
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	return active.turnID, true
}

// Cancel 取消会话当前 turn（turnID 为空或匹配当前 turn 时生效）。
func (r *Runner) Cancel(sessionID, turnID string) error {
	r.mu.Lock()
	active := r.active[sessionID]
	r.mu.Unlock()
	if active == nil {
		return ErrNoActiveTurn
	}
	active.mu.Lock()
	current := active.turnID
	active.mu.Unlock()
	if turnID != "" && turnID != current {
		return fmt.Errorf("turn 不匹配（当前 %s）", current)
	}
	active.cancel()
	return nil
}

// EnqueueInput 追加运行中输入；空闲时 followup 会直接启动新 turn。
func (r *Runner) EnqueueInput(ctx context.Context, sessionID, text, kind string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("text 不能为空")
	}
	if kind == "" {
		kind = "followup"
	}
	if kind != "followup" && kind != "steer" && kind != "inject" {
		return fmt.Errorf("不支持的输入类型: %s", kind)
	}
	r.mu.Lock()
	active := r.active[sessionID]
	r.mu.Unlock()
	if active == nil {
		if kind != "followup" {
			return ErrNoActiveTurn
		}
		session, err := harness.Load(sessionID)
		if err != nil {
			return err
		}
		_, err = r.Start(ctx, RunRequest{SessionID: sessionID, Workspace: session.Workspace, Text: text})
		return err
	}
	active.mu.Lock()
	active.queue = append(active.queue, queuedInput{Text: text, Kind: kind})
	currentTurn := active.turnID
	active.mu.Unlock()
	_, _ = r.emit(sessionID, currentTurn, event.InputQueued, map[string]any{"text": text, "kind": kind})
	return nil
}

func (active *activeTurn) popInputs(kinds ...string) []queuedInput {
	active.mu.Lock()
	defer active.mu.Unlock()
	wanted := map[string]bool{}
	for _, kind := range kinds {
		wanted[kind] = true
	}
	taken := make([]queuedInput, 0, 4)
	kept := active.queue[:0]
	for _, item := range active.queue {
		if wanted[item.Kind] {
			taken = append(taken, item)
		} else {
			kept = append(kept, item)
		}
	}
	active.queue = kept
	return taken
}

func (active *activeTurn) setTurnID(turnID string) {
	active.mu.Lock()
	active.turnID = turnID
	active.mu.Unlock()
}

// execute 运行 turn 主循环。
func (j *job) execute() error {
	r := j.runner
	r.mu.Lock()
	active := r.active[j.sessionID]
	r.mu.Unlock()

	fail := func(reason, message string, extra ...map[string]any) error {
		data := map[string]any{"reason": reason, "error": message}
		if len(extra) > 0 {
			for key, value := range extra[0] {
				data[key] = value
			}
		}
		_, _ = r.emit(j.sessionID, j.turnID, event.TurnFailed, data)
		r.syncProjection(j.sessionID)
		if active != nil {
			r.finishActive(j.sessionID, active, errors.New(message))
		}
		return errors.New(message)
	}
	abort := func(reason string, err error) error {
		_, _ = r.emit(j.sessionID, j.turnID, event.TurnAborted, map[string]any{"reason": reason})
		r.syncProjection(j.sessionID)
		if active != nil {
			r.finishActive(j.sessionID, active, err)
		}
		return err
	}

	timeout := r.Config.MaxWallTime
	turnCtx := j.ctx
	var cancelTimeout context.CancelFunc
	if timeout > 0 {
		turnCtx, cancelTimeout = context.WithTimeout(j.ctx, timeout)
		defer cancelTimeout()
	}

	steps := 0
	lastUserText := j.turnText
	consecutiveFailures := 0
	overflowRetries := 0
	finishRetries := 0
	// 允许一轮内推进多个 turn（followup 队列），直到没有后续输入。
	for {
		steps = 0
		for {
			if err := turnCtx.Err(); err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return abort("max_wall_time", err)
				}
				return abort("cancelled", err)
			}
			if steps >= j.maxSteps {
				return fail("max_steps", fmt.Sprintf("超过最大步数 %d", j.maxSteps))
			}

			// 消费 steer/inject 输入（作为 user 消息追加到尾部）。
			if active != nil {
				for _, input := range active.popInputs("steer", "inject") {
					lastUserText = input.Text
					if _, err := r.emit(j.sessionID, j.turnID, event.UserMessage, map[string]any{"text": input.Text, "inputKind": input.Kind}); err != nil {
						return fail("event_error", err.Error())
					}
					_, _ = r.emit(j.sessionID, j.turnID, event.InputConsumed, map[string]any{"text": input.Text, "kind": input.Kind})
				}
			}

			events, err := r.Store.Read(j.sessionID)
			if err != nil {
				return fail("event_error", err.Error())
			}
			toolSpecs := []provider.ToolSpec{}
			if r.Tools != nil {
				toolSpecs = r.Tools.Specs()
			}
			prompt, err := r.Assembler.Build(agentctx.BuildInput{
				Ctx: turnCtx, Workspace: j.workspace, SessionID: j.sessionID, Events: events, Tools: toolSpecs,
				Mode: j.mode, Model: j.model, UsableTokens: j.usableTokens(),
				MaxOutputTokens: j.maxOutputTokens, Now: r.Config.now(), ForSubagent: j.subagent,
			})
			if err != nil {
				return fail("context_error", err.Error())
			}
			usable := j.usableTokens()

			// 压缩准备（默认 0.8 触发；模型无感水位）。
			if r.Compactor != nil {
				result, compactErr := r.Compactor.Prepare(turnCtx, CompactRequest{
					SessionID: j.sessionID, TurnID: j.turnID, Workspace: j.workspace, Mode: j.mode, Provider: j.provider, Model: j.model,
					Events: events, Prompt: prompt, Tools: toolSpecs, UsableTokens: usable,
					ContextWindow: j.contextWindow, MaxOutputTokens: j.maxOutputTokens,
					Emit: func(t event.Type, data map[string]any) (event.Event, error) {
						return r.emit(j.sessionID, j.turnID, t, data)
					},
				})
				if compactErr != nil {
					if ctxErr := turnCtx.Err(); ctxErr != nil {
						if errors.Is(ctxErr, context.DeadlineExceeded) {
							return abort("max_wall_time", ctxErr)
						}
						return abort("cancelled", ctxErr)
					}
					return fail("compaction_error", compactErr.Error())
				}
				if result.Overflow {
					return fail("context_overflow", "上下文超出窗口且无法压缩")
				}
				if result.Changed {
					events, err = r.Store.Read(j.sessionID)
					if err != nil {
						return fail("event_error", err.Error())
					}
					prompt, err = r.Assembler.Build(agentctx.BuildInput{
						Ctx: turnCtx, Workspace: j.workspace, SessionID: j.sessionID, Events: events, Tools: toolSpecs,
						Mode: j.mode, Model: j.model, UsableTokens: usable,
						MaxOutputTokens: j.maxOutputTokens, Now: r.Config.now(), ForSubagent: j.subagent,
					})
					if err != nil {
						return fail("context_error", err.Error())
					}
				}
			}

			steps++
			u := float64(prompt.EstimatedTokens) / float64(usable)
			stepMetrics := map[string]any{
				"step": steps, "u": u, "level": WatermarkLevel(u),
				"estimatedInputTokens": prompt.EstimatedTokens, "usableTokens": usable,
				"contextWindow": j.contextWindow, "epoch": prompt.Epoch, "layers": prompt.Breakdown,
			}
			if _, err := r.emit(j.sessionID, j.turnID, event.MetricsCheckpoint, stepMetrics); err != nil {
				return fail("event_error", err.Error())
			}
			requestData := map[string]any{
				"step": steps, "provider": j.provider, "model": j.model, "estimatedInputTokens": prompt.EstimatedTokens,
				"usableTokens": usable, "u": u, "epoch": prompt.Epoch, "layers": prompt.Breakdown,
				"tools": toolNames(prompt.Tools),
			}
			if _, err := r.emit(j.sessionID, j.turnID, event.ModelRequest, requestData); err != nil {
				return fail("event_error", err.Error())
			}

			var streamed strings.Builder
			var reasoning strings.Builder
			onDelta := func(delta provider.StreamDelta) {
				if delta.Text == "" {
					return
				}
				if delta.Kind == provider.DeltaReasoning {
					reasoning.WriteString(delta.Text)
					_, _ = r.emit(j.sessionID, j.turnID, event.ModelReasoningDelta, map[string]any{"step": steps, "text": delta.Text})
					return
				}
				streamed.WriteString(delta.Text)
				_, _ = r.emit(j.sessionID, j.turnID, event.ModelDelta, map[string]any{"step": steps, "text": delta.Text})
			}
			callStarted := time.Now()
			response, callErr := r.Provider.Stream(turnCtx, provider.Request{
				Provider: j.provider, Model: j.model, System: prompt.System, Messages: prompt.Messages, Tools: prompt.Tools,
				MaxOutputTokens: j.maxOutputTokens,
				Metadata:        map[string]string{"sessionId": j.sessionID},
			}, onDelta)
			if callErr != nil {
				if ctxErr := turnCtx.Err(); ctxErr != nil {
					if errors.Is(ctxErr, context.DeadlineExceeded) {
						return abort("max_wall_time", ctxErr)
					}
					return abort("cancelled", ctxErr)
				}
				if provider.IsContextOverflow(callErr) && r.Compactor != nil && overflowRetries < 2 {
					overflowRetries++
					result, compactErr := r.Compactor.Overflow(turnCtx, CompactRequest{
						SessionID: j.sessionID, TurnID: j.turnID, Workspace: j.workspace, Mode: j.mode, Provider: j.provider, Model: j.model,
						Events: events, Prompt: prompt, Tools: toolSpecs, UsableTokens: usable,
						ContextWindow: j.contextWindow, MaxOutputTokens: j.maxOutputTokens,
						Emit: func(t event.Type, data map[string]any) (event.Event, error) {
							return r.emit(j.sessionID, j.turnID, t, data)
						},
					})
					if compactErr == nil && !result.Overflow && result.Changed {
						steps-- // 溢出恢复不是模型步
						continue
					}
					if compactErr != nil {
						if ctxErr := turnCtx.Err(); ctxErr != nil {
							if errors.Is(ctxErr, context.DeadlineExceeded) {
								return abort("max_wall_time", ctxErr)
							}
							return abort("cancelled", ctxErr)
						}
					}
					_, _ = r.emit(j.sessionID, j.turnID, event.Warning, map[string]any{"message": "上下文溢出恢复失败"})
					return fail("context_overflow", callErr.Error())
				}
				extra := map[string]any{}
				var apiErr *provider.APIError
				if errors.As(callErr, &apiErr) {
					if apiErr.ResetAt != "" {
						extra["resetAt"] = apiErr.ResetAt
					}
					if apiErr.RetryAfter > 0 {
						extra["retryAfterMs"] = apiErr.RetryAfter.Milliseconds()
					}
					if apiErr.Code != "" {
						extra["providerCode"] = apiErr.Code
					}
				}
				return fail("provider_error", callErr.Error(), extra)
			}
			overflowRetries = 0
			consecutiveFailures = 0

			usageData := map[string]any{
				"inputTokens": response.Usage.InputTokens, "cachedInputTokens": response.Usage.CachedInputTokens,
				"outputTokens": response.Usage.OutputTokens, "totalTokens": response.Usage.TotalTokens,
			}
			durationMs := time.Since(callStarted).Milliseconds()
			if durationMs <= 0 {
				durationMs = 1
			}
			tokensPerSecond := 0.0
			if response.Usage.OutputTokens > 0 {
				tokensPerSecond = float64(int(float64(response.Usage.OutputTokens)*1000.0/float64(durationMs)*100+0.5)) / 100
			}
			responseData := map[string]any{
				"step": steps, "text": response.Content, "reasoning": response.Reasoning, "finishReason": response.FinishReason,
				"provider": j.provider, "model": firstNonEmpty(response.Model, j.model), "usage": usageData,
				"toolCalls": toolCallsToData(response.ToolCalls), "streamed": streamed.Len() > 0,
				"reasoningStreamed": reasoning.Len() > 0,
				"durationMs":        durationMs, "tokensPerSecond": tokensPerSecond,
			}
			if response.RateLimits != nil {
				responseData["rateLimits"] = response.RateLimits
			}
			if _, err := r.emit(j.sessionID, j.turnID, event.ModelResponse, responseData); err != nil {
				return fail("event_error", err.Error())
			}
			if response.Content != "" || response.Reasoning != "" || len(response.ToolCalls) == 0 {
				r.syncProjection(j.sessionID)
			}

			if len(response.ToolCalls) == 0 {
				if response.FinishReason == "length" && finishRetries < 2 {
					finishRetries++
					if _, err := r.emit(j.sessionID, j.turnID, event.UserMessage, map[string]any{
						"text": "上一条回复因长度被截断，请从中断处继续。", "inputKind": "continue",
					}); err != nil {
						return fail("event_error", err.Error())
					}
					continue
				}
				// 当前 turn 完成；如果有 followup 输入，等本轮工具结果都已落库后开启新 turn。
				_, _ = r.emit(j.sessionID, j.turnID, event.TurnCompleted, map[string]any{"reason": "completed", "steps": steps})
				r.syncProjection(j.sessionID)
				r.maybePostTurnMemory(j.sessionID, j.turnID, j.workspace, j.provider, j.model, lastUserText, response.Content)
				if active != nil {
					next := active.popInputs("followup")
					if len(next) > 0 {
						newTurn := newTurnID()
						active.setTurnID(newTurn)
						j.turnID = newTurn
						_, _ = r.emit(j.sessionID, j.turnID, event.TurnStarted, map[string]any{
							"workspace": j.workspace, "mode": j.mode, "model": j.model, "maxSteps": j.maxSteps, "followup": true,
						})
						lastUserText = next[0].Text
						_, _ = r.emit(j.sessionID, j.turnID, event.UserMessage, map[string]any{"text": next[0].Text, "inputKind": "followup"})
						// 其余 followup 放回队列（保持顺序）
						if len(next) > 1 {
							active.mu.Lock()
							active.queue = append(next[1:], active.queue...)
							active.mu.Unlock()
						}
						r.syncProjection(j.sessionID)
						break // 进入下一轮外层 for
					}
				}
				r.finishActive(j.sessionID, active, nil)
				return nil
			}

			// 工具调用阶段。
			for _, call := range response.ToolCalls {
				if _, err := r.emit(j.sessionID, j.turnID, event.ToolCall, map[string]any{
					"toolCallId": call.ID, "name": call.Name, "arguments": call.Arguments,
				}); err != nil {
					return fail("event_error", err.Error())
				}
			}
			outcomes := j.executeTools(turnCtx, response.ToolCalls, steps)

			paused := false
			for _, outcome := range outcomes {
				data := map[string]any{
					"toolCallId": outcome.CallID, "name": outcome.Name, "ok": outcome.OK,
					"render": outcome.Render, "summary": outcome.Summary, "target": outcome.Target,
					"retain": outcome.Retain, "meta": outcome.Meta, "pause": outcome.Pause,
				}
				if outcome.Data != nil {
					data["data"] = outcome.Data
				}
				if outcome.Error != nil {
					data["error"] = outcome.Error.Message
					data["errorCode"] = outcome.Error.Code
				}
				if _, err := r.emit(j.sessionID, j.turnID, event.ToolResult, data); err != nil {
					return fail("event_error", err.Error())
				}
				if outcome.Name == "todo" && outcome.OK {
					if payload, ok := outcome.Data.(map[string]any); ok {
						_, _ = r.emit(j.sessionID, j.turnID, event.TodoUpdated, map[string]any{"items": payload["items"]})
					}
				}
				if outcome.Pause {
					paused = true
				}
			}
			r.syncProjection(j.sessionID)
			if paused {
				_, _ = r.emit(j.sessionID, j.turnID, event.TurnCompleted, map[string]any{"reason": "awaiting_user", "steps": steps})
				r.syncProjection(j.sessionID)
				r.maybePostTurnMemory(j.sessionID, j.turnID, j.workspace, j.provider, j.model, lastUserText, response.Content)
				r.finishActive(j.sessionID, active, nil)
				return nil
			}
			if ctxErr := turnCtx.Err(); ctxErr != nil {
				if errors.Is(ctxErr, context.DeadlineExceeded) {
					return abort("max_wall_time", ctxErr)
				}
				return abort("cancelled", ctxErr)
			}
		}
		// 外层继续：followup 进入新一轮（重置圈数外的变量）。
		_ = consecutiveFailures
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func toolNames(specs []provider.ToolSpec) []string {
	out := make([]string, 0, len(specs))
	for _, spec := range specs {
		out = append(out, spec.Name)
	}
	return out
}

func toolCallsToData(calls []provider.ToolCall) []any {
	out := make([]any, 0, len(calls))
	for _, call := range calls {
		out = append(out, map[string]any{"id": call.ID, "name": call.Name, "arguments": call.Arguments})
	}
	return out
}

// executeTools 调用工具执行器；M1 没有执行器时返回 unsupported 结果，不中断循环。
func (j *job) executeTools(ctx context.Context, calls []provider.ToolCall, step int) []tool.Outcome {
	r := j.runner
	if r.Tools == nil {
		out := make([]tool.Outcome, 0, len(calls))
		for _, call := range calls {
			out = append(out, tool.Outcome{
				CallID: call.ID, Name: call.Name, OK: false,
				Render: fmt.Sprintf("Error: tool execution is not available (%s)", call.Name),
				Error:  &tool.Error{Code: "unsupported", Message: "tool execution is not available"},
			})
		}
		return out
	}
	spillDir := ""
	if r.Store != nil && r.Store.Dir() != "" {
		spillDir = r.Store.Dir() + "/../spill/" + j.sessionID
	}
	env := tool.Env{
		SessionID: j.sessionID, TurnID: j.turnID, Workspace: j.workspace, Mode: j.mode,
		MaxOutputTokens: j.maxOutputTokens, SpillDir: spillDir, Now: r.Config.Now,
		Emit: func(t event.Type, data map[string]any) {
			_, _ = r.emit(j.sessionID, j.turnID, t, data)
		},
		SubagentActive: j.subagent,
	}
	if !j.subagent && r.SubagentTools != nil {
		env.RunSubagent = func(promptCtx context.Context, prompt string) (string, error) {
			return r.runSubagent(promptCtx, j.sessionID, j.turnID, j.workspace, prompt)
		}
	}
	if r.Approvals != nil {
		broker := r.Approvals
		env.Approve = func(approveCtx context.Context, req tool.ApprovalRequest) (string, error) {
			_, _ = r.emit(j.sessionID, j.turnID, event.ToolApprovalRequest, map[string]any{
				"approvalId": req.ApprovalID, "tool": req.Tool, "args": req.Args, "risk": req.Risk,
				"command": req.Command, "workspace": req.Workspace, "expiresAt": req.ExpiresAt,
			})
			decision, err := broker.Request(approveCtx, req)
			if err != nil {
				decision = tool.DecisionUnavailable
			}
			_, _ = r.emit(j.sessionID, j.turnID, event.ToolApprovalResolved, map[string]any{
				"approvalId": req.ApprovalID, "tool": req.Tool, "decision": decision,
			})
			return decision, nil
		}
	}
	return r.Tools.ExecuteBatch(ctx, calls, env)
}

func newSubagentSessionID() string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "sub-" + time.Now().UTC().Format("20060102150405.000")
	}
	return "sub-" + time.Now().UTC().Format("20060102150405") + "-" + hex.EncodeToString(buf)
}

func truncateForEvent(text string, max int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max]) + "…"
}

// runSubagent 执行只读 Explore 子代理：独立上下文/事件日志/只读工具，maxDepth=1、maxActive 限制。
// 返回压缩后的探索报告（≤2000 tokens）；原始轨迹不进入主代理上下文。
func (r *Runner) runSubagent(ctx context.Context, parentSessionID, parentTurnID, workspacePath, prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", errors.New("子代理任务不能为空")
	}
	if r.Store == nil || r.Provider == nil || r.SubagentTools == nil {
		return "", errors.New("子代理运行器未配置")
	}
	select {
	case r.subagentSem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-r.subagentSem }()

	childID := newSubagentSessionID()
	childTurnID := newTurnID()
	if _, err := r.emit(parentSessionID, parentTurnID, event.SubagentStarted, map[string]any{
		"childSessionId": childID, "childTurnId": childTurnID, "task": truncateForEvent(prompt, 200),
	}); err != nil {
		return "", err
	}

	childCfg := r.Config
	childCfg.MaxSteps = childCfg.SubagentMaxSteps
	child := NewRunner(r.Provider, r.Store, r.Assembler, childCfg)
	child.Tools = r.SubagentTools
	// 子代理不可再派生子代理、无审批/压缩；使用 plan 模式强制只读语义。
	_, runErr := child.RunSync(ctx, RunRequest{
		SessionID: childID, Workspace: workspacePath, Text: prompt, Mode: "plan", MaxSteps: childCfg.SubagentMaxSteps, Subagent: true,
	})
	if runErr != nil {
		_, _ = r.emit(parentSessionID, parentTurnID, event.SubagentCompleted, map[string]any{
			"childSessionId": childID, "ok": false, "error": runErr.Error(),
		})
		return "", runErr
	}
	events, readErr := r.Store.Read(childID)
	report := ""
	if readErr == nil {
		for _, item := range events {
			if item.Type == event.ModelResponse {
				if text := event.String(item.Data, "text"); strings.TrimSpace(text) != "" {
					report = text
				}
			}
		}
	}
	if strings.TrimSpace(report) == "" {
		report = "(子代理未产生文本报告)"
	}
	if agentctx.EstimateText(report) > 2000 {
		report, _ = agentctx.TruncateToTokens(report, 2000)
	}
	_, _ = r.emit(parentSessionID, parentTurnID, event.SubagentCompleted, map[string]any{
		"childSessionId": childID, "ok": true,
		"reportTokens": agentctx.EstimateText(report), "textPreview": truncateForEvent(report, 200),
	})
	return report, nil
}

// maybePostTurnMemory 在 turn 完成后（非阻塞）执行记忆提取与按间隔的自动 dream。
// 仅在用户消息含长期提示词（记住/以后/偏好/always/never 等）时触发，避免每轮无谓 I/O 或模型调用。
func (r *Runner) maybePostTurnMemory(sessionID, turnID, workspace, providerID, model, userText, assistantText string) {
	mode := strings.ToLower(strings.TrimSpace(r.Config.MemoryExtractMode))
	if mode == "" || mode == "off" || strings.TrimSpace(workspace) == "" || strings.TrimSpace(userText) == "" {
		return
	}
	if mode != "rules" && mode != "hybrid" {
		mode = "rules"
	}
	if !memory.MatchExtractionCue(userText) {
		return
	}
	r.background.Add(1)
	go func() {
		defer r.background.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var extractor memory.Extractor
		if mode == "hybrid" && r.Provider != nil {
			extractor = &memory.LLMExtractor{Provider: r.Provider, ProviderID: providerID, Model: model, Timeout: 20 * time.Second}
		}
		now := r.Config.now()
		result := memory.ProcessTurn(ctx, workspace, memory.TurnInput{
			SessionID: sessionID, TurnID: turnID, UserText: userText, AssistantText: assistantText,
		}, memory.TurnOptions{
			Mode: mode, Extractor: extractor, Now: now,
			DreamInterval: r.Config.MemoryDreamInterval,
			DreamOptions:  memory.DreamOptions{Now: now},
		})
		for _, saved := range result.Saved {
			_, _ = r.emit(sessionID, turnID, event.MemorySaved, map[string]any{
				"id": saved.Entry.ID, "name": saved.Entry.Name, "type": saved.Entry.Type,
				"scope": saved.Entry.Scope, "action": saved.Action, "source": saved.Entry.Source,
			})
		}
		if result.DreamRan {
			_, _ = r.emit(sessionID, turnID, event.MemoryDreamed, map[string]any{
				"before": result.Dream.Before, "after": result.Dream.After,
				"archived": len(result.Dream.ArchivedIDs), "updated": len(result.Dream.UpdatedIDs),
				"merged": len(result.Dream.MergedIDs), "modelUsed": result.Dream.ModelUsed,
			})
		}
		for _, warning := range result.Warnings {
			_, _ = r.emit(sessionID, turnID, event.Warning, map[string]any{"code": "memory_extract", "message": warning})
		}
	}()
}
