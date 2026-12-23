package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"baton/internal/agent/tool"
)

func testRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	reg := tool.NewRegistry()
	if err := RegisterAll(reg); err != nil {
		t.Fatalf("注册工具失败: %v", err)
	}
	return reg
}

func invoke(t *testing.T, reg *tool.Registry, ws, name string, args map[string]any) tool.Outcome {
	t.Helper()
	raw := "{}"
	if args != nil {
		encoded, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(encoded)
	}
	out := reg.Execute(context.Background(), name, raw, tool.Env{Workspace: ws, SpillDir: filepath.Join(t.TempDir(), "spill")})
	return out
}

func writeFixture(t *testing.T, ws, rel, content string) string {
	t.Helper()
	full := filepath.Join(ws, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestRegisterAllTenTools(t *testing.T) {
	reg := testRegistry(t)
	names := reg.Names()
	want := []string{"list_files", "search_files", "search_content", "read_file", "edit_file", "write_file", "apply_patch", "run_command", "todo", "ask_user"}
	if len(names) != len(want) {
		t.Fatalf("应有 %d 个工具，得到 %v", len(want), names)
	}
	for _, name := range want {
		if _, ok := reg.Get(name); !ok {
			t.Fatalf("缺少工具 %s", name)
		}
	}
	readOnly := map[string]bool{"list_files": true, "search_files": true, "search_content": true, "read_file": true, "ask_user": true}
	for _, spec := range reg.Specs() {
		tl, _ := reg.Get(spec.Name)
		if tl.ReadOnly != readOnly[spec.Name] {
			t.Fatalf("工具 %s 的 ReadOnly 标记不符", spec.Name)
		}
		if tl.ReadOnly && !tl.ConcurrencySafe {
			t.Fatalf("只读工具 %s 应标记 ConcurrencySafe", spec.Name)
		}
		if spec.Parameters["type"] != "object" {
			t.Fatalf("工具 %s 缺少 object schema", spec.Name)
		}
	}
}

func TestPathTraversalBlocked(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	outside := filepath.Join(root, "outside.txt")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := testRegistry(t)
	cases := []string{"../outside.txt", "sub/../../outside.txt", filepath.ToSlash(outside)}
	for _, raw := range cases {
		out := invoke(t, reg, ws, "read_file", map[string]any{"path": raw})
		if out.OK || out.Error == nil || out.Error.Code != "outside_workspace" {
			t.Fatalf("路径 %q 应被拒绝，得到 %#v", raw, out)
		}
	}
	out := invoke(t, reg, ws, "write_file", map[string]any{"path": "../evil.txt", "content": "x"})
	if out.OK || out.Error == nil || out.Error.Code != "outside_workspace" {
		t.Fatalf("越界写应被拒绝: %#v", out)
	}
	if _, err := os.Stat(filepath.Join(root, "evil.txt")); err == nil {
		t.Fatal("越界写不应落盘")
	}
	// 符号链接逃逸（Windows 无权限时跳过）
	if err := os.Symlink(outside, filepath.Join(ws, "link.txt")); err == nil {
		linkOut := invoke(t, reg, ws, "read_file", map[string]any{"path": "link.txt"})
		if linkOut.OK || linkOut.Error == nil || linkOut.Error.Code != "outside_workspace" {
			t.Fatalf("符号链接逃逸应被拒绝: %#v", linkOut)
		}
	}
	// 工作区内的路径正常读取
	writeFixture(t, ws, "ok.txt", "hello")
	if out := invoke(t, reg, ws, "read_file", map[string]any{"path": "ok.txt"}); !out.OK {
		t.Fatalf("工作区内文件应可读: %#v", out)
	}
}

func TestListFiles(t *testing.T) {
	ws := t.TempDir()
	writeFixture(t, ws, "a.txt", "a")
	writeFixture(t, ws, "sub/b.go", "b")
	writeFixture(t, ws, "sub/deep/c.go", "c")
	writeFixture(t, ws, "node_modules/x.js", "x")
	writeFixture(t, ws, ".git/config", "g")
	reg := testRegistry(t)

	out := invoke(t, reg, ws, "list_files", nil)
	if !out.OK || !strings.Contains(out.Render, "f  a.txt (1 bytes)") || !strings.Contains(out.Render, "d  sub/") {
		t.Fatalf("默认一层列表不符: %s", out.Render)
	}
	if strings.Contains(out.Render, "node_modules") || strings.Contains(out.Render, ".git") {
		t.Fatalf("应跳过忽略目录: %s", out.Render)
	}
	if strings.Contains(out.Render, "b.go") {
		t.Fatalf("depth=1 不应包含子目录内容: %s", out.Render)
	}
	deep := invoke(t, reg, ws, "list_files", map[string]any{"depth": 2})
	if !deep.OK || !strings.Contains(deep.Render, "f  sub/b.go") || strings.Contains(deep.Render, "c.go") {
		t.Fatalf("depth=2 结果不符: %s", deep.Render)
	}
	if out := invoke(t, reg, ws, "list_files", map[string]any{"path": "a.txt"}); out.OK || out.Error.Code != "not_a_directory" {
		t.Fatalf("对文件 list 应报 not_a_directory: %#v", out)
	}
	if out := invoke(t, reg, ws, "list_files", map[string]any{"depth": 9}); !out.OK || out.Error != nil {
		// depth 超过 3 时 schema 校验会拒绝（maximum=3）
		if out.Error == nil || out.Error.Code != "invalid_args" {
			t.Fatalf("depth 越界应 invalid_args: %#v", out)
		}
	}
}

func TestSearchFilesAndContent(t *testing.T) {
	ws := t.TempDir()
	writeFixture(t, ws, "main.go", "package main\nfunc ParseConfig() {}\n")
	writeFixture(t, ws, "docs/guide.md", "parseconfig is documented\nsecond line\n")
	writeFixture(t, ws, "docs/data.bin", "abc\x00ParseConfig")
	writeFixture(t, ws, "node_modules/pkg/index.js", "ParseConfig")
	reg := testRegistry(t)

	files := invoke(t, reg, ws, "search_files", map[string]any{"query": "main"})
	if !files.OK || files.Render != "main.go" {
		t.Fatalf("文件名搜索不符: %s %#v", files.Render, files.Error)
	}
	if ignored := invoke(t, reg, ws, "search_files", map[string]any{"query": "index"}); !ignored.OK || strings.Contains(ignored.Render, "node_modules") {
		t.Fatalf("search_files 应跳过忽略目录: %s", ignored.Render)
	}
	globby := invoke(t, reg, ws, "search_files", map[string]any{"query": "*.md"})
	if !globby.OK || globby.Render != "docs/guide.md" {
		t.Fatalf("glob 搜索不符: %q", globby.Render)
	}
	if out := invoke(t, reg, ws, "search_files", map[string]any{"query": "   "}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("空 query 应 invalid_args: %#v", out)
	}

	content := invoke(t, reg, ws, "search_content", map[string]any{"query": "parseconfig"})
	if !content.OK || !strings.Contains(content.Render, "main.go:2: func ParseConfig() {}") ||
		!strings.Contains(content.Render, "docs/guide.md:1: parseconfig is documented") {
		t.Fatalf("内容搜索（忽略大小写）不符: %s %#v", content.Render, content.Error)
	}
	if strings.Contains(content.Render, "data.bin") || strings.Contains(content.Render, "node_modules") {
		t.Fatalf("应跳过二进制与忽略目录: %s", content.Render)
	}
	regexOut := invoke(t, reg, ws, "search_content", map[string]any{"query": `func\s+Parse\w+`, "regex": true, "glob": "*.go"})
	if !regexOut.OK || !strings.Contains(regexOut.Render, "main.go:2") || strings.Contains(regexOut.Render, "guide.md") {
		t.Fatalf("正则/glob 搜索不符: %s", regexOut.Render)
	}
	if out := invoke(t, reg, ws, "search_content", map[string]any{"query": "[", "regex": true}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("非法正则应 invalid_args: %#v", out)
	}
	limited := invoke(t, reg, ws, "search_content", map[string]any{"query": "line", "maxResults": 1, "caseSensitive": true})
	if !limited.OK || !strings.Contains(limited.Render, "guide.md:2") {
		t.Fatalf("大小写敏感/上限结果不符: %s", limited.Render)
	}
}

func TestReadFilePaginationAndErrors(t *testing.T) {
	ws := t.TempDir()
	writeFixture(t, ws, "lines.txt", "one\r\ntwo\r\nthree\r\nfour\r\n")
	writeFixture(t, ws, "bin.dat", "abc\x00def")
	reg := testRegistry(t)

	first := invoke(t, reg, ws, "read_file", map[string]any{"path": "lines.txt", "offset": 2, "limit": 2})
	if !first.OK || first.Render != "2\ttwo\n3\tthree" || first.Summary != "2 行（共 4 行），可继续分页" {
		t.Fatalf("分页读取不符: %q %q %#v", first.Render, first.Summary, first.Error)
	}
	data, _ := first.Data.(map[string]any)
	if data["totalLines"] != 4 || data["truncated"] != true {
		t.Fatalf("Data 不符: %#v", data)
	}
	tail := invoke(t, reg, ws, "read_file", map[string]any{"path": "lines.txt", "offset": 4, "limit": 200})
	if !tail.OK || tail.Render != "4\tfour" {
		t.Fatalf("尾页读取不符: %q", tail.Render)
	}
	if out := invoke(t, reg, ws, "read_file", map[string]any{"path": "lines.txt", "offset": 9}); out.OK || out.Error.Code != "offset_out_of_range" {
		t.Fatalf("offset 越界应报错: %#v", out)
	}
	if out := invoke(t, reg, ws, "read_file", map[string]any{"path": "bin.dat"}); out.OK || out.Error.Code != "binary_file" {
		t.Fatalf("二进制应报错: %#v", out)
	}
	if out := invoke(t, reg, ws, "read_file", map[string]any{"path": "missing.txt"}); out.OK || out.Error.Code != "not_found" {
		t.Fatalf("不存在应 not_found: %#v", out)
	}
	if out := invoke(t, reg, ws, "read_file", map[string]any{"path": "."}); out.OK || out.Error.Code != "is_directory" {
		t.Fatalf("目录应 is_directory: %#v", out)
	}
	writeFixture(t, ws, "empty.txt", "")
	empty := invoke(t, reg, ws, "read_file", map[string]any{"path": "empty.txt"})
	if !empty.OK || empty.Render != "(empty file)" {
		t.Fatalf("空文件读取不符: %#v", empty)
	}
}

func TestEditFile(t *testing.T) {
	ws := t.TempDir()
	path := writeFixture(t, ws, "a.txt", "alpha\r\nbeta\r\ngamma\r\n")
	reg := testRegistry(t)

	info, _ := os.Stat(path)
	out := invoke(t, reg, ws, "edit_file", map[string]any{"path": "a.txt", "old": "beta", "new": "BETA", "ifMtime": info.ModTime().UnixMilli()})
	if !out.OK || out.Summary != "1 处替换" {
		t.Fatalf("编辑失败: %#v", out)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "alpha\r\nBETA\r\ngamma\r\n" {
		t.Fatalf("CRLF 应保留且内容替换正确: %q", string(raw))
	}
	// 多行 old/new 也应按 CRLF 应用
	multi := invoke(t, reg, ws, "edit_file", map[string]any{"path": "a.txt", "old": "alpha\nBETA", "new": "A\nB"})
	if !multi.OK {
		t.Fatalf("多行编辑失败: %#v", multi)
	}
	raw, _ = os.ReadFile(path)
	if string(raw) != "A\r\nB\r\ngamma\r\n" {
		t.Fatalf("多行编辑结果不符: %q", string(raw))
	}

	if out := invoke(t, reg, ws, "edit_file", map[string]any{"path": "a.txt", "old": "nope", "new": "x"}); out.OK || out.Error.Code != "no_match" {
		t.Fatalf("无匹配应 no_match: %#v", out)
	}
	writeFixture(t, ws, "dup.txt", "x\nx\n")
	if out := invoke(t, reg, ws, "edit_file", map[string]any{"path": "dup.txt", "old": "x", "new": "y"}); out.OK || out.Error.Code != "ambiguous_match" || !strings.Contains(out.Error.Message, "1, 2") {
		t.Fatalf("多处匹配应 ambiguous_match: %#v", out)
	}
	if out := invoke(t, reg, ws, "edit_file", map[string]any{"path": "a.txt", "old": "A", "new": "Z", "ifMtime": 1}); out.OK || out.Error.Code != "conflict" {
		t.Fatalf("mtime 不匹配应 conflict: %#v", out)
	}
	if out := invoke(t, reg, ws, "edit_file", map[string]any{"path": "a.txt", "old": "", "new": "x"}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("空 old 应 invalid_args: %#v", out)
	}
}

func TestWriteFile(t *testing.T) {
	ws := t.TempDir()
	reg := testRegistry(t)
	created := invoke(t, reg, ws, "write_file", map[string]any{"path": "nested/new.txt", "content": "hello"})
	if !created.OK || created.Summary != "写入 5 bytes" {
		t.Fatalf("新建失败: %#v", created)
	}
	if raw, err := os.ReadFile(filepath.Join(ws, "nested", "new.txt")); err != nil || string(raw) != "hello" {
		t.Fatalf("写入内容不符: %q %v", string(raw), err)
	}
	if out := invoke(t, reg, ws, "write_file", map[string]any{"path": "nested/new.txt", "content": "v2"}); out.OK || out.Error.Code != "file_exists" {
		t.Fatalf("覆盖保护应生效: %#v", out)
	}
	if out := invoke(t, reg, ws, "write_file", map[string]any{"path": "nested/new.txt", "content": "v2", "overwrite": true}); !out.OK {
		t.Fatalf("overwrite=true 应允许: %#v", out)
	}
	if raw, _ := os.ReadFile(filepath.Join(ws, "nested", "new.txt")); string(raw) != "v2" {
		t.Fatalf("覆写内容不符: %q", string(raw))
	}
}

func TestApplyPatchMultiFileAndAtomic(t *testing.T) {
	ws := t.TempDir()
	writeFixture(t, ws, "a.txt", "hello\nworld\n")
	writeFixture(t, ws, "old.txt", "to be deleted\n")
	reg := testRegistry(t)

	patch := `*** Begin Patch
*** Update File: a.txt
@@
 hello
-world
+patch
*** Add File: dir/b.txt
+line1
+line2
*** Delete File: old.txt
*** End Patch`
	out := invoke(t, reg, ws, "apply_patch", map[string]any{"patch": patch})
	if !out.OK {
		t.Fatalf("补丁应用失败: %#v", out)
	}
	if raw, _ := os.ReadFile(filepath.Join(ws, "a.txt")); string(raw) != "hello\npatch\n" {
		t.Fatalf("a.txt 内容不符: %q", string(raw))
	}
	if raw, _ := os.ReadFile(filepath.Join(ws, "dir", "b.txt")); string(raw) != "line1\nline2\n" {
		t.Fatalf("b.txt 内容不符: %q", string(raw))
	}
	if _, err := os.Stat(filepath.Join(ws, "old.txt")); !os.IsNotExist(err) {
		t.Fatal("old.txt 应已删除")
	}

	// 第二个 hunk 匹配失败时，整个补丁不应写入任何文件
	writeFixture(t, ws, "c.txt", "keep\n")
	badPatch := `*** Begin Patch
*** Update File: c.txt
@@
 keep
-x
+y
*** Add File: should-not-exist.txt
+no
*** End Patch`
	bad := invoke(t, reg, ws, "apply_patch", map[string]any{"patch": badPatch})
	if bad.OK || bad.Error == nil || bad.Error.Code != "patch_failed" {
		t.Fatalf("失配补丁应失败: %#v", bad)
	}
	if raw, _ := os.ReadFile(filepath.Join(ws, "c.txt")); string(raw) != "keep\n" {
		t.Fatalf("失败补丁不应修改 c.txt: %q", string(raw))
	}
	if _, err := os.Stat(filepath.Join(ws, "should-not-exist.txt")); !os.IsNotExist(err) {
		t.Fatal("失败补丁不应写入新文件")
	}

	// 格式错误 / 越界路径
	if out := invoke(t, reg, ws, "apply_patch", map[string]any{"patch": "nope"}); out.OK || out.Error.Code != "invalid_patch" {
		t.Fatalf("格式错误应 invalid_patch: %#v", out)
	}
	escape := `*** Begin Patch
*** Add File: ../escape.txt
+bad
*** End Patch`
	if out := invoke(t, reg, ws, "apply_patch", map[string]any{"patch": escape}); out.OK || out.Error.Code != "outside_workspace" {
		t.Fatalf("越界补丁应拒绝: %#v", out)
	}
	existsAdd := `*** Begin Patch
*** Add File: a.txt
+dup
*** End Patch`
	if out := invoke(t, reg, ws, "apply_patch", map[string]any{"patch": existsAdd}); out.OK || out.Error.Code != "patch_failed" {
		t.Fatalf("Add 已存在文件应失败: %#v", out)
	}
}

func TestRunCommand(t *testing.T) {
	ws := t.TempDir()
	writeFixture(t, ws, "sub/marker.txt", "m")
	reg := testRegistry(t)

	okOut := invoke(t, reg, ws, "run_command", map[string]any{"command": "echo hello", "cwd": "sub"})
	if !okOut.OK || !strings.Contains(okOut.Render, "hello") || okOut.Summary != "exit 0" {
		t.Fatalf("命令执行失败: %#v", okOut)
	}
	failOut := invoke(t, reg, ws, "run_command", map[string]any{"command": "exit 3"})
	if failOut.OK || failOut.Error == nil || failOut.Error.Code != "command_failed" || !strings.Contains(failOut.Render, "exit code 3") {
		t.Fatalf("非零退出应失败: %#v", failOut)
	}
	if out := invoke(t, reg, ws, "run_command", map[string]any{"command": "x", "cwd": "../"}); out.OK || out.Error == nil || out.Error.Code != "outside_workspace" {
		t.Fatalf("越界 cwd 应拒绝: %#v", out)
	}
	if out := invoke(t, reg, ws, "run_command", map[string]any{"command": ""}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("空命令应 invalid_args: %#v", out)
	}
	// 超时（跨平台选择等待命令）
	sleepCmd := "sleep 1"
	if runtime.GOOS == "windows" {
		sleepCmd = "ping -n 2 127.0.0.1 > nul"
	}
	timeoutOut := invoke(t, reg, ws, "run_command", map[string]any{"command": sleepCmd, "timeoutMs": 80})
	if timeoutOut.OK || timeoutOut.Error == nil || timeoutOut.Error.Code != "timeout" {
		t.Fatalf("命令超时应失败: %#v", timeoutOut)
	}
}

func TestTodoAndAskUser(t *testing.T) {
	ws := t.TempDir()
	reg := testRegistry(t)
	todo := invoke(t, reg, ws, "todo", map[string]any{"items": []any{
		map[string]any{"text": "读代码", "status": "completed"},
		map[string]any{"text": "改代码", "status": "in_progress"},
	}})
	if !todo.OK || !strings.Contains(todo.Render, "[x] 读代码") || !strings.Contains(todo.Render, "[~] 改代码") {
		t.Fatalf("todo 渲染不符: %#v", todo)
	}
	data, _ := todo.Data.(map[string]any)
	items, _ := data["items"].([]map[string]any)
	if len(items) != 2 || items[0]["status"] != "completed" {
		t.Fatalf("todo Data 不符: %#v", todo.Data)
	}
	if out := invoke(t, reg, ws, "todo", map[string]any{"items": []any{map[string]any{"text": "x", "status": "bad"}}}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("非法状态应 invalid_args: %#v", out)
	}

	ask := invoke(t, reg, ws, "ask_user", map[string]any{"question": "选 A 还是 B？"})
	if !ask.OK || !ask.Pause || !strings.Contains(ask.Render, "选 A 还是 B") {
		t.Fatalf("ask_user 结果不符: %#v", ask)
	}
	if out := invoke(t, reg, ws, "ask_user", map[string]any{"question": " "}); out.OK || out.Error.Code != "invalid_args" {
		t.Fatalf("空问题应 invalid_args: %#v", out)
	}
}
