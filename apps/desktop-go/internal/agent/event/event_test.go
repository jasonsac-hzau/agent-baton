package event

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNewAndValidate(t *testing.T) {
	item := New(1, "turn-1", TurnStarted, nil)
	if err := item.Validate(); err != nil {
		t.Fatalf("合法事件不应报错: %v", err)
	}
	if item.TurnID != "turn-1" || item.V != Version || item.TS == "" {
		t.Fatalf("事件字段不符: %#v", item)
	}
	if item.Data == nil {
		t.Fatal("data 应为空 map 而不是 nil")
	}

	cases := []Event{
		{V: 2, Seq: 1, TS: item.TS, Type: SessionStarted},
		{V: Version, Seq: 0, TS: item.TS, Type: SessionStarted},
		{V: Version, Seq: 1, TS: "", Type: SessionStarted},
		{V: Version, Seq: 1, TS: item.TS, Type: "bogus"},
	}
	for _, bad := range cases {
		if err := bad.Validate(); err == nil {
			t.Fatalf("非法事件应校验失败: %#v", bad)
		}
	}
	if IsValidType(Type("nope")) || !IsValidType(ModelResponse) {
		t.Fatal("IsValidType 结果不符")
	}
}

func TestStoreAppendReadAndSeq(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	first, err := store.Append("hs-1", "t1", SessionStarted, map[string]any{"workspace": "C:/ws"})
	if err != nil {
		t.Fatalf("追加失败: %v", err)
	}
	if first.Seq != 1 || first.Type != SessionStarted {
		t.Fatalf("首条事件不符: %#v", first)
	}
	second, err := store.Append("hs-1", "t1", UserMessage, map[string]any{"text": "hello"})
	if err != nil || second.Seq != 2 {
		t.Fatalf("第二条事件 seq 应为 2: %#v %v", second, err)
	}

	events, err := store.Read("hs-1")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(events) != 2 || events[1].Data["text"] != "hello" {
		t.Fatalf("事件内容不符: %#v", events)
	}
	if last, _ := store.LastSeq("hs-1"); last != 2 {
		t.Fatalf("LastSeq 应为 2，得到 %d", last)
	}
	if _, err := os.Stat(filepath.Join(dir, "hs-1.events.jsonl")); err != nil {
		t.Fatalf("事件文件应存在: %v", err)
	}

	empty, err := store.Read("hs-missing")
	if err != nil || len(empty) != 0 {
		t.Fatalf("缺失会话应返回空事件: %#v %v", empty, err)
	}
}

func TestStoreRejectsInvalidID(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.Append("../evil", "", SessionStarted, nil); !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("路径穿越 id 应拒绝: %v", err)
	}
	if _, err := store.Read(""); !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("空 id 应拒绝: %v", err)
	}
}

func TestStoreToleratesTruncatedLastLine(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, err := store.Append("hs-1", "", SessionStarted, nil); err != nil {
		t.Fatal(err)
	}
	path, _ := store.Path("hs-1")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟崩溃时写了一半的 JSON（无换行结尾）
	if _, err := file.WriteString(`{"v":1,"seq":2,"ts":"2026`); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()

	events, err := store.Read("hs-1")
	if err != nil {
		t.Fatalf("尾部半行应被忽略: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("应只读到 1 条完整事件: %#v", events)
	}

	// 继续追加应基于最后一条完整事件的 seq
	next, err := store.Append("hs-1", "", UserMessage, map[string]any{"text": "after"})
	if err != nil {
		t.Fatalf("追加失败: %v", err)
	}
	if next.Seq != 2 {
		t.Fatalf("追加 seq 应为 2，得到 %d", next.Seq)
	}
}

func TestStoreRejectsCorruptMiddleLine(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	path, _ := store.Path("hs-1")
	content := "not-json\n" + `{"v":1,"seq":2,"ts":"2026-01-01T00:00:00.000Z","type":"user.message"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read("hs-1"); err == nil {
		t.Fatal("中间损坏行应报错")
	}
}

func TestSumUsage(t *testing.T) {
	events := []Event{
		New(1, "", TurnStarted, nil),
		New(2, "", ModelResponse, map[string]any{
			"usage": map[string]any{"inputTokens": 100, "cachedInputTokens": 40, "outputTokens": 20, "totalTokens": 120},
		}),
		New(3, "", ModelResponse, map[string]any{
			"usage": map[string]any{"inputTokens": 80, "cachedInputTokens": 10, "outputTokens": 10, "totalTokens": 90},
		}),
		New(4, "", ContextSummary, map[string]any{"savedTokens": 500}),
		New(5, "", ToolCall, nil),
		New(6, "", ToolResult, map[string]any{"ok": true, "exitCode": 0}),
		New(7, "", ToolResult, map[string]any{"ok": false, "exitCode": 1}),
	}
	usage := SumUsage(events)
	if usage.TurnCount != 1 || usage.Requests != 2 || usage.InputTokens != 180 || usage.CachedInputTokens != 50 ||
		usage.OutputTokens != 30 || usage.TotalTokens != 210 || usage.Compactions != 1 || usage.CompactionSaved != 500 ||
		usage.ToolCalls != 1 || usage.ToolFailures != 1 {
		t.Fatalf("用量统计不符: %#v", usage)
	}
}

func TestDataHelpers(t *testing.T) {
	data := map[string]any{
		"text": "hi", "n": float64(3), "f": 0.5, "ok": true,
		"list": []any{"a", "b"}, "obj": map[string]any{"k": "v"},
	}
	if String(data, "text") != "hi" || Int64(data, "n") != 3 || Float64(data, "f") != 0.5 || !Bool(data, "ok") {
		t.Fatal("基础取值不符")
	}
	if strings := Strings(data, "list"); len(strings) != 2 || strings[1] != "b" {
		t.Fatalf("Strings 取值不符: %#v", strings)
	}
	if Map(data, "obj")["k"] != "v" {
		t.Fatal("Map 取值不符")
	}
	if String(data, "missing") != "" || BoolDefault(data, "missing", true) != true {
		t.Fatal("缺失键应返回零值/fallback")
	}
}
