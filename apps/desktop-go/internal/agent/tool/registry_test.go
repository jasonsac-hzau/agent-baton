package tool

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"baton/internal/agent/provider"
)

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	reg := NewRegistry()
	reg.SetMaxParallel(4)
	err := reg.Register(Tool{
		Name: "echo", Description: "echo", ReadOnly: true, ConcurrencySafe: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
				"mode": map[string]any{"type": "string", "enum": []any{"a", "b"}},
				"n":    map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
				"tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required":             []any{"text"},
			"additionalProperties": false,
		},
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			text, _ := args["text"].(string)
			return Result{OK: true, Render: text, Summary: "echo"}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestParseArgs(t *testing.T) {
	args, err := ParseArgs(`{"text":"hi"}`)
	if err != nil || args["text"] != "hi" {
		t.Fatalf("解析失败: %#v %v", args, err)
	}
	empty, err := ParseArgs("   ")
	if err != nil || len(empty) != 0 {
		t.Fatalf("空参数应视为空对象: %#v %v", empty, err)
	}
	if _, err := ParseArgs(`[1,2]`); err == nil {
		t.Fatal("数组参数应报错")
	}
	if _, err := ParseArgs(`{"a":`); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	if _, err := ParseArgs(`{"a":1}{"b":2}`); err == nil {
		t.Fatal("尾随内容应报错")
	}
}

func TestValidateArgs(t *testing.T) {
	reg := newTestRegistry(t)
	spec, _ := reg.Get("echo")
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "text 为必填项"},
		{map[string]any{"text": 1}, "text 必须是字符串"},
		{map[string]any{"text": "x", "mode": "c"}, "mode 必须是 a/b 之一"},
		{map[string]any{"text": "x", "n": 1.5}, "n 必须是整数"},
		{map[string]any{"text": "x", "n": 9}, "n 不能大于 5"},
		{map[string]any{"text": "x", "extra": true}, "extra 不是允许的参数"},
		{map[string]any{"text": "x", "tags": []any{"a", 2}}, "tags[1] 必须是字符串"},
	}
	for _, tc := range cases {
		issues := ValidateArgs(spec.Parameters, tc.args)
		found := false
		for _, issue := range issues {
			if strings.Contains(issue, tc.want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("args=%#v 期望包含 %q，得到 %v", tc.args, tc.want, issues)
		}
	}
	if issues := ValidateArgs(spec.Parameters, map[string]any{"text": "x", "mode": "a", "n": 5, "tags": []any{"t"}}); len(issues) != 0 {
		t.Fatalf("合法参数不应报错: %v", issues)
	}
}

func TestExecuteUnknownInvalidAndError(t *testing.T) {
	reg := newTestRegistry(t)
	env := Env{Workspace: t.TempDir()}
	unknown := reg.Execute(context.Background(), "nope", "{}", env)
	if unknown.OK || unknown.Error == nil || unknown.Error.Code != "unknown_tool" {
		t.Fatalf("未知工具结果不符: %#v", unknown)
	}
	badJSON := reg.Execute(context.Background(), "echo", "{", env)
	if badJSON.OK || badJSON.Error.Code != "invalid_args" {
		t.Fatalf("非法 JSON 应 invalid_args: %#v", badJSON)
	}
	missing := reg.Execute(context.Background(), "echo", "{}", env)
	if missing.OK || missing.Error.Code != "invalid_args" || !strings.Contains(missing.Render, "Error [invalid_args]") {
		t.Fatalf("缺少必填参数结果不符: %#v", missing)
	}
	if err := reg.Register(Tool{
		Name: "fail", Description: "fail",
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			return Result{OK: false, Render: "detail", Error: &Error{Code: "boom", Message: "爆炸", Hint: "修正一下"}}
		},
	}); err != nil {
		t.Fatal(err)
	}
	failed := reg.Execute(context.Background(), "fail", "{}", env)
	if failed.OK || failed.Error == nil || failed.Error.Code != "boom" || !strings.Contains(failed.Render, "Hint: 修正一下") || !strings.Contains(failed.Render, "detail") {
		t.Fatalf("失败结果渲染不符: %#v", failed)
	}
	if failed.Summary != "爆炸" {
		t.Fatalf("失败 summary 应为错误消息: %#v", failed)
	}
}

func TestOutputTruncationAndSpill(t *testing.T) {
	reg := NewRegistry()
	full := strings.Repeat("0123456789", 1500) // 15000 chars
	if err := reg.Register(Tool{
		Name: "big", Description: "big", MaxOutputTokens: 100, // maxChars=400
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			return Result{OK: true, Render: full}
		},
	}); err != nil {
		t.Fatal(err)
	}
	spillDir := t.TempDir()
	out := reg.ExecuteBatch(context.Background(), []provider.ToolCall{{ID: "call-1", Name: "big", Arguments: "{}"}},
		Env{Workspace: t.TempDir(), SpillDir: spillDir})[0]
	if !out.OK || !out.Meta.Truncated {
		t.Fatalf("应标记截断: %#v", out)
	}
	if !strings.Contains(out.Render, "output truncated") || !strings.Contains(out.Render, "call-1.log") {
		t.Fatalf("截断标记/spill 路径缺失: %s", out.Render)
	}
	if len([]rune(out.Render)) > 400+200 {
		t.Fatalf("截断后长度过大: %d", len([]rune(out.Render)))
	}
	raw, err := os.ReadFile(out.Meta.SpillPath)
	if err != nil || string(raw) != full {
		t.Fatalf("spill 文件应保存完整输出: %v len=%d", err, len(raw))
	}
	// 无 Render 时回退 JSON 渲染
	if err := reg.Register(Tool{Name: "data", Description: "data", Handler: func(ctx context.Context, args map[string]any, env Env) Result {
		return Result{OK: true, Data: map[string]any{"k": "v"}}
	}}); err != nil {
		t.Fatal(err)
	}
	dataOut := reg.Execute(context.Background(), "data", "{}", Env{})
	if dataOut.Render != `{"k":"v"}` {
		t.Fatalf("Data 默认渲染应为 JSON: %q", dataOut.Render)
	}
}

func TestTimeoutCancelAndPanic(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(Tool{
		Name: "sleep", Description: "sleep", Timeout: 30 * time.Millisecond,
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			<-ctx.Done()
			return Result{OK: true, Render: "done"}
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(Tool{
		Name: "panic", Description: "panic",
		Handler: func(ctx context.Context, args map[string]any, env Env) Result { panic("bad") },
	}); err != nil {
		t.Fatal(err)
	}
	out := reg.Execute(context.Background(), "sleep", "{}", Env{})
	if out.OK || out.Error == nil || out.Error.Code != "timeout" {
		t.Fatalf("超时应返回 timeout: %#v", out)
	}
	panicked := reg.Execute(context.Background(), "panic", "{}", Env{})
	if panicked.OK || panicked.Error == nil || panicked.Error.Code != "internal" || !strings.Contains(panicked.Error.Message, "bad") {
		t.Fatalf("panic 应被恢复: %#v", panicked)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := reg.Execute(ctx, "sleep", "{}", Env{})
	if cancelled.OK || cancelled.Error == nil || cancelled.Error.Code != "cancelled" {
		t.Fatalf("取消应返回 cancelled: %#v", cancelled)
	}
}

func TestParallelReadsAndSerialWritesAndOrder(t *testing.T) {
	reg := NewRegistry()
	reg.SetMaxParallel(4)
	var activeReads, peakReads, activeWrites, peakWrites int32
	if err := reg.Register(Tool{
		Name: "read_slow", Description: "read", ReadOnly: true, ConcurrencySafe: true,
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			now := atomic.AddInt32(&activeReads, 1)
			for {
				peak := atomic.LoadInt32(&peakReads)
				if now <= peak || atomic.CompareAndSwapInt32(&peakReads, peak, now) {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
			atomic.AddInt32(&activeReads, -1)
			name, _ := args["name"].(string)
			return Result{OK: true, Render: name}
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(Tool{
		Name: "write_slow", Description: "write",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
		Handler: func(ctx context.Context, args map[string]any, env Env) Result {
			now := atomic.AddInt32(&activeWrites, 1)
			for {
				peak := atomic.LoadInt32(&peakWrites)
				if now <= peak || atomic.CompareAndSwapInt32(&peakWrites, peak, now) {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
			atomic.AddInt32(&activeWrites, -1)
			name, _ := args["name"].(string)
			return Result{OK: true, Render: name}
		},
	}); err != nil {
		t.Fatal(err)
	}
	calls := []provider.ToolCall{
		{ID: "r1", Name: "read_slow", Arguments: `{"name":"r1"}`},
		{ID: "r2", Name: "read_slow", Arguments: `{"name":"r2"}`},
		{ID: "r3", Name: "read_slow", Arguments: `{"name":"r3"}`},
		{ID: "r4", Name: "read_slow", Arguments: `{"name":"r4"}`},
		{ID: "w1", Name: "write_slow", Arguments: `{"name":"w1"}`},
		{ID: "w2", Name: "write_slow", Arguments: `{"name":"w2"}`},
		{ID: "r5", Name: "read_slow", Arguments: `{"name":"r5"}`},
		{ID: "r6", Name: "read_slow", Arguments: `{"name":"r6"}`},
	}
	start := time.Now()
	outcomes := reg.ExecuteBatch(context.Background(), calls, Env{Workspace: t.TempDir()})
	elapsed := time.Since(start)
	if len(outcomes) != len(calls) {
		t.Fatalf("结果数不符: %d", len(outcomes))
	}
	for index, call := range calls {
		if outcomes[index].CallID != call.ID || outcomes[index].Render != call.ID {
			t.Fatalf("结果顺序不符 [%d]: %#v", index, outcomes[index])
		}
	}
	if peakReads < 2 {
		t.Fatalf("只读工具应并行执行，峰值并发 %d", peakReads)
	}
	if peakReads > 4 {
		t.Fatalf("并发不应超过上限 4，峰值 %d", peakReads)
	}
	if peakWrites != 1 {
		t.Fatalf("写工具应串行，峰值 %d", peakWrites)
	}
	// 4 读并行(100ms) + 2 写串行(100ms) + 2 读并行(100ms) ≈ 300ms；全串行需 600ms+
	if elapsed > 520*time.Millisecond {
		t.Fatalf("并行调度未生效，耗时 %v", elapsed)
	}
}

func TestExecuteBatchEmpty(t *testing.T) {
	reg := NewRegistry()
	if out := reg.ExecuteBatch(context.Background(), nil, Env{}); len(out) != 0 {
		t.Fatalf("空批次应返回空结果: %#v", out)
	}
}

func TestRegistrySpecsAndNames(t *testing.T) {
	reg := newTestRegistry(t)
	specs := reg.Specs()
	if len(specs) != 1 || specs[0].Name != "echo" || specs[0].Description != "echo" {
		t.Fatalf("specs 不符: %#v", specs)
	}
	if names := reg.Names(); len(names) != 1 || names[0] != "echo" {
		t.Fatalf("names 不符: %#v", names)
	}
	if err := reg.Register(Tool{Name: "echo"}); err == nil {
		t.Fatal("重复注册或缺少 handler 应报错")
	}
}
