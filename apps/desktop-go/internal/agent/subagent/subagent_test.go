package subagent

import (
	"context"
	"errors"
	"testing"

	"baton/internal/agent/tool"
)

func TestExploreToolHandler(t *testing.T) {
	reg := tool.NewRegistry()
	if err := RegisterTool(reg); err != nil {
		t.Fatal(err)
	}
	tl, ok := reg.Get("explore")
	if !ok || !tl.ReadOnly || !tl.ConcurrencySafe {
		t.Fatalf("explore 应为只读/并发安全工具: %#v", tl)
	}

	env := tool.Env{Workspace: t.TempDir(), RunSubagent: func(ctx context.Context, prompt string) (string, error) {
		if prompt != "找入口文件" {
			t.Errorf("prompt 透传不符: %q", prompt)
		}
		return "报告：入口是 main.go", nil
	}}
	out := reg.Execute(context.Background(), "explore", `{"prompt":"找入口文件"}`, env)
	if !out.OK || out.Render != "报告：入口是 main.go" || !out.Retain {
		t.Fatalf("explore 成功结果不符: %#v", out)
	}

	// 空 prompt
	if bad := reg.Execute(context.Background(), "explore", `{"prompt":"  "}`, env); bad.OK || bad.Error == nil || bad.Error.Code != "invalid_args" {
		t.Fatalf("空 prompt 应 invalid_args: %#v", bad)
	}
	// 子代理内禁止递归
	envRec := env
	envRec.SubagentActive = true
	if rec := reg.Execute(context.Background(), "explore", `{"prompt":"递归"}`, envRec); rec.OK || rec.Error == nil || rec.Error.Code != "subagent_depth" {
		t.Fatalf("子代理递归应被拒绝: %#v", rec)
	}
	// 未配置运行器
	envNone := tool.Env{Workspace: t.TempDir()}
	if none := reg.Execute(context.Background(), "explore", `{"prompt":"x"}`, envNone); none.OK || none.Error == nil || none.Error.Code != "subagent_unavailable" {
		t.Fatalf("未配置运行器应报错: %#v", none)
	}
	// 运行失败
	envErr := env
	envErr.RunSubagent = func(ctx context.Context, prompt string) (string, error) { return "", errors.New("boom") }
	if failed := reg.Execute(context.Background(), "explore", `{"prompt":"x"}`, envErr); failed.OK || failed.Error == nil || failed.Error.Code != "subagent_failed" {
		t.Fatalf("子代理失败应包装错误: %#v", failed)
	}
}
