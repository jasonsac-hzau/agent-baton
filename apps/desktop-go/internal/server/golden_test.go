package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
	"baton/internal/wire"
	"baton/internal/workspace"
)

// golden 快照是迁移期的唯一验收口径（scripts/dump-golden.mjs 生成）。
//
// 这里不比较字节，而是把两边都归一化后做结构比较：
// 时间戳、游标、mtime、绝对路径本来就每次不同，比字节只会得到假失败。

var isoRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

type normalizer struct {
	fixture     string
	fixtureRoot string
	encoded     string
}

func (n normalizer) apply(value any, key string) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = n.apply(v, k)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = n.apply(item, key)
		}
		return out
	case string:
		if key == "cursor" {
			return "__CURSOR__"
		}
		if n.encoded != "" && strings.Contains(typed, n.encoded) {
			typed = strings.ReplaceAll(typed, n.encoded, "__ENC__")
		}
		posix := strings.ReplaceAll(typed, "\\", "/")
		// 长前缀优先：ws 在 fixture 根之下
		if posix == n.fixture {
			return "__FIXTURE__"
		}
		if strings.HasPrefix(posix, n.fixture+"/") {
			return "__FIXTURE__" + posix[len(n.fixture):]
		}
		if posix == n.fixtureRoot {
			return "__FIXTURE_ROOT__"
		}
		if strings.HasPrefix(posix, n.fixtureRoot+"/") {
			return "__FIXTURE_ROOT__" + posix[len(n.fixtureRoot):]
		}
		if isoRe.MatchString(typed) {
			return "__TS__"
		}
		return typed
	case float64:
		if key == "mtime" || key == "lastActiveMs" {
			return "__NUM__"
		}
		return typed
	default:
		return value
	}
}

// stabilize 把「顺序不属于契约」的列表按稳定键排好。
func stabilize(payload map[string]any) {
	byPath := func(list []any) {
		sort.SliceStable(list, func(i, j int) bool {
			left, _ := list[i].(map[string]any)
			right, _ := list[j].(map[string]any)
			p1, _ := left["path"].(string)
			p2, _ := right["path"].(string)
			return p1 < p2
		})
	}
	if items, ok := payload["items"].([]any); ok {
		byPath(items)
	}
	if candidates, ok := payload["candidates"].([]any); ok {
		byPath(candidates)
	}
	for _, field := range []string{"items", "candidates"} {
		list, _ := payload[field].([]any)
		for _, item := range list {
			record, _ := item.(map[string]any)
			traces, _ := record["traces"].([]any)
			sort.SliceStable(traces, func(i, j int) bool {
				left, _ := traces[i].(map[string]any)
				right, _ := traces[j].(map[string]any)
				t1, _ := left["tool"].(string)
				t2, _ := right["tool"].(string)
				return t1 < t2
			})
		}
	}
}

// buildFixture 用 testdata/sessions 生成三个工具的目录布局。
func buildFixture(t *testing.T, root string) string {
	t.Helper()
	ws := filepath.Join(root, "ws")
	home := filepath.Join(root, "home")
	appData := filepath.Join(root, "appdata")
	fixtures := filepath.Join("..", "..", "..", "..", "testdata", "sessions")

	if err := os.MkdirAll(filepath.Join(ws, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("# Fixture 工作区\n\n这是 golden 快照用的最小工作区，不含任何真实项目内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "src", "a.ts"), []byte("export const a = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read := func(rel string) string {
		raw, err := os.ReadFile(filepath.Join(fixtures, rel))
		if err != nil {
			t.Fatalf("读 fixture 失败: %v", err)
		}
		return strings.ReplaceAll(string(raw), "{{WS}}", strings.ReplaceAll(ws, "\\", "/"))
	}

	// WorkBuddy
	wbDir := filepath.Join(home, ".workbuddy", "projects", workbuddy.EncodeProjectPath(ws))
	if err := os.MkdirAll(wbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wbDir, "session-fixture-01.jsonl"), []byte(read("workbuddy/session-fixture-01.jsonl")), 0o644); err != nil {
		t.Fatal(err)
	}

	// dsh：写成两帧，与真实文件一致（每次追加新增一帧）
	dshDir := filepath.Join(home, ".dsh", "sessions", dsh.EncodeProjectPath(ws), "session-fixture-01")
	if err := os.MkdirAll(dshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(read("dsh/session-fixture-01.jsonl"), "\n"), "\n")
	half := (len(lines) + 1) / 2
	encoder, encErr := zstd.NewWriter(nil)
	if encErr != nil {
		t.Fatal(encErr)
	}
	frame1 := encoder.EncodeAll([]byte(strings.Join(lines[:half], "\n")+"\n"), nil)
	frame2 := encoder.EncodeAll([]byte(strings.Join(lines[half:], "\n")+"\n"), nil)
	encoder.Close()
	if err := os.WriteFile(filepath.Join(dshDir, dsh.SessionFileName), append(frame1, frame2...), 0o644); err != nil {
		t.Fatal(err)
	}

	// CaDt-DataLens
	bucket := filepath.Join(appData, "CandySweet", "CaDt-DataLens", "ai-sessions", "bucket01")
	if err := os.MkdirAll(filepath.Join(bucket, "session-fixture-01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bucket, "ws.json"), []byte(`{"workspace":"`+strings.ReplaceAll(ws, "\\", "/")+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bucket, "session-fixture-01", "session.v1.jsonl"), []byte(read("datalens/session.v1.jsonl")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bucket, "session-fixture-01", "meta.json"), []byte(read("datalens/meta.json")), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", appData)
	return ws
}

// TestGoldenParity 对比 Go 输出与 golden 快照。
//
// fs/* 与 route 不在本测试范围（B4/B5 实现后补）；其余六个端点必须逐字段一致。
func TestGoldenParity(t *testing.T) {
	root := t.TempDir()
	ws := buildFixture(t, root)

	workbuddy.ResetCache()
	dsh.ResetCache()
	datalens.ResetCache()
	workspace.InvalidateDiscovery()
	wire.Register()

	srv, err := Start(Options{Port: 0, Token: "golden-token", Root: ws, UIDir: t.TempDir()})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	cases := []struct{ name, path string }{
		{"health", "/api/v1/health?workspace=" + ws},
		{"workspaces", "/api/v1/workspaces?workspace=" + ws},
		{"messages-all", "/api/v1/messages?agent=all&limit=50&workspace=" + ws},
		{"messages-incremental", "/api/v1/messages?agent=all&since=2030-01-01T00:00:00.000Z&workspace=" + ws},
		{"timeline", "/api/v1/timeline?limit=50&workspace=" + ws},
		{"turns-workbuddy", "/api/v1/turns?agent=workbuddy&limit=10&workspace=" + ws},
		{"fs-list", "/api/v1/fs/list?path=.&workspace=" + ws},
		{"fs-read", "/api/v1/fs/read?path=README.md&workspace=" + ws},
		{"fs-stat", "/api/v1/fs/stat?path=src/a.ts&workspace=" + ws},
		{"route", "/api/v1/route?task=%E5%AF%BC%E5%87%BA%E4%B8%80%E4%B8%AA%E6%8A%A5%E8%A1%A8&workspace=" + ws},
	}

	norm := normalizer{
		fixture:     strings.ReplaceAll(ws, "\\", "/"),
		fixtureRoot: strings.ReplaceAll(root, "\\", "/"),
		encoded:     workbuddy.EncodeProjectPath(ws),
	}
	goldenDir := filepath.Join("..", "..", "..", "..", "testdata", "golden")

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := fetchJSON(t, srv, testCase.path)
			normalizedActual, _ := norm.apply(actual, "").(map[string]any)
			stabilize(normalizedActual)

			rawGolden, readErr := os.ReadFile(filepath.Join(goldenDir, testCase.name+".json"))
			if readErr != nil {
				t.Fatalf("读 golden 失败: %v", readErr)
			}
			var expected map[string]any
			if err := json.Unmarshal(rawGolden, &expected); err != nil {
				t.Fatalf("解析 golden 失败: %v", err)
			}
			stabilize(expected)

			if !reflect.DeepEqual(normalizedActual, expected) {
				actualJSON, _ := json.MarshalIndent(normalizedActual, "", "  ")
				expectedJSON, _ := json.MarshalIndent(expected, "", "  ")
				t.Fatalf("与 golden 不一致\n--- 实际 ---\n%s\n--- 期望 ---\n%s", actualJSON, expectedJSON)
			}
		})
	}
}

func fetchJSON(t *testing.T, srv *Server, path string) any {
	t.Helper()
	res := do(t, srv, "GET", path, "golden-token")
	var payload any
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	return payload
}
