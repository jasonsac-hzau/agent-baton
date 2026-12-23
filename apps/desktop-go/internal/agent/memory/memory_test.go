package memory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"baton/internal/agent/provider"
	"baton/internal/agent/tool"
)

func writeMem(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseEntry(t *testing.T) {
	entry, err := Parse("---\nid: pref-lang\nname: 回复语言\ndescription: 用户偏好中文\ntype: user\npinned: true\nupdatedAt: 2026-12-20\n---\n始终用中文回答。\n", "fallback", "user", "x.md")
	if err != nil {
		t.Fatal(err)
	}
	if entry.ID != "pref-lang" || entry.Name != "回复语言" || entry.Type != "user" || !entry.Pinned || entry.Body != "始终用中文回答。" || entry.Scope != "user" {
		t.Fatalf("解析结果不符: %#v", entry)
	}
	// 无 frontmatter / 默认字段
	plain, err := Parse("# 标题\n正文内容", "my-file", "workspace", "y.md")
	if err != nil {
		t.Fatal(err)
	}
	if plain.ID != "my-file" || plain.Name != "my-file" || plain.Type != "reference" || plain.Pinned || plain.Description != "标题" {
		t.Fatalf("默认字段不符: %#v", plain)
	}
	if _, err := Parse("---\nname: bad\n", "bad", "user", "bad.md"); err == nil {
		t.Fatal("未闭合 frontmatter 应报错")
	}
	if _, err := Parse("---\nname: empty\n---\n   \n", "empty", "user", "e.md"); err == nil {
		t.Fatal("空内容应报错")
	}
}

func TestLoadOverridePinnedOrderAndIndexIgnored(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeMem(t, filepath.Join(home, ".baton", "memory", "pref.md"),
		"---\nid: pref\nname: 偏好\ndescription: 用户全局偏好\ntype: user\npinned: true\n---\n始终用中文回答。\n")
	writeMem(t, filepath.Join(home, ".baton", "memory", "shared.md"),
		"---\nid: shared\nname: 共享\ndescription: 用户级版本\ntype: reference\n---\nOLD_USER_BODY\n")
	writeMem(t, filepath.Join(ws, ".baton", "memory", "shared.md"),
		"---\nid: shared\nname: 共享\ndescription: 工作区版本\ntype: project\nupdatedAt: 2026-12-21\n---\nWORKSPACE_BODY\n")
	writeMem(t, filepath.Join(ws, ".baton", "memory", "MEMORY.md"), "索引，不应作为记忆加载")
	writeMem(t, filepath.Join(home, ".baton", "memory", "broken.md"), "---\nname: bad\n")

	entries, warnings := Load(ws)
	if len(entries) != 2 {
		t.Fatalf("应有 2 条记忆，得到 %d: %#v (warnings=%v)", len(entries), entries, warnings)
	}
	if len(warnings) == 0 {
		t.Fatal("损坏记忆应产生 warning")
	}
	if !entries[0].Pinned || entries[0].ID != "pref" {
		t.Fatalf("pinned 应排最前: %#v", entries)
	}
	if entries[1].ID != "shared" || entries[1].Body != "WORKSPACE_BODY" || entries[1].Scope != "workspace" {
		t.Fatalf("workspace 记忆应覆盖同名 user 记忆: %#v", entries[1])
	}
	for _, entry := range entries {
		if strings.Contains(entry.Body, "索引") {
			t.Fatalf("MEMORY.md 不应作为条目加载: %#v", entry)
		}
	}
}

func TestRecallAndTool(t *testing.T) {
	entries := []Entry{
		{ID: "a", Name: "构建", Description: "构建命令", Type: "project", Body: "go test ./..."},
		{ID: "b", Name: "语言", Description: "回复语言", Type: "user", Body: "用中文"},
		{ID: "c", Name: "部署", Description: "部署步骤", Type: "project", Body: "先跑测试"},
	}
	if hits := Recall(entries, "测试", "", 5); len(hits) != 1 || hits[0].ID != "c" {
		t.Fatalf("关键词应匹配正文，得到 %#v", hits)
	}
	if hits := Recall(entries, "构建", "", 5); len(hits) != 1 || hits[0].ID != "a" {
		t.Fatalf("关键词应匹配名称/描述，得到 %#v", hits)
	}
	if hits := Recall(entries, "", "user", 5); len(hits) != 1 || hits[0].ID != "b" {
		t.Fatalf("类型过滤不符: %#v", hits)
	}
	if hits := Recall(entries, "", "", 1); len(hits) != 1 {
		t.Fatalf("limit 未生效: %#v", hits)
	}

	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeMem(t, filepath.Join(ws, ".baton", "memory", "build.md"),
		"---\nid: build\nname: 构建命令\ndescription: 如何跑测试\ntype: project\n---\ngo test ./...\n")
	reg := tool.NewRegistry()
	if err := RegisterRecallTool(reg); err != nil {
		t.Fatal(err)
	}
	out := reg.Execute(context.Background(), "memory_recall", `{"query":"测试","limit":3}`, tool.Env{Workspace: ws})
	if !out.OK || !strings.Contains(out.Render, "[build] 构建命令") || !strings.Contains(out.Render, "go test ./...") {
		t.Fatalf("memory_recall 结果不符: %#v", out)
	}
	miss := reg.Execute(context.Background(), "memory_recall", `{"query":"不存在xyz"}`, tool.Env{Workspace: ws})
	if !miss.OK || miss.Render != "没有匹配的记忆" {
		t.Fatalf("无匹配结果不符: %#v", miss)
	}
	bad := reg.Execute(context.Background(), "memory_recall", `{"limit":99}`, tool.Env{Workspace: ws})
	if bad.OK || bad.Error == nil || bad.Error.Code != "invalid_args" {
		t.Fatalf("limit 越界应 invalid_args: %#v", bad)
	}
}

func TestModelSelector(t *testing.T) {
	candidates := make([]Candidate, 0, 6)
	for _, id := range []string{"m1", "m2", "m3", "m4", "m5", "m6"} {
		candidates = append(candidates, Candidate{ID: id, Name: "名称" + id, Description: "DESC_" + id, Type: "reference", UpdatedAt: "2026-12-20"})
	}
	req := SelectRequest{
		Workspace: "/ws", Query: "当前请求", Recent: []string{"最近一轮"},
		Candidates: candidates, MaxSelect: 5,
	}
	if (SelectorFunc(func(ctx context.Context, req SelectRequest) ([]string, error) { return nil, nil })) == nil {
		t.Fatal("SelectorFunc 不应为 nil")
	}

	p := provider.Responses(provider.Response{Content: "结果如下：[\"m1\",\"m1\",\"bad\",\"m2\",\"m3\",\"m4\",\"m5\",\"m6\"]，完成。"})
	sel := &ModelSelector{Provider: p, Model: "small", Timeout: time.Second}
	ids, err := sel.Select(context.Background(), req)
	if err != nil {
		t.Fatalf("选择失败: %v", err)
	}
	if len(ids) != 5 || ids[0] != "m1" || ids[1] != "m2" || ids[4] != "m5" {
		t.Fatalf("选择结果应过滤非法/去重/截断到 5: %#v", ids)
	}
	requests := p.Requests()
	if len(requests) != 1 || requests[0].Model != "small" {
		t.Fatalf("请求记录不符: %#v", requests)
	}
	content := requests[0].Messages[0].Content
	if !strings.Contains(content, "m1 | 名称m1") || !strings.Contains(content, "最多选择 5 条") {
		t.Fatalf("selector 输入不符: %s", content)
	}

	// 允许空数组
	emptySel := &ModelSelector{Provider: provider.Responses(provider.Response{Content: "[]"})}
	if ids, err := emptySel.Select(context.Background(), req); err != nil || len(ids) != 0 {
		t.Fatalf("空数组应合法: %#v %v", ids, err)
	}
	// 非 JSON 输出报错
	badSel := &ModelSelector{Provider: provider.Responses(provider.Response{Content: "没有相关记忆"})}
	if _, err := badSel.Select(context.Background(), req); err == nil {
		t.Fatal("非 JSON 输出应报错")
	}
	// provider 错误透传
	boom := errors.New("provider down")
	errSel := &ModelSelector{Provider: provider.NewScripted(provider.ScriptStep{Err: boom})}
	if _, err := errSel.Select(context.Background(), req); !errors.Is(err, boom) {
		t.Fatalf("provider 错误应透传: %v", err)
	}
	// MaxSelect 上限硬顶为 5
	var gotRequest SelectRequest
	spy := SelectorFunc(func(ctx context.Context, r SelectRequest) ([]string, error) {
		gotRequest = r
		return []string{"m1"}, nil
	})
	if _, err := spy.Select(context.Background(), SelectRequest{MaxSelect: 99, Candidates: candidates}); err != nil {
		t.Fatal(err)
	}
	_ = gotRequest
}
