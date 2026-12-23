package context

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/memory"
	"baton/internal/agent/provider"
	"baton/internal/agent/skills"
	"baton/internal/agent/tool"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadInstructionsHierarchyOverrideAndBudget(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	parent := filepath.Join(root, "repo")
	ws := filepath.Join(parent, "app")
	writeTestFile(t, filepath.Join(home, ".baton", "AGENTS.md"), "global rule: 用中文回复")
	writeTestFile(t, filepath.Join(parent, "AGENTS.md"), "ancestor rule: monorepo")
	writeTestFile(t, filepath.Join(ws, "AGENTS.md"), "# 项目约定\n\n## Testing\nrun go test\n\n## Style\nuse tabs")

	result := LoadInstructions(ws, 4000)
	if len(result.Warnings) != 0 {
		t.Fatalf("不应有 warning: %v", result.Warnings)
	}
	if len(result.Files) != 3 {
		t.Fatalf("应加载 3 个指令文件: %v", result.Files)
	}
	if !strings.Contains(result.Text, "global rule") || !strings.Contains(result.Text, "ancestor rule") || !strings.Contains(result.Text, "use tabs") {
		t.Fatalf("层级内容缺失: %s", result.Text)
	}
	if result.Hash == "" {
		t.Fatal("应有内容哈希")
	}
	again := LoadInstructions(ws, 4000)
	if again.Hash != result.Hash || again.Text != result.Text {
		t.Fatal("重复加载应字节一致")
	}

	// override 按同名标题覆盖
	writeTestFile(t, filepath.Join(ws, ".baton", "AGENTS.override.md"), "## Testing\nrun go test ./...")
	overridden := LoadInstructions(ws, 4000)
	if !strings.Contains(overridden.Text, "## Testing\nrun go test ./...") {
		t.Fatalf("override 未替换同名段落: %s", overridden.Text)
	}
	if strings.Contains(overridden.Text, "run go test\n\n## Style") {
		t.Fatalf("被覆盖的旧段落不应保留: %s", overridden.Text)
	}
	if !strings.Contains(overridden.Text, "## Style\nuse tabs") || len(overridden.Files) != 4 {
		t.Fatalf("未覆盖段落/文件列表不符: %s %v", overridden.Text, overridden.Files)
	}
	if overridden.Hash == result.Hash {
		t.Fatal("override 后哈希应变化")
	}

	// 超长指令截断到 4000 token 内
	writeTestFile(t, filepath.Join(ws, "AGENTS.md"), strings.Repeat("很长的规则说明。", 3000))
	truncated := LoadInstructions(ws, 4000)
	if EstimateText(truncated.Text) > 4100 || !strings.Contains(truncated.Text, "truncated") {
		t.Fatalf("指令应截断到预算内: tokens=%d", EstimateText(truncated.Text))
	}
	if len(truncated.Warnings) == 0 {
		t.Fatal("截断应产生 warning")
	}
}

func TestDynamicStateAndInsertion(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	text := BuildDynamic(DynamicInput{
		Workspace: "/ws", Mode: "guarded", Model: "m", Now: now, DisableGit: true,
		Todos: []TodoItem{{Text: "读代码", Status: "completed"}, {Text: "改代码", Status: "in_progress"}},
	})
	if !strings.Contains(text, "<system-reminder>") || !strings.Contains(text, "2026-12-21 10:30 UTC") ||
		!strings.Contains(text, "- [x] 读代码") || !strings.Contains(text, "- [~] 改代码") || !strings.Contains(text, "模式: guarded") {
		t.Fatalf("动态状态内容不符: %s", text)
	}
	if strings.Contains(text, "水位") || strings.Contains(text, "已用") || strings.Contains(text, "%") {
		t.Fatalf("动态状态不应包含 token 水位/提醒: %s", text)
	}

	events := []event.Event{
		ev(1, event.UserMessage, map[string]any{"text": "第一问"}),
		ev(2, event.ModelResponse, map[string]any{"text": "第一答"}),
		ev(3, event.UserMessage, map[string]any{"text": "第二问"}),
	}
	a := NewAssembler()
	a.DisableGit = true
	prompt, err := a.Build(BuildInput{
		Workspace: "", Events: events, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// L2 插入最后一条 user 消息前：第一问、第一答、动态、第二问
	if len(prompt.Messages) != 4 || prompt.Messages[0].Content != "第一问" || prompt.Messages[1].Content != "第一答" ||
		!strings.Contains(prompt.Messages[2].Content, "<system-reminder>") || prompt.Messages[3].Content != "第二问" {
		t.Fatalf("动态段插入位置不符: %#v", prompt.Messages)
	}
	if prompt.History.Messages[2].Content != "第二问" {
		t.Fatal("动态段不应写回 History")
	}
}

func TestMemorySectionDedupePinIndexAndNoSelectorUnderThreshold(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(ws, "AGENTS.md"), "## Testing\nAlways run go test ./... before committing")
	writeTestFile(t, filepath.Join(home, ".baton", "memory", "pref.md"),
		"---\nid: pref\nname: 回复偏好\ndescription: 用户偏好中文\ntype: user\npinned: true\n---\n始终用中文回答。\n")
	writeTestFile(t, filepath.Join(ws, ".baton", "memory", "dup.md"),
		"---\nid: dup\nname: 重复约定\ndescription: 重复的测试约定\ntype: project\npinned: true\n---\nAlways run go test ./... before committing\n")
	writeTestFile(t, filepath.Join(ws, ".baton", "memory", "build.md"),
		"---\nid: build\nname: 构建\ndescription: 构建与测试命令\ntype: project\n---\nBODY_SHOULD_NOT_BE_INJECTED_UNDER_THRESHOLD\n")

	selectorCalls := 0
	a := NewAssembler()
	a.DisableGit = true
	a.MemorySelector = memory.SelectorFunc(func(ctx context.Context, req memory.SelectRequest) ([]string, error) {
		selectorCalls++
		return []string{"build"}, nil
	})
	events := []event.Event{ev(1, event.UserMessage, map[string]any{"text": "帮我构建"})}
	prompt, err := a.Build(BuildInput{
		Workspace: ws, Events: events, Now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if selectorCalls != 0 {
		t.Fatalf("候选未超过阈值不应调用 selector，调用 %d 次", selectorCalls)
	}
	if !strings.Contains(prompt.System, "<memory-pinned>") || !strings.Contains(prompt.System, "始终用中文回答。") {
		t.Fatalf("pin 应注入: %s", prompt.System)
	}
	if strings.Count(prompt.System, "Always run go test") != 1 || strings.Contains(prompt.System, "重复约定") {
		t.Fatalf("与 AGENTS.md 重复的 pin 不应注入（只应保留 L1 中的一次）: %s", prompt.System)
	}
	if !strings.Contains(prompt.System, "<memory-index>") || !strings.Contains(prompt.System, "- build: 构建与测试命令") {
		t.Fatalf("索引应注入: %s", prompt.System)
	}
	if strings.Contains(prompt.System, "BODY_SHOULD_NOT_BE_INJECTED") {
		t.Fatalf("低于阈值时不应注入非 pin 正文: %s", prompt.System)
	}
	if len(prompt.SelectedMemory) != 0 || len(prompt.Warnings) == 0 {
		t.Fatalf("去重 warning/selected 不符: %#v %v", prompt.SelectedMemory, prompt.Warnings)
	}
}

func TestMemorySelectorOverThresholdAndErrorFallback(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// 13 条非 pin 记忆（超过默认阈值 12）
	for index := 1; index <= 13; index++ {
		id := "m" + twoDigit(index)
		writeTestFile(t, filepath.Join(ws, ".baton", "memory", id+".md"),
			"---\nid: "+id+"\nname: 记忆"+id+"\ndescription: 描述"+id+"\ntype: reference\n---\nBODY_"+id+"\n")
	}
	var gotReq memory.SelectRequest
	a := NewAssembler()
	a.DisableGit = true
	a.MemorySelector = memory.SelectorFunc(func(ctx context.Context, req memory.SelectRequest) ([]string, error) {
		gotReq = req
		return []string{"m02", "bad", "m02", "m05", "m07", "m08", "m09", "m10"}, nil
	})
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	events := []event.Event{ev(1, event.UserMessage, map[string]any{"text": "请参考 m02 和 m05"})}
	prompt, err := a.Build(BuildInput{Workspace: ws, Events: events, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(gotReq.Candidates) != 13 || gotReq.Query != "请参考 m02 和 m05" || gotReq.MaxSelect != 5 {
		t.Fatalf("selector 输入不符: %#v", gotReq)
	}
	if !strings.Contains(prompt.System, "BODY_m02") || !strings.Contains(prompt.System, "BODY_m05") ||
		strings.Contains(prompt.System, "BODY_m10") || strings.Contains(prompt.System, "BODY_m01") {
		t.Fatalf("选中正文应注入且最多 5 条: %s", prompt.System)
	}
	if len(prompt.SelectedMemory) != 5 || prompt.SelectedMemory[0] != "m02" || prompt.SelectedMemory[1] != "m05" {
		t.Fatalf("SelectedMemory 应去重/过滤/截断 5 条: %#v", prompt.SelectedMemory)
	}
	// 全部 13 条索引都应可见
	if !strings.Contains(prompt.System, "- m13: 描述m13") {
		t.Fatalf("索引应包含全量元数据: %s", prompt.System)
	}

	// 返回空集：合法，不注入 selected 正文
	empty := NewAssembler()
	empty.DisableGit = true
	empty.MemorySelector = memory.SelectorFunc(func(ctx context.Context, req memory.SelectRequest) ([]string, error) {
		return nil, nil
	})
	emptyPrompt, _ := empty.Build(BuildInput{Workspace: ws, Events: events, Now: now})
	if strings.Contains(emptyPrompt.System, "<memory-selected>") || len(emptyPrompt.SelectedMemory) != 0 {
		t.Fatalf("selector 返回空集时不应注入正文: %s", emptyPrompt.System)
	}

	// selector 失败：仅索引 + warning
	failing := NewAssembler()
	failing.DisableGit = true
	failing.MemorySelector = memory.SelectorFunc(func(ctx context.Context, req memory.SelectRequest) ([]string, error) {
		return nil, context.DeadlineExceeded
	})
	failedPrompt, _ := failing.Build(BuildInput{Workspace: ws, Events: events, Now: now})
	if strings.Contains(failedPrompt.System, "<memory-selected>") || len(failedPrompt.Warnings) == 0 {
		t.Fatalf("selector 失败应降级为仅索引并告警: %#v", failedPrompt.Warnings)
	}
}

func twoDigit(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string([]byte{byte('0' + n/10), byte('0' + n%10)})
}

func TestMemoryDedupesAgainstRecentConversation(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(ws, ".baton", "memory", "fact.md"),
		"---\nid: fact\nname: 事实\ndescription: 已在对话里说过的事实\ntype: project\n---\n当前分支的开发服务器端口是 7790。\n")
	events := []event.Event{ev(1, event.UserMessage, map[string]any{"text": "当前分支的开发服务器端口是 7790，请记住"})}
	a := NewAssembler()
	a.DisableGit = true
	prompt, err := a.Build(BuildInput{Workspace: ws, Events: events, Now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt.System, "<memory-index>") || strings.Contains(prompt.System, "memory") && strings.Contains(prompt.System, "- fact") {
		t.Fatalf("与当前对话重复的记忆不应注入: %s", prompt.System)
	}
}

func TestSkillCatalogInjectedBodyNotInjected(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(ws, ".baton", "skills", "release", "SKILL.md"),
		"---\nname: release\ndescription: 发布步骤\nwhenToUse: 发布版本\n---\nSECRET_RELEASE_BODY\n")
	a := NewAssembler()
	a.DisableGit = true
	events := []event.Event{ev(1, event.UserMessage, map[string]any{"text": "hi"})}
	prompt, err := a.Build(BuildInput{Workspace: ws, Events: events, Now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.System, "# 技能目录") || !strings.Contains(prompt.System, "release: 发布步骤") || !strings.Contains(prompt.System, "适用：发布版本") {
		t.Fatalf("技能目录未注入: %s", prompt.System)
	}
	if strings.Contains(prompt.System, "SECRET_RELEASE_BODY") {
		t.Fatalf("技能正文不应预注入: %s", prompt.System)
	}
	if len(prompt.SkillNames) != 1 || prompt.SkillNames[0] != "release" {
		t.Fatalf("SkillNames 不符: %#v", prompt.SkillNames)
	}
	// skill 工具按需加载正文
	reg := tool.NewRegistry()
	if err := skills.RegisterTool(reg); err != nil {
		t.Fatal(err)
	}
	out := reg.Execute(context.Background(), "skill", `{"name":"release"}`, tool.Env{Workspace: ws})
	if !out.OK || !strings.Contains(out.Render, "SECRET_RELEASE_BODY") {
		t.Fatalf("skill 工具应返回正文: %#v", out)
	}
}

func TestSubagentSkipsL1L3L4AndPromptDeterministic(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(ws, "AGENTS.md"), "project rule")
	writeTestFile(t, filepath.Join(ws, ".baton", "memory", "pref.md"),
		"---\nid: pref\nname: 偏好\ndescription: 偏好\npinned: true\n---\n中文\n")
	writeTestFile(t, filepath.Join(ws, ".baton", "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: 审查\n---\nBODY\n")
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	events := []event.Event{ev(1, event.UserMessage, map[string]any{"text": "hi"})}
	a := NewAssembler()
	a.DisableGit = true

	sub, err := a.Build(BuildInput{Workspace: ws, Events: events, Now: now, ForSubagent: true})
	if err != nil {
		t.Fatal(err)
	}
	if sub.System != CoreSystemPrompt || len(sub.InstructionFiles) != 0 || len(sub.SkillNames) != 0 || len(sub.SelectedMemory) != 0 {
		t.Fatalf("子代理不应加载 L1/L3/L4: %s", sub.System)
	}

	first, _ := a.Build(BuildInput{Workspace: ws, Events: events, Now: now})
	second, _ := a.Build(BuildInput{Workspace: ws, Events: events, Now: now})
	if first.System != second.System || !reflect.DeepEqual(first.Messages, second.Messages) || !reflect.DeepEqual(first.Breakdown, second.Breakdown) {
		t.Fatal("相同输入重复装配应字节一致（利于 prompt cache）")
	}
	raw, _ := json.Marshal(first.Breakdown)
	if !strings.Contains(string(raw), "L0_core") || !strings.Contains(string(raw), "L7_tool_results") {
		t.Fatalf("Breakdown 应包含全部分层: %s", raw)
	}
}

var _ = provider.RoleUser
