package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baton/internal/agent/tool"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSkillsOverrideAndCatalog(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(home, ".baton", "skills", "review", "SKILL.md"),
		"---\nname: review\ndescription: user review skill\nwhenToUse: before merge\n---\nSECRET_USER_BODY\n")
	writeFile(t, filepath.Join(home, ".baton", "skills", "deploy", "SKILL.md"),
		"---\nname: deploy\ndescription: deploy steps\n---\nDEPLOY_BODY\n")
	writeFile(t, filepath.Join(ws, ".baton", "skills", "review", "SKILL.md"),
		"---\nname: Review\ndescription: workspace review skill\nwhenToUse: when reviewing a PR\n---\nWORKSPACE_BODY\n")
	writeFile(t, filepath.Join(ws, ".baton", "skills", "broken", "SKILL.md"), "---\nname: broken\n")

	list, warnings := Load(ws)
	if len(list) != 2 {
		t.Fatalf("应有 2 个有效技能，得到 %d: %#v (warnings=%v)", len(list), list, warnings)
	}
	if len(warnings) == 0 {
		t.Fatal("损坏的 frontmatter 应产生 warning")
	}
	if list[0].Name != "deploy" || list[1].Name != "Review" {
		t.Fatalf("技能应按名称排序: %#v", list)
	}
	if list[1].Scope != "workspace" || list[1].Body != "WORKSPACE_BODY" || list[1].Description != "workspace review skill" || list[1].WhenToUse != "when reviewing a PR" {
		t.Fatalf("workspace 技能应覆盖 user 同名技能: %#v", list[1])
	}
	found, ok := Find(list, "review")
	if !ok || found.Name != "Review" {
		t.Fatalf("Find 应大小写不敏感: %#v %v", found, ok)
	}
	catalog := CatalogText(list)
	if !strings.Contains(catalog, "deploy: deploy steps") || !strings.Contains(catalog, "Review: workspace review skill") ||
		!strings.Contains(catalog, "适用：when reviewing a PR") {
		t.Fatalf("目录内容不符: %s", catalog)
	}
	if strings.Contains(catalog, "WORKSPACE_BODY") || strings.Contains(catalog, "SECRET_USER_BODY") || strings.Contains(catalog, "DEPLOY_BODY") {
		t.Fatalf("目录不应包含技能正文: %s", catalog)
	}
	if CatalogText(nil) != "" {
		t.Fatal("无技能时目录应为空")
	}
}

func TestSkillToolLoadsBodyOnDemand(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(ws, ".baton", "skills", "release", "SKILL.md"),
		"---\nname: release\ndescription: release checklist\n---\n# Release\nRun tests first.\n")
	reg := tool.NewRegistry()
	if err := RegisterTool(reg); err != nil {
		t.Fatal(err)
	}
	env := tool.Env{Workspace: ws}
	okOut := reg.Execute(context.Background(), "skill", `{"name":"release"}`, env)
	if !okOut.OK || !strings.Contains(okOut.Render, "Run tests first.") || okOut.Summary != "已加载技能" {
		t.Fatalf("skill 工具加载失败: %#v", okOut)
	}
	data, _ := okOut.Data.(map[string]any)
	if data["name"] != "release" {
		t.Fatalf("Data 不符: %#v", data)
	}
	miss := reg.Execute(context.Background(), "skill", `{"name":"nope"}`, env)
	if miss.OK || miss.Error == nil || miss.Error.Code != "unknown_skill" || !strings.Contains(miss.Error.Hint, "release") {
		t.Fatalf("未知技能结果不符: %#v", miss)
	}
	raw, _ := json.Marshal(map[string]any{"name": ""})
	empty := reg.Execute(context.Background(), "skill", string(raw), env)
	if empty.OK || empty.Error == nil || empty.Error.Code != "unknown_skill" {
		t.Fatalf("空名称按未知技能处理: %#v", empty)
	}
}
