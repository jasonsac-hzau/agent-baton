package policy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"baton/internal/agent/provider"
	"baton/internal/agent/sandbox"
	"baton/internal/agent/tool"
	"baton/internal/agent/tools"
)

func TestTokenizeAndSplitCompound(t *testing.T) {
	tokens, err := sandbox.Tokenize(`git commit -m "hello world" 'single quoted' plain`)
	if err != nil || len(tokens) != 6 || tokens[3] != "hello world" || tokens[4] != "single quoted" {
		t.Fatalf("Tokenize 结果不符: %#v %v", tokens, err)
	}
	if _, err := sandbox.Tokenize(`echo "unterminated`); err == nil {
		t.Fatal("未闭合引号应报错")
	}
	parts, ok := sandbox.SplitCompound(`echo a && ls; pwd || echo b | grep x`)
	if !ok || len(parts) != 5 {
		t.Fatalf("复合命令拆分不符: %#v ok=%v", parts, ok)
	}
	if _, ok := sandbox.SplitCompound(`echo "unterminated && ls`); ok {
		t.Fatal("引号未闭合的复合命令应解析失败")
	}
	if _, ok := sandbox.SplitCompound(`echo a && && ls`); ok {
		t.Fatal("空段应解析失败")
	}
	if !sandbox.HasUnsafeShell("echo $(whoami)") || !sandbox.HasUnsafeShell("echo `id`") || sandbox.HasUnsafeShell("echo hi") {
		t.Fatal("HasUnsafeShell 结果不符")
	}
}

func TestExecPolicyBuiltinEvaluation(t *testing.T) {
	pol := NewExecPolicy(BuiltinRules())
	cases := []struct {
		command string
		def     Action
		want    Action
	}{
		{"git status", ActionAsk, ActionAllow},
		{"git status --short", ActionAsk, ActionAllow},
		{"git push origin main", ActionAsk, ActionDeny},
		{"git push --force", ActionAsk, ActionDeny},
		{"rm -rf /", ActionAsk, ActionDeny},
		{"rm -rf build", ActionAsk, ActionDeny},
		{"rm -fr tmp", ActionAsk, ActionDeny},
		{"rm file.txt", ActionAsk, ActionAsk}, // 非 -rf 的 rm 仍默认 ask
		{"git reset --hard HEAD", ActionAsk, ActionDeny},
		{"curl https://example.com", ActionAllow, ActionDeny},
		{"sudo rm foo", ActionAllow, ActionDeny},
		{"npm install", ActionAsk, ActionAsk},
		{"npm install", ActionAllow, ActionAllow},
		{"npm install", ActionDeny, ActionDeny},
		{"git status && rm -rf x", ActionAsk, ActionDeny},
		{"git status && npm test", ActionAsk, ActionAsk},
		{"git status && echo hi", ActionAsk, ActionAllow},
		{"git status && echo hi", ActionDeny, ActionAllow},
		{"FOO=1 BAR=2 git status", ActionAsk, ActionAllow},
		{"echo $(whoami)", ActionAllow, ActionAsk},
		{"echo `id`", ActionAllow, ActionAsk},
		{`echo "unterminated`, ActionAsk, ActionAsk},
		{"echo " + `"unterminated`, ActionAllow, ActionAsk},
		{"", ActionAsk, ActionAsk},
	}
	for _, tc := range cases {
		decision := pol.Evaluate(tc.command, tc.def)
		if decision.Action != tc.want {
			t.Fatalf("Evaluate(%q, %s) = %s (%s)，期望 %s", tc.command, tc.def, decision.Action, decision.Reason, tc.want)
		}
	}
	// 可执行文件身份归一化（路径/.exe/大小写）
	exe, args, err := CanonicalExecutableInfo(`C:\Tools\Git.EXE status --short`)
	if err != nil || exe != "git" || len(args) != 2 || args[0] != "status" {
		t.Fatalf("可执行文件身份归一化失败: %q %#v %v", exe, args, err)
	}
}

func TestProjectExecPolicyParseAndTightenOnly(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".baton"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := `
# 项目只能收紧规则
[[rule]]
action = "deny"
prefix = ["git", "status"]

[[rule]]
action = "allow"
prefix = ["rm", "-rf"]

[[rule]]
action = "ask"
prefix = ["npm", "test"]

[[rule]]
action = "bad"
prefix = []
`
	if err := os.WriteFile(filepath.Join(ws, ".baton", "exec-policy.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	pol, warnings := LoadExecPolicy(ws)
	if len(warnings) < 2 {
		t.Fatalf("应给出非法规则与忽略 allow 的警告: %v", warnings)
	}
	if got := pol.Evaluate("git status", ActionAsk); got.Action != ActionDeny {
		t.Fatalf("项目 deny 应收紧内置 allow: %#v", got)
	}
	if got := pol.Evaluate("rm -rf /", ActionAsk); got.Action != ActionDeny {
		t.Fatalf("项目 allow 不能放宽内置 deny: %#v", got)
	}
	if got := pol.Evaluate("npm test", ActionAsk); got.Action != ActionAsk {
		t.Fatalf("项目 ask 规则应生效: %#v", got)
	}
	if got := pol.Evaluate("npm install", ActionAsk); got.Action != ActionAsk {
		t.Fatalf("未列出的命令保持默认 ask: %#v", got)
	}
}

func TestSandboxPathChecksAndCapability(t *testing.T) {
	ws := t.TempDir()
	if ok, reason := sandbox.CheckCommand(ws, `echo hello`, sandbox.ModeWorkspaceWrite); !ok {
		t.Fatalf("普通命令应通过: %s", reason)
	}
	if ok, _ := sandbox.CheckCommand(ws, `cat ../outside.txt`, sandbox.ModeWorkspaceWrite); ok {
		t.Fatal(".. 穿越应被拒绝")
	}
	if ok, _ := sandbox.CheckCommand(ws, `echo hi /etc/passwd`, sandbox.ModeWorkspaceWrite); ok {
		t.Fatal("工作区外绝对路径应被拒绝")
	}
	if ok, _ := sandbox.CheckCommand(ws, `dir /s`, sandbox.ModeWorkspaceWrite); !ok {
		t.Fatal("Windows 开关 /s 不应被误判为绝对路径")
	}
	if ok, _ := sandbox.CheckCommand(ws, `cat ~/secret`, sandbox.ModeWorkspaceWrite); ok {
		t.Fatal("用户目录路径应被拒绝")
	}
	if ok, _ := sandbox.CheckCommand(ws, `echo hi /etc/passwd`, sandbox.ModeDangerFullAccess); !ok {
		t.Fatal("danger-full-access 应允许")
	}
	inside := filepath.Join(ws, "a.txt")
	if ok, _ := sandbox.CheckWritePath(ws, "a.txt", sandbox.ModeWorkspaceWrite); !ok {
		t.Fatal("工作区内写入应允许")
	}
	if ok, _ := sandbox.CheckWritePath(ws, "../a.txt", sandbox.ModeWorkspaceWrite); ok {
		t.Fatal("工作区外写入应拒绝")
	}
	if ok, _ := sandbox.CheckWritePath(ws, inside, sandbox.ModeReadOnly); ok {
		t.Fatal("只读沙箱应拒绝写入")
	}
	if ok, _ := sandbox.CheckWritePath(ws, "../a.txt", sandbox.ModeDangerFullAccess); !ok {
		t.Fatal("danger-full-access 应允许")
	}
	capability := sandbox.CapabilityFor(sandbox.ModeWorkspaceWrite)
	if capability.Support != "partial" || capability.Mode != sandbox.ModeWorkspaceWrite || capability.Backend == "" {
		t.Fatalf("v1 沙箱能力应诚实上报 partial: %#v", capability)
	}
}

func TestBrokerResolveTimeoutCancelAndPending(t *testing.T) {
	broker := NewBroker(150 * time.Millisecond)
	// allowed-once 正常闭环
	done := make(chan string, 1)
	go func() {
		decision, _ := broker.Request(context.Background(), tool.ApprovalRequest{ApprovalID: "ap-1", SessionID: "s1"})
		done <- decision
	}()
	deadline := time.Now().Add(time.Second)
	for len(broker.Pending("s1")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("等待 pending 超时")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pending := broker.Pending("s1"); len(pending) != 1 || pending[0].ApprovalID != "ap-1" {
		t.Fatalf("Pending 不符: %#v", pending)
	}
	if _, err := broker.Resolve("other", "ap-1", "allowed-once"); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("session 不匹配应报错: %v", err)
	}
	if resolved, err := broker.Resolve("s1", "ap-1", "always"); err != nil || resolved != "always" {
		t.Fatalf("Resolve 失败: %q %v", resolved, err)
	}
	if decision := <-done; decision != "always" {
		t.Fatalf("应收到 always，得到 %q", decision)
	}
	if _, err := broker.Resolve("s1", "ap-1", "allowed-once"); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatal("重复 Resolve 应报错")
	}
	if _, err := broker.Resolve("s1", "x", "bogus"); err == nil {
		t.Fatal("非法决策应报错")
	}

	// 超时 → unavailable
	if decision, _ := broker.Request(context.Background(), tool.ApprovalRequest{ApprovalID: "ap-2", SessionID: "s1"}); decision != tool.DecisionUnavailable {
		t.Fatalf("超时应 unavailable，得到 %q", decision)
	}
	// 取消 → cancelled
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if decision, _ := broker.Request(ctx, tool.ApprovalRequest{ApprovalID: "ap-3", SessionID: "s1"}); decision != tool.DecisionCancelled {
		t.Fatalf("取消应 cancelled，得到 %q", decision)
	}
	// rejected 透传
	go func() {
		time.Sleep(10 * time.Millisecond)
		_, _ = broker.Resolve("s1", "ap-4", "rejected")
	}()
	if decision, _ := broker.Request(context.Background(), tool.ApprovalRequest{ApprovalID: "ap-4", SessionID: "s1"}); decision != tool.DecisionRejected {
		t.Fatalf("应收到 rejected，得到 %q", decision)
	}
}

func newPolicyRegistry(t *testing.T, mode, ws string) (*tool.Registry, *Engine) {
	t.Helper()
	reg := tool.NewRegistry()
	if err := tools.RegisterAll(reg); err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(mode)
	reg.SetGate(engine)
	return reg, engine
}

func callTool(reg *tool.Registry, env tool.Env, name, rawArgs string) tool.Outcome {
	return reg.ExecuteBatch(context.Background(), []provider.ToolCall{{ID: "c1", Name: name, Arguments: rawArgs}}, env)[0]
}

func TestEnginePermissionModesAndFreeTools(t *testing.T) {
	ws := t.TempDir()
	// plan：只读工具/命令允许，写工具与未知命令拒绝
	reg, engine := newPolicyRegistry(t, "plan", ws)
	env := tool.Env{SessionID: "s1", Workspace: ws, Mode: "plan"}
	read := callTool(reg, env, "read_file", `{"path":"missing.txt"}`)
	if read.Error != nil && read.Error.Code == "policy_denied" {
		t.Fatalf("plan 模式应允许 read_file: %#v", read)
	}
	if write := callTool(reg, env, "write_file", `{"path":"a.txt","content":"x"}`); write.Error == nil || write.Error.Code != "policy_denied" {
		t.Fatalf("plan 模式应拒绝写操作: %#v", write)
	}
	if status := callTool(reg, env, "run_command", `{"command":"git status"}`); status.Error != nil && status.Error.Code == "policy_denied" {
		t.Fatalf("plan 模式允许只读白名单命令: %#v", status)
	}
	if unknown := callTool(reg, env, "run_command", `{"command":"go test ./..."}`); unknown.Error == nil || unknown.Error.Code != "policy_denied" {
		t.Fatalf("plan 模式应拒绝未知命令: %#v", unknown)
	}
	if todo := callTool(reg, env, "todo", `{"items":[]}`); !todo.OK {
		t.Fatalf("todo 在 plan 模式应允许: %#v", todo)
	}

	// guarded：工作区内写允许；write 工作区外由沙箱拒绝（无审批时 fail-closed）
	regG, engineG := newPolicyRegistry(t, "guarded", ws)
	envG := tool.Env{SessionID: "s1", Workspace: ws, Mode: "guarded"}
	if write := callTool(regG, envG, "write_file", `{"path":"a.txt","content":"x"}`); !write.OK {
		t.Fatalf("guarded 工作区内写入应允许: %#v", write)
	}
	if outside := callTool(regG, envG, "write_file", `{"path":"../evil.txt","content":"x"}`); outside.OK || outside.Error == nil || outside.Error.Code != "sandbox_denied" {
		t.Fatalf("越界写应被沙箱拒绝（无审批 fail-closed）: %#v", outside)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(ws), "evil.txt")); err == nil {
		t.Fatal("越界写不应落盘")
	}

	// yolo：未知命令默认 allow，但内置 deny 仍拒绝
	regY, _ := newPolicyRegistry(t, "yolo", ws)
	envY := tool.Env{SessionID: "s1", Workspace: ws, Mode: "yolo"}
	if out := callTool(regY, envY, "run_command", `{"command":"git --version"}`); out.OK {
		_ = out
	} else if out.Error != nil && (out.Error.Code == "approval_unavailable" || out.Error.Code == "policy_denied") {
		t.Fatalf("yolo 未知命令不应 ask/deny: %#v", out)
	}
	if out := callTool(regY, envY, "run_command", `{"command":"rm -rf /"}`); out.Error == nil || out.Error.Code != "policy_denied" {
		t.Fatalf("内置 deny 在 yolo 下仍应拒绝: %#v", out)
	}
	// 直接验证 Before 决策
	readTool, _ := regY.Get("read_file")
	if d := engineG.Before(context.Background(), provider.ToolCall{Name: "read_file"}, map[string]any{"path": "a"}, readTool, envG); !d.Allowed {
		t.Fatal("只读工具应允许")
	}
	if d := engine.Before(context.Background(), provider.ToolCall{Name: "run_command", Arguments: "{}"}, map[string]any{"command": "rm -rf /"}, mustTool(t, reg, "run_command"), tool.Env{Workspace: ws, Mode: "yolo"}); d.Allowed {
		t.Fatal("yolo 下 deny 规则不应允许")
	}
	_ = engine
}

func mustTool(t *testing.T, reg *tool.Registry, name string) *tool.Tool {
	t.Helper()
	tl, ok := reg.Get(name)
	if !ok {
		t.Fatalf("缺少工具 %s", name)
	}
	return tl
}

func TestEngineApprovalFlowFailClosedAndAlways(t *testing.T) {
	ws := t.TempDir()
	reg, _ := newPolicyRegistry(t, "guarded", ws)
	env := tool.Env{SessionID: "s1", TurnID: "t1", Workspace: ws, Mode: "guarded"}
	args := `{"command":"git --version"}`

	// 无审批界面：ask → unavailable（fail-closed）
	out := callTool(reg, env, "run_command", args)
	if out.OK || out.Error == nil || out.Error.Code != "approval_unavailable" {
		t.Fatalf("无审批界面应 fail-closed: %#v", out)
	}

	// rejected / cancelled / 未知结果
	for _, tc := range []struct{ decision, wantCode string }{
		{tool.DecisionRejected, "approval_rejected"},
		{tool.DecisionCancelled, "approval_cancelled"},
		{tool.DecisionUnavailable, "approval_unavailable"},
		{"weird", "approval_unavailable"},
	} {
		envApproval := env
		envApproval.Approve = func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
			if req.Tool != "run_command" || req.Command != "git --version" || req.Risk == "" || req.ApprovalID == "" ||
				req.SessionID != "s1" || req.Workspace != ws || req.ExpiresAt == "" {
				t.Errorf("审批请求字段不完整: %#v", req)
			}
			return tc.decision, nil
		}
		out := callTool(reg, envApproval, "run_command", args)
		if out.OK || out.Error == nil || out.Error.Code != tc.wantCode {
			t.Fatalf("decision=%q 应返回 %s: %#v", tc.decision, tc.wantCode, out)
		}
	}

	// allowed-once → 执行
	approvals := 0
	envOnce := env
	envOnce.Approve = func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
		approvals++
		return tool.DecisionAllowedOnce, nil
	}
	out = callTool(reg, envOnce, "run_command", args)
	if out.Error != nil && (out.Error.Code == "approval_rejected" || out.Error.Code == "approval_unavailable") {
		t.Fatalf("allowed-once 应允许执行: %#v", out)
	}
	if approvals != 1 {
		t.Fatalf("应审批 1 次: %d", approvals)
	}
	// allowed-once 不是 always：再次调用仍需审批
	_ = callTool(reg, envOnce, "run_command", args)
	if approvals != 2 {
		t.Fatalf("allowed-once 不应持久化: %d", approvals)
	}

	// always → 写会话白名单，同命令不再审批
	alwaysCalls := 0
	envAlways := env
	envAlways.Approve = func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
		alwaysCalls++
		return "always", nil
	}
	_ = callTool(reg, envAlways, "run_command", args)
	_ = callTool(reg, envAlways, "run_command", args)
	if alwaysCalls != 1 {
		t.Fatalf("always 后同命令不应重复审批: %d", alwaysCalls)
	}
	// 不同命令仍需审批
	_ = callTool(reg, envAlways, "run_command", `{"command":"node -e \"process.exit(0)\""}`)
	if alwaysCalls != 2 {
		t.Fatalf("不同命令应重新审批: %d", alwaysCalls)
	}
}

func TestEngineSandboxEscalationApprovalAndRetry(t *testing.T) {
	ws := t.TempDir()
	reg, _ := newPolicyRegistry(t, "guarded", ws)
	args := `{"command":"echo hello /etc/passwd"}`

	// 拒绝：不执行 handler，返回 approval_rejected
	var seenRisk string
	envReject := tool.Env{SessionID: "s1", TurnID: "t1", Workspace: ws, Mode: "guarded",
		Approve: func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
			seenRisk = req.Risk
			return tool.DecisionRejected, nil
		}}
	rejected := callTool(reg, envReject, "run_command", args)
	if rejected.OK || rejected.Error == nil || rejected.Error.Code != "approval_rejected" {
		t.Fatalf("沙箱拒绝后用户拒绝应返回 approval_rejected: %#v", rejected)
	}
	if !strings.Contains(seenRisk, "沙箱拒绝") || !strings.Contains(seenRisk, "提权") {
		t.Fatalf("审批风险说明应提到沙箱拒绝/提权: %q", seenRisk)
	}

	// 允许一次：提权重试并执行成功
	approvals := 0
	envAllow := tool.Env{SessionID: "s1", TurnID: "t1", Workspace: ws, Mode: "guarded",
		Approve: func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
			approvals++
			return tool.DecisionAllowedOnce, nil
		}}
	allowed := callTool(reg, envAllow, "run_command", args)
	if !allowed.OK {
		t.Fatalf("批准提权后应执行成功: %#v", allowed)
	}
	if approvals != 1 {
		t.Fatalf("应只审批一次: %d", approvals)
	}

	// 无审批界面：fail-closed
	none := callTool(reg, tool.Env{SessionID: "s1", Workspace: ws, Mode: "guarded"}, "run_command", args)
	if none.OK || none.Error == nil || none.Error.Code != "sandbox_denied" {
		t.Fatalf("无审批界面沙箱拒绝应 fail-closed: %#v", none)
	}
}

func TestRegistryHandlerSandboxDenyRetryOnce(t *testing.T) {
	reg := tool.NewRegistry()
	reg.SetGate(NewEngine("yolo"))
	var calls int32
	if err := reg.Register(tool.Tool{
		Name: "fake_sandbox", Description: "fake", ReadOnly: false, ConcurrencySafe: false,
		Handler: func(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
			atomic.AddInt32(&calls, 1)
			if !env.Elevated {
				return tool.Result{OK: false, Error: &tool.Error{Code: "sandbox_denied", Message: "内核拒绝写入"}, Meta: tool.Meta{SandboxDeny: true}}
			}
			return tool.Result{OK: true, Render: "elevated ok"}
		},
	}); err != nil {
		t.Fatal(err)
	}
	approvals := 0
	env := tool.Env{SessionID: "s1", Workspace: t.TempDir(), Mode: "yolo",
		Approve: func(ctx context.Context, req tool.ApprovalRequest) (string, error) {
			approvals++
			return tool.DecisionAllowedOnce, nil
		}}
	out := callTool(reg, env, "fake_sandbox", `{}`)
	if !out.OK || out.Render != "elevated ok" {
		t.Fatalf("提权重试应成功: %#v", out)
	}
	if atomic.LoadInt32(&calls) != 2 || approvals != 1 {
		t.Fatalf("应执行两次（一次被拒、一次提权）且审批一次: calls=%d approvals=%d", calls, approvals)
	}
}
