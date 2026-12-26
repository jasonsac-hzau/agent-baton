package server

import (
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"baton/internal/agent/compact"
	"baton/internal/agent/context"
	"baton/internal/agent/event"
	"baton/internal/agent/loop"
	"baton/internal/agent/memory"
	"baton/internal/agent/policy"
	"baton/internal/agent/providers"
	"baton/internal/agent/skills"
	"baton/internal/agent/subagent"
	"baton/internal/agent/tool"
	"baton/internal/agent/tools"
	"baton/internal/domain"
	"baton/internal/harness"
	"baton/internal/shared/codes"
	"baton/internal/winfocus"
	"baton/internal/workspace"
)

// Service 是业务层：HTTP handler 与 Wails bindings 共用同一套实现。
//
// 为什么单独一层：
//   - HTTP 路径（baton serve / 浏览器调试）要 Bearer + Host 校验；
//   - 桌面路径（Wails bindings）没有端口也没有 token，直接调这些方法。
//
// 两边的参数校验、payload 形状必须一致，所以都收敛到这里，handler 只做
// HTTP 编解码的翻译。参数里的 workspace 为空时与 HTTP 缺省语义相同：
// 注册表 active → Root。
type Service struct {
	Root string
	// Agent 是内置 Harness 运行时（事件日志 + loop + provider + 工具/压缩/审批）。
	Agent *loop.Runner
	// Providers 管理多来源模型 key / 模型选择 / 余额与订阅信息。
	Providers *providers.Manager
	// WorkspacePicker 是桌面壳注入的原生文件夹选择器；浏览器 serve 下为空。
	WorkspacePicker func() (string, error)
	// HarnessStreamInfo 是桌面壳启动的本地 WebSocket 事件流地址与临时 token；
	// 仅桌面模式注入，浏览器 serve 仍走 SSE。
	HarnessStreamInfo func() (url string, token string)
}

// NewService 构造业务服务；root 是缺省工作区（注册表为空时的兜底）。
func NewService(root string) *Service {
	cfg := loop.DefaultConfig()
	if raw := strings.TrimSpace(os.Getenv("BATON_HARNESS_MODE")); raw != "" {
		cfg.Mode = raw
	}
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("BATON_HARNESS_MEMORY_EXTRACT"))); raw != "" {
		cfg.MemoryExtractMode = raw
	}
	if raw := strings.TrimSpace(os.Getenv("BATON_HARNESS_MEMORY_DREAM_INTERVAL")); raw != "" {
		if raw == "off" || raw == "0" {
			cfg.MemoryDreamInterval = -1
		} else if parsed, err := time.ParseDuration(raw); err == nil {
			cfg.MemoryDreamInterval = parsed
		}
	}
	mgr := providers.NewManager()
	store := event.NewStore(harness.SessionsDir())
	assembler := context.NewAssembler()
	assembler.MemorySelector = &memory.ModelSelector{Provider: mgr, Model: cfg.Model, Timeout: 20 * time.Second}
	runner := loop.NewRunner(mgr, store, assembler, cfg)
	runner.Compactor = compact.NewEngine(store, mgr, compact.DefaultConfig())
	registry := tool.NewRegistry()
	if err := tools.RegisterAll(registry); err != nil {
		// 内置工具注册失败属于编程错误，保留 nil 让 /run 报未初始化而不是静默降级
		runner.Tools = nil
	} else {
		_ = skills.RegisterTool(registry)
		_ = memory.RegisterRecallTool(registry)
		_ = memory.RegisterSaveTool(registry)
		_ = subagent.RegisterTool(registry)
		registry.SetGate(policy.NewEngine(cfg.Mode))
		runner.Approvals = policy.NewBroker(10 * time.Minute)
		runner.Tools = registry
		excluded := map[string]bool{"ask_user": true, "explore": true, "skill": true, "memory_recall": true}
		runner.SubagentTools = registry.Filtered(func(t *tool.Tool) bool {
			return t.ReadOnly && t.ConcurrencySafe && !excluded[t.Name]
		})
	}
	return &Service{Root: root, Agent: runner, Providers: mgr}
}

// resolveArg 把显式传入的 workspace 解析成绝对路径；空串走缺省链。
func (s *Service) resolveArg(workspacePath string) (string, error) {
	if workspacePath != "" {
		u := &url.URL{RawQuery: url.Values{"workspace": {workspacePath}}.Encode()}
		return s.resolveWorkspace(u)
	}
	return s.resolveWorkspace(&url.URL{})
}

func clampLimit(limit, fallback int) int {
	if limit <= 0 {
		return fallback
	}
	if limit > 200 {
		return 200
	}
	return limit
}

// ---------------------------------------------------------------------------
// 读视图（bindings 入口）
// ---------------------------------------------------------------------------

// Messages 是 GET /messages 的等价入口（群聊传 agent="all"）。
func (s *Service) Messages(workspacePath, agent string, limit int, before, since string) (MessagesPayload, error) {
	root, err := s.resolveArg(workspacePath)
	if err != nil {
		return MessagesPayload{}, err
	}
	if agent == "" {
		agent = "all"
	}
	return s.collectMessages(root, agent, clampLimit(limit, 60), before, since)
}

// Timeline 是 GET /timeline 的等价入口。
func (s *Service) Timeline(workspacePath string, limit int) (TimelinePayload, error) {
	root, err := s.resolveArg(workspacePath)
	if err != nil {
		return TimelinePayload{}, err
	}
	return s.collectTimeline(root, clampLimit(limit, 200)), nil
}

// Turns 是 GET /turns 的等价入口。
func (s *Service) Turns(workspacePath, agent string, limit int, detail string) (TurnsPayload, error) {
	root, err := s.resolveArg(workspacePath)
	if err != nil {
		return TurnsPayload{}, err
	}
	if agent == "" {
		agent = agentWorkbuddy
	}
	return s.collectTurns(root, agent, clampLimit(limit, 20), detail)
}

// ---------------------------------------------------------------------------
// 工作区
// ---------------------------------------------------------------------------

// Workspaces 是 GET /workspaces 的等价入口。
func (s *Service) Workspaces() WorkspaceList {
	return s.workspaceList(workspace.LoadRegistry())
}

// AddWorkspace 是 POST /workspaces 的等价入口。
func (s *Service) AddWorkspace(path, alias string) (WorkspaceList, error) {
	path = workspace.Normalize(path)
	if path == "" {
		return WorkspaceList{}, codes.New(codes.Usage, "path 不能为空")
	}
	if !workspace.IsDir(path) {
		return WorkspaceList{}, codes.New(codes.Usage, "目录不存在："+path)
	}
	next := workspace.Add(workspace.LoadRegistry(), path, alias)
	if err := workspace.SaveRegistry(next); err != nil {
		return WorkspaceList{}, codes.Newf(codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
	}
	workspace.InvalidateDiscovery()
	return s.workspaceList(next), nil
}

// RemoveWorkspace 是 DELETE /workspaces 的等价入口（只移出注册表，不动磁盘）。
func (s *Service) RemoveWorkspace(path string) (WorkspaceList, error) {
	next := workspace.Remove(workspace.LoadRegistry(), path)
	if err := workspace.SaveRegistry(next); err != nil {
		return WorkspaceList{}, codes.Newf(codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
	}
	return s.workspaceList(next), nil
}

// SetActive 是 POST /workspaces/active 的等价入口；返回新的 active 路径。
func (s *Service) SetActive(path string) (string, error) {
	registry := workspace.LoadRegistry()
	if workspace.FindRecord(registry, path) == nil {
		return "", codes.New(codes.Usage, "该工作区未纳管，请先添加")
	}
	next := workspace.SetActive(registry, path)
	if err := workspace.SaveRegistry(next); err != nil {
		return "", codes.Newf(codes.Internal, "保存注册表失败", map[string]any{"reason": err.Error()})
	}
	if next.ActivePath == nil {
		return "", nil
	}
	return *next.ActivePath, nil
}

// ---------------------------------------------------------------------------
// 推荐与聚焦
// ---------------------------------------------------------------------------

// Route 是 GET /route 的等价入口。
func (s *Service) Route(workspacePath, task string) (map[string]any, error) {
	root, err := s.resolveArg(workspacePath)
	if err != nil {
		return nil, err
	}
	stats := make([]domain.AgentStats, 0, len(allAgents))
	skipped := make([]Skipped, 0, 2)
	for _, agent := range allAgents {
		bundle := s.collectStats(root, agent, routeStatsLimit)
		if bundle.Stats == nil {
			skipped = append(skipped, Skipped{Agent: agent, Reason: bundle.Skip})
			continue
		}
		stats = append(stats, *bundle.Stats)
	}
	scores := domain.ScoreAgents(stats, task)
	var recommendation *string
	if len(scores) > 0 {
		top := scores[0].Agent
		recommendation = &top
	}
	return map[string]any{
		"ok": true, "task": task,
		"recommendation": recommendation,
		"scores":         scores,
		"skipped":        skipped,
		"note":           "基于本地历史会话的启发式打分，样本不足时仅供参考",
	}, nil
}

// RouteBacktest 是 GET /route/backtest 的等价入口。
func (s *Service) RouteBacktest(workspacePath string) (map[string]any, error) {
	root, err := s.resolveArg(workspacePath)
	if err != nil {
		return nil, err
	}
	stats := make([]domain.AgentStats, 0, len(allAgents))
	tasksByAgent := make(map[string][]string, len(allAgents))
	agentOrder := make([]string, 0, len(allAgents))
	for _, agent := range allAgents {
		bundle := s.collectStats(root, agent, backtestStatsLimit)
		if bundle.Stats == nil {
			continue
		}
		stats = append(stats, *bundle.Stats)
		tasksByAgent[agent] = bundle.Tasks
		agentOrder = append(agentOrder, agent)
	}
	// 只有一个候选时「命中率」恒为 1，不含任何区分度信息，必须显式拒绝给指标
	if len(stats) < 2 {
		agents := make([]string, 0, len(stats))
		for _, item := range stats {
			agents = append(agents, item.Agent)
		}
		return map[string]any{
			"ok": true, "evaluable": false,
			"reason": "只有 " + strconv.Itoa(len(stats)) + " 个工具具备历史数据，无法评估区分度",
			"agents": agents,
		}, nil
	}
	perAgent := make([]backtestAgent, 0, len(agentOrder))
	total, matched := 0, 0
	for _, agent := range agentOrder {
		tasks := tasksByAgent[agent]
		hit := 0
		for _, task := range tasks {
			scores := domain.ScoreAgents(stats, task)
			if len(scores) > 0 && scores[0].Agent == agent {
				hit++
			}
		}
		total += len(tasks)
		matched += hit
		rate := 0.0
		if len(tasks) > 0 {
			rate = domain.Round3(float64(hit) / float64(len(tasks)))
		}
		perAgent = append(perAgent, backtestAgent{Agent: agent, Total: len(tasks), Matched: hit, Rate: rate})
	}
	overall := 0.0
	if total > 0 {
		overall = domain.Round3(float64(matched) / float64(total))
	}
	return map[string]any{
		"ok": true, "evaluable": true, "overall": overall, "sample": total, "perAgent": perAgent,
		"note": "用各工具自己的历史任务文本回测同一打分器，属样本内评估，偏乐观；仅用于判断打分器是否完全失去区分度",
	}, nil
}

// Focus 是 POST /focus 的等价入口：把目标智能体的桌面窗口切到前台。
func (s *Service) Focus(agent string) (map[string]any, error) {
	if _, known := winfocus.Agents[agent]; !known {
		return nil, codes.New(codes.Usage, "不支持的目标智能体")
	}
	hwnd, title, err := winfocus.Find(agent)
	if err != nil {
		return nil, codes.New(codes.Usage, "未找到 "+agent+" 的窗口")
	}
	activated := winfocus.Activate(hwnd)
	return map[string]any{"ok": true, "agent": agent, "title": title, "activated": activated}, nil
}

// 让 http 引用保持（有些构建组合下 handler 拆走时不会用到）
var _ = http.MethodGet
