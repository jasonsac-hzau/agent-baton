package memory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
	"baton/internal/agent/tool"
)

func setupMemoryEnv(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return ws, home
}

func TestRuleExtraction(t *testing.T) {
	cases := []struct {
		text       string
		wantBody   string
		wantType   string
		wantPinned bool
	}{
		{"记住：以后回答都用中文。", "以后回答都用中文", "user", true},
		{"请记住，以后都使用 tabs 缩进", "以后都使用 tabs 缩进", "user", true},
		{"以后不要用 tabs 缩进代码", "以后不要用 tabs 缩进代码", "feedback", true},
		{"Remember that I prefer Go modules.", "I prefer Go modules", "user", true},
		{"我偏好简洁的回答。", "我偏好简洁的回答", "user", true},
		{"Remember: this project uses pnpm for dependencies.", "this project uses pnpm for dependencies", "project", true},
	}
	for _, tc := range cases {
		proposals := RuleExtract(tc.text)
		if len(proposals) != 1 {
			t.Fatalf("%q 应提取 1 条，得到 %#v", tc.text, proposals)
		}
		p := proposals[0]
		if p.Body != tc.wantBody || p.Type != tc.wantType || p.Pinned != tc.wantPinned || p.Source != "rule" {
			t.Fatalf("%q 提取结果不符: %#v", tc.text, p)
		}
		if p.Confidence <= 0 || p.Name == "" || p.Description == "" {
			t.Fatalf("%q 缺少元数据: %#v", tc.text, p)
		}
	}

	// 不应提取：一次性任务要求 / 问句 / 临时要求 / 闲聊
	for _, text := range []string{
		"不要修改 API 接口",
		"以后都这样好吗？",
		"这次先这样吧",
		"我喜欢咖啡",
		"帮我读一下文件",
	} {
		if proposals := RuleExtract(text); len(proposals) != 0 {
			t.Fatalf("%q 不应提取: %#v", text, proposals)
		}
	}

	// 含密钥：跳过并给 warning
	proposals, warnings := RuleExtractWithWarnings("记住：我的 API key 是 sk-abcdefghijklmnop")
	if len(proposals) != 0 || len(warnings) == 0 {
		t.Fatalf("含密钥应跳过并告警: proposals=%#v warnings=%v", proposals, warnings)
	}

	// 最多 3 条
	many := "记住：偏好内容一。记住：偏好内容二。记住：偏好内容三。记住：偏好内容四。"
	if got := RuleExtract(many); len(got) != 3 {
		t.Fatalf("最多提取 3 条，得到 %d", len(got))
	}

	if !MatchExtractionCue("以后回答都用中文") || !MatchExtractionCue("I usually prefer concise answers") {
		t.Fatal("应命中提取提示词")
	}
	if MatchExtractionCue("帮我读一下文件") {
		t.Fatal("普通任务不应命中提取提示词")
	}
}

func TestSaveEntryDedupeMetadataAndIndex(t *testing.T) {
	ws, _ := setupMemoryEnv(t)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	first, err := SaveEntry(ws, "user", Entry{Name: "回答风格", Body: "回答尽量简洁", Type: "user", Pinned: false, Source: "rule", Confidence: 0.9, SourceSession: "s1", SourceTurn: "t1"}, now)
	if err != nil || first.Action != "added" {
		t.Fatalf("首次保存失败: %#v %v", first, err)
	}
	if !strings.HasPrefix(first.Entry.ID, "mem-") {
		t.Fatalf("id 应为内容哈希: %q", first.Entry.ID)
	}
	entries, _ := Load(ws)
	if len(entries) != 1 || entries[0].Source != "rule" || entries[0].Confidence != 0.9 || entries[0].SourceSession != "s1" || entries[0].Status != "active" {
		t.Fatalf("读取元数据不符: %#v", entries)
	}
	indexRaw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".baton", "memory", "MEMORY.md"))
	if err != nil || !strings.Contains(string(indexRaw), first.Entry.ID) {
		t.Fatalf("索引应写入条目: %v %s", err, string(indexRaw))
	}

	// 标点差异等同内容 → duplicate
	dup, err := SaveEntry(ws, "user", Entry{Body: "回答尽量简洁。", Type: "user"}, now.Add(time.Minute))
	if err != nil || dup.Action != "duplicate" || dup.Entry.ID != first.Entry.ID {
		t.Fatalf("重复内容应 duplicate: %#v %v", dup, err)
	}
	// 被已有记忆包含的短内容 → duplicate
	covered, err := SaveEntry(ws, "user", Entry{Body: "简洁", Type: "user"}, now)
	if err != nil || covered.Action != "duplicate" {
		t.Fatalf("被包含的短内容应 duplicate: %#v %v", covered, err)
	}
	// 更长的同主题内容 → 更新已有条目（superseded）
	longer, err := SaveEntry(ws, "user", Entry{Body: "回答尽量简洁并且使用中文", Type: "user"}, now.Add(2*time.Minute))
	if err != nil || longer.Action != "updated" || longer.Entry.ID != first.Entry.ID || longer.Reason != "superseded" {
		t.Fatalf("更长的包含内容应更新已有条目: %#v %v", longer, err)
	}
	entries, _ = Load(ws)
	if len(entries) != 1 || entries[0].Body != "回答尽量简洁并且使用中文" {
		t.Fatalf("更新后应只有 1 条且内容更新: %#v", entries)
	}
	// 同内容 pinned 提升
	pinnedFirst, err := SaveEntry(ws, "user", Entry{Body: "回答尽量简洁并且使用中文", Type: "user", Pinned: true}, now.Add(3*time.Minute))
	if err != nil || pinnedFirst.Action != "updated" || !pinnedFirst.Entry.Pinned {
		t.Fatalf("同内容应提升为 pinned: %#v %v", pinnedFirst, err)
	}
	indexRaw, _ = os.ReadFile(filepath.Join(os.Getenv("HOME"), ".baton", "memory", "MEMORY.md"))
	if !strings.Contains(string(indexRaw), "[pinned]") {
		t.Fatalf("索引应标记 pinned: %s", indexRaw)
	}

	// 非 pinned 被同内容 pinned 提升
	np, err := SaveEntry(ws, "user", Entry{Body: "代码使用两个空格缩进", Type: "reference"}, now)
	if err != nil || np.Action != "added" {
		t.Fatalf("保存非 pinned 失败: %#v %v", np, err)
	}
	upgraded, err := SaveEntry(ws, "user", Entry{Body: "代码使用两个空格缩进", Type: "reference", Pinned: true}, now)
	if err != nil || upgraded.Action != "updated" || !upgraded.Entry.Pinned {
		t.Fatalf("同内容 pinned 应提升已有条目: %#v %v", upgraded, err)
	}

	// 密钥拦截
	if _, err := SaveEntry(ws, "user", Entry{Body: "我的 API key 是 sk-secret-token-1234567890"}, now); !errors.Is(err, ErrMemorySecret) {
		t.Fatalf("密钥内容应被拒绝: %v", err)
	}
	// 与工作区 AGENTS.md 重复
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Always run go test ./... before committing"), 0o644); err != nil {
		t.Fatal(err)
	}
	skip, err := SaveEntry(ws, "user", Entry{Body: "Always run go test ./... before committing"}, now)
	if err != nil || skip.Action != "skipped" || skip.Reason != "duplicate-of-workspace-instruction" {
		t.Fatalf("与 AGENTS 重复应 skip: %#v %v", skip, err)
	}
	// 非法类型 / 空内容
	if _, err := SaveEntry(ws, "user", Entry{Body: "有效内容", Type: "bad"}, now); err == nil {
		t.Fatal("非法类型应报错")
	}
	if _, err := SaveEntry(ws, "user", Entry{Body: "   "}, now); err == nil {
		t.Fatal("空内容应报错")
	}

	// workspace 作用域写入与读取隔离
	wsEntry, err := SaveEntry(ws, "workspace", Entry{Body: "这个仓库的本机测试需要设置 LOCAL_CACHE=1", Type: "project"}, now)
	if err != nil || wsEntry.Action != "added" || wsEntry.Entry.Scope != "workspace" {
		t.Fatalf("workspace 记忆保存失败: %#v %v", wsEntry, err)
	}
	entries, _ = Load(ws)
	if len(entries) != 3 {
		t.Fatalf("应有 3 条 active 记忆，得到 %d: %#v", len(entries), entries)
	}

	// archive 后 Load 不再返回，索引移除
	if ok, err := ArchiveEntry(ws, "user", first.Entry.ID, now.Add(time.Hour)); err != nil || !ok {
		t.Fatalf("归档失败: %v %v", ok, err)
	}
	entries, _ = Load(ws)
	for _, entry := range entries {
		if entry.ID == first.Entry.ID {
			t.Fatalf("归档条目不应被 Load 返回: %#v", entries)
		}
	}
}

func TestMemorySaveTool(t *testing.T) {
	ws, _ := setupMemoryEnv(t)
	reg := tool.NewRegistry()
	if err := RegisterRecallTool(reg); err != nil {
		t.Fatal(err)
	}
	if err := RegisterSaveTool(reg); err != nil {
		t.Fatal(err)
	}
	var emitted []event.Event
	env := tool.Env{
		Workspace: ws, SessionID: "s1", TurnID: "t1",
		Emit: func(t event.Type, data map[string]any) { emitted = append(emitted, event.New(1, "t1", t, data)) },
	}
	out := reg.Execute(context.Background(), "memory_save", `{"content":"回答都用中文","name":"语言偏好","type":"user","pinned":true,"scope":"user"}`, env)
	if !out.OK || out.Summary != "已保存记忆" {
		t.Fatalf("memory_save 失败: %#v", out)
	}
	if len(emitted) != 1 || emitted[0].Type != event.MemorySaved || event.String(emitted[0].Data, "action") != "added" {
		t.Fatalf("应发出 memory.saved 事件: %#v", emitted)
	}
	entries, _ := Load(ws)
	if len(entries) != 1 || !entries[0].Pinned || entries[0].Source != "tool" {
		t.Fatalf("工具保存结果不符: %#v", entries)
	}
	dup := reg.Execute(context.Background(), "memory_save", `{"content":"回答都用中文。","type":"user","pinned":true}`, env)
	if !dup.OK || !strings.Contains(dup.Render, "已存在") {
		t.Fatalf("重复保存应返回已存在: %#v", dup)
	}
	if len(emitted) != 1 {
		t.Fatal("重复保存不应再发 memory.saved 事件")
	}
	secret := reg.Execute(context.Background(), "memory_save", `{"content":"api key 是 sk-abcdefghijklmnop"}`, env)
	if secret.OK || secret.Error == nil || secret.Error.Code != "memory_rejected" {
		t.Fatalf("密钥应返回 memory_rejected: %#v", secret)
	}
	bad := reg.Execute(context.Background(), "memory_save", `{"content":"x","type":"bad"}`, env)
	if bad.OK || bad.Error == nil || bad.Error.Code != "invalid_args" {
		t.Fatalf("非法 type 应 invalid_args: %#v", bad)
	}

	// memory_recall 能按正文检索到新建记忆
	recall := reg.Execute(context.Background(), "memory_recall", `{"query":"中文"}`, env)
	if !recall.OK || !strings.Contains(recall.Render, "回答都用中文") {
		t.Fatalf("recall 应检索到新记忆: %#v", recall)
	}
}

func TestProcessTurnRulesHybridAndModelExtractor(t *testing.T) {
	ws, _ := setupMemoryEnv(t)
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	result := ProcessTurn(context.Background(), ws, TurnInput{
		SessionID: "s1", TurnID: "t1", UserText: "记住：回答尽量简洁。", AssistantText: "好的",
	}, TurnOptions{Mode: "rules", Now: now})
	if len(result.Saved) != 1 || result.Saved[0].Action != "added" || result.Saved[0].Entry.Source != "rule" {
		t.Fatalf("规则提取结果不符: %#v", result)
	}
	entries, _ := Load(ws)
	if len(entries) != 1 || entries[0].Body != "回答尽量简洁" || !entries[0].Pinned || entries[0].SourceSession != "s1" {
		t.Fatalf("规则提取落盘不符: %#v", entries)
	}
	again := ProcessTurn(context.Background(), ws, TurnInput{
		SessionID: "s1", TurnID: "t2", UserText: "记住：回答尽量简洁。", AssistantText: "好的",
	}, TurnOptions{Mode: "rules", Now: now.Add(time.Minute)})
	if len(again.Saved) != 0 || len(again.Skipped) != 1 || again.Skipped[0].Action != "duplicate" {
		t.Fatalf("重复提取应进入 Skipped: %#v", again)
	}

	// hybrid：规则未命中时用 LLM 提取；密钥候选被过滤
	scripted := provider.Responses(provider.Response{
		Content: "```json\n" + `{"memories":[` +
			`{"name":"回答风格","description":"偏好简洁","content":"回答保持简洁直接","type":"user","pinned":false,"confidence":0.9},` +
			`{"name":"泄露","content":"api key 是 sk-abcdefghijklmnop","confidence":0.99}` +
			`]}` + "\n```",
	})
	extractor := &LLMExtractor{Provider: scripted, ProviderID: "openai", Model: "extract-model", Timeout: time.Second}
	hybrid := ProcessTurn(context.Background(), ws, TurnInput{
		SessionID: "s2", TurnID: "t2", UserText: "I have a strong preference for concise answers", AssistantText: "ok",
	}, TurnOptions{Mode: "hybrid", Extractor: extractor, Now: now.Add(2 * time.Minute)})
	if len(hybrid.Saved) != 1 || hybrid.Saved[0].Entry.Source != "model" || hybrid.Saved[0].Entry.Body != "回答保持简洁直接" {
		t.Fatalf("hybrid 模型提取结果不符: %#v", hybrid)
	}
	if len(hybrid.Proposals) != 1 {
		t.Fatalf("含密钥候选应被 LLMExtractor 过滤: %#v", hybrid.Proposals)
	}
	reqs := scripted.Requests()
	if len(reqs) != 1 || reqs[0].Provider != "openai" || reqs[0].Model != "extract-model" || !strings.Contains(reqs[0].System, "长期记住") {
		t.Fatalf("LLM 提取请求不符: %#v", reqs)
	}
	// 规则命中时 hybrid 不应再调用模型
	hybridRule := ProcessTurn(context.Background(), ws, TurnInput{
		UserText: "记住：以后用中文回答", AssistantText: "好",
	}, TurnOptions{Mode: "hybrid", Extractor: extractor, Now: now.Add(3 * time.Minute)})
	if len(hybridRule.Saved) != 1 || len(scripted.Requests()) != 1 {
		t.Fatalf("规则命中时 hybrid 不应调用模型: %#v reqs=%d", hybridRule, len(scripted.Requests()))
	}
}

func writeRawMemory(t *testing.T, dir, scope string, entry Entry) {
	t.Helper()
	if entry.Status == "" {
		entry.Status = "active"
	}
	if entry.UpdatedAt == "" {
		entry.UpdatedAt = "2026-12-20T00:00:00Z"
	}
	if err := writeEntryToDir(dir, &entry); err != nil {
		t.Fatal(err)
	}
}

type fakeProposer struct {
	got      []Entry
	proposal DreamProposal
	err      error
}

func (f *fakeProposer) Propose(ctx context.Context, entries []Entry) (DreamProposal, error) {
	f.got = append([]Entry(nil), entries...)
	return f.proposal, f.err
}

func TestDreamDeterministicMergeArchiveAndIndex(t *testing.T) {
	ws, home := setupMemoryEnv(t)
	userDir := filepath.Join(home, ".baton", "memory")
	wsDir := filepath.Join(ws, ".baton", "memory")
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// pinned：永不归档
	writeRawMemory(t, userDir, "user", Entry{ID: "pin-chinese", Name: "中文回答", Body: "始终用中文回答", Type: "user", Pinned: true})
	// 与 pinned 重复的非 pinned → 归档
	writeRawMemory(t, userDir, "user", Entry{ID: "dup-pin", Name: "重复", Body: "始终用中文回答。", Type: "user"})
	// 两条重复非 pinned → 保留信息更全（更长）的一条
	writeRawMemory(t, userDir, "user", Entry{ID: "short-1", Name: "简洁", Body: "回答保持简洁先说结论", Type: "user", UpdatedAt: "2026-12-20T00:00:00Z"})
	writeRawMemory(t, userDir, "user", Entry{ID: "long-1", Name: "简洁回答", Body: "回答保持简洁先说结论并补充细节", Type: "user", UpdatedAt: "2026-12-21T00:00:00Z"})
	// 包含关系的同类型短期记忆 → 短的归档
	writeRawMemory(t, userDir, "reference", Entry{ID: "indent-short", Name: "缩进", Body: "使用两个空格缩进", Type: "reference"})
	writeRawMemory(t, userDir, "reference", Entry{ID: "indent-long", Name: "缩进规范", Body: "使用两个空格缩进并且每行不超过 100 列", Type: "reference"})
	// 过期条目 → 归档
	writeRawMemory(t, userDir, "user", Entry{ID: "expired", Name: "过期", Body: "这是一个已过期的临时事实说明", Type: "reference", ExpiresAt: "2026-12-01T00:00:00Z"})
	// 跨作用域重复：workspace 优先，归档 user 的非 pinned 重复
	writeRawMemory(t, userDir, "user", Entry{ID: "user-pnpm", Name: "包管理", Body: "这个项目使用 pnpm 管理依赖", Type: "project"})
	writeRawMemory(t, wsDir, "workspace", Entry{ID: "ws-pnpm", Name: "包管理（项目）", Body: "这个项目使用 pnpm 管理依赖", Type: "project"})

	report, err := Dream(ws, DreamOptions{Now: now})
	if err != nil {
		t.Fatalf("Dream 失败: %v", err)
	}
	if report.Before != 9 || report.After != 4 {
		t.Fatalf("Dream 前后数量不符: before=%d after=%d report=%#v", report.Before, report.After, report)
	}
	if len(report.ArchivedIDs) != 5 || !report.IndexRebuilt || report.ModelUsed {
		t.Fatalf("Dream 报告不符: %#v", report)
	}
	archivedSet := map[string]bool{}
	for _, id := range report.ArchivedIDs {
		archivedSet[id] = true
	}
	for _, want := range []string{"user:dup-pin", "user:short-1", "user:indent-short", "user:expired", "user:user-pnpm"} {
		if !archivedSet[want] {
			t.Fatalf("应归档 %s，实际 %v", want, report.ArchivedIDs)
		}
	}
	// pinned 仍在，Load 只剩 4 条 active
	entries, _ := Load(ws)
	active := map[string]bool{}
	for _, entry := range entries {
		active[entry.ID] = true
	}
	for _, want := range []string{"pin-chinese", "long-1", "indent-long", "ws-pnpm"} {
		if !active[want] {
			t.Fatalf("active 应包含 %s，实际 %v", want, active)
		}
	}
	if len(entries) != 4 {
		t.Fatalf("Load 应返回 4 条 active: %#v", entries)
	}
	// 归档文件状态写回
	raw, _ := os.ReadFile(filepath.Join(userDir, "short-1.md"))
	if !strings.Contains(string(raw), "status: archived") {
		t.Fatalf("归档条目文件应写 status: archived: %s", raw)
	}
	// 索引只列 active，且含 pinned 标记
	indexRaw, _ := os.ReadFile(filepath.Join(userDir, "MEMORY.md"))
	if !strings.Contains(string(indexRaw), "pin-chinese") || strings.Contains(string(indexRaw), "short-1") {
		t.Fatalf("索引应只包含 active 条目: %s", indexRaw)
	}

	// 再次 Dream 应稳定（不再归档）
	again, err := Dream(ws, DreamOptions{Now: now.Add(time.Hour)})
	if err != nil || len(again.ArchivedIDs) != 0 || again.Before != 4 || again.After != 4 {
		t.Fatalf("重复 Dream 应稳定: %#v %v", again, err)
	}
}

func TestDreamModelProposalAndMaxEntries(t *testing.T) {
	ws, home := setupMemoryEnv(t)
	userDir := filepath.Join(home, ".baton", "memory")
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	writeRawMemory(t, userDir, "user", Entry{ID: "pin", Name: "约束", Body: "始终用中文回答", Type: "user", Pinned: true})
	writeRawMemory(t, userDir, "user", Entry{ID: "m1", Name: "旧偏好", Body: "回答先给结论不要寒暄", Type: "user", UpdatedAt: "2026-12-19T00:00:00Z"})
	writeRawMemory(t, userDir, "user", Entry{ID: "m2", Name: "旧偏好2", Body: "回答先给结论不要寒暄并且保持简洁", Type: "user", UpdatedAt: "2026-12-20T00:00:00Z"})
	// m1 会被 m2 包含合并；保留 m2 供模型更新
	writeRawMemory(t, userDir, "reference", Entry{ID: "r1", Name: "事实一", Body: "本机测试端口是 7790", Type: "reference", UpdatedAt: "2026-12-18T00:00:00Z"})
	writeRawMemory(t, userDir, "reference", Entry{ID: "r2", Name: "事实二", Body: "本机测试端口是 7790 并启用调试日志", Type: "reference", UpdatedAt: "2026-12-19T00:00:00Z"})
	writeRawMemory(t, userDir, "reference", Entry{ID: "r3", Name: "废弃事实", Body: "旧日志端口已废弃不再使用", Type: "reference", UpdatedAt: "2026-12-17T00:00:00Z"})

	proposer := &fakeProposer{proposal: DreamProposal{
		ArchiveIDs: []string{"r3", "pin"}, // pin 存在但 pinned → 应被忽略；r3 归档
		Updates: []DreamUpdate{
			{ID: "m1", Name: "被合并到 m2 的旧条目", Body: "新内容不应写入已归档条目"},
			{ID: "r2", Name: "端口事实", Description: "测试端口与日志", Body: "本机测试端口是 7790，并启用调试日志输出", Type: "reference"},
			{ID: "missing", Body: "不存在"},
		},
	}}
	report, err := Dream(ws, DreamOptions{Now: now, Proposer: proposer, MaxEntries: 3})
	if err != nil {
		t.Fatalf("Dream 失败: %v", err)
	}
	if !report.ModelUsed {
		t.Fatal("应标记 ModelUsed")
	}
	// proposer 输入只含非 pinned active 条目
	for _, entry := range proposer.got {
		if entry.Pinned || entry.ID == "pin" {
			t.Fatalf("模型 proposer 不应拿到 pinned 条目: %#v", entry)
		}
		if entry.ID == "pin-chinese" {
			t.Fatal("unexpected")
		}
	}
	entries, _ := Load(ws)
	byID := map[string]Entry{}
	for _, entry := range entries {
		byID[entry.ID] = entry
	}
	if _, ok := byID["pin"]; !ok {
		t.Fatal("pinned 条目不应被归档")
	}
	if _, ok := byID["m1"]; ok {
		t.Fatal("被包含的 m1 应被合并归档")
	}
	r2, ok := byID["r2"]
	if !ok || r2.Body != "本机测试端口是 7790，并启用调试日志输出" || r2.Source != "dream" || r2.Name != "端口事实" {
		t.Fatalf("模型更新未生效: %#v", r2)
	}
	if len(entries) != 3 || byID["m2"].ID == "" {
		t.Fatalf("active 应为 pin/m2/r2: %#v", entries)
	}
	if _, ok := byID["r3"]; ok {
		t.Fatal("模型提议归档的 r3 应已归档")
	}
}

func TestMaybeDreamInterval(t *testing.T) {
	ws, _ := setupMemoryEnv(t)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if _, ran := MaybeDream(ws, base, 24*time.Hour, DreamOptions{}); !ran {
		t.Fatal("首次 MaybeDream 应执行")
	}
	if _, ran := MaybeDream(ws, base.Add(2*time.Hour), 24*time.Hour, DreamOptions{}); ran {
		t.Fatal("间隔内不应重复 dream")
	}
	report, ran := MaybeDream(ws, base.Add(25*time.Hour), 24*time.Hour, DreamOptions{})
	if !ran {
		t.Fatalf("超过间隔应再次 dream: %#v", report)
	}
	if _, err := os.Stat(dreamStatePath()); err != nil {
		t.Fatalf("应写入 dream 状态文件: %v", err)
	}
	// interval<=0 关闭
	if _, ran := MaybeDream(ws, base.Add(100*time.Hour), 0, DreamOptions{}); ran {
		t.Fatal("interval<=0 应关闭自动 dream")
	}
}

func TestLLMDreamProposer(t *testing.T) {
	scripted := provider.Responses(provider.Response{Content: "结果：\n```json\n" + `{"archiveIds":["a"],"updates":[{"id":"b","scope":"user","name":"新标题","description":"新描述","body":"合并后的内容","type":"user"}]}` + "\n```"})
	p := &LLMDreamProposer{Provider: scripted, ProviderID: "deepseek", Model: "cheap", Timeout: time.Second}
	entries := []Entry{
		{ID: "a", Scope: "user", Name: "A", Body: "旧内容", Type: "user"},
		{ID: "b", Scope: "user", Name: "B", Body: "另一条内容", Type: "user"},
		{ID: "p", Scope: "user", Name: "P", Body: "固定约束", Type: "user", Pinned: true},
	}
	proposal, err := p.Propose(context.Background(), entries)
	if err != nil {
		t.Fatalf("Propose 失败: %v", err)
	}
	if len(proposal.ArchiveIDs) != 1 || proposal.ArchiveIDs[0] != "a" || len(proposal.Updates) != 1 || proposal.Updates[0].Body != "合并后的内容" {
		t.Fatalf("提案解析不符: %#v", proposal)
	}
	reqs := scripted.Requests()
	if len(reqs) != 1 || reqs[0].Provider != "deepseek" || reqs[0].Model != "cheap" {
		t.Fatalf("请求参数不符: %#v", reqs)
	}
	content := reqs[0].Messages[0].Content
	if strings.Contains(content, `"id":"p"`) || !strings.Contains(content, `"id":"a"`) {
		t.Fatalf("输入应排除 pinned 条目: %s", content)
	}
	var check map[string]any
	_ = json.Unmarshal([]byte(`{"ok":true}`), &check)
}
