package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
)

// /route 与 /route/backtest 的行为测试。
// golden 覆盖了 /route 的正常输出；这里补 backtest 的两条分支（可评估 / 不可评估）
// 与 /focus 的入参校验（不做真实激活——那会在测试里抢用户的窗口焦点）。

func decode(t *testing.T, res *http.Response) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	return body
}

func TestRouteBacktestEvaluable(t *testing.T) {
	root := t.TempDir()
	ws := buildFixture(t, root)
	workbuddy.ResetCache()
	dsh.ResetCache()
	datalens.ResetCache()

	srv, err := Start(Options{Port: 0, Token: "bt-token", Root: ws, UIDir: t.TempDir()})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	res := do(t, srv, http.MethodGet, "/api/v1/route/backtest?workspace="+ws, "bt-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	body := decode(t, res)
	if body["evaluable"] != true {
		t.Fatalf("三个工具都有数据时应可评估，得到 %v", body)
	}
	perAgent, _ := body["perAgent"].([]any)
	if len(perAgent) != 3 {
		t.Fatalf("期望 3 个工具，得到 %d", len(perAgent))
	}
	overall, _ := body["overall"].(float64)
	if overall < 0 || overall > 1 {
		t.Fatalf("overall 越界: %v", overall)
	}
	if body["note"] == "" {
		t.Fatal("必须声明这是样本内评估")
	}
}

func TestRouteBacktestNotEvaluable(t *testing.T) {
	// 空工作区：三个工具都没有会话 → 候选为 0，必须显式拒绝给命中率
	empty := t.TempDir()
	workbuddy.ResetCache()
	dsh.ResetCache()
	datalens.ResetCache()

	srv, err := Start(Options{Port: 0, Token: "bt-token", Root: empty, UIDir: t.TempDir()})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	res := do(t, srv, http.MethodGet, "/api/v1/route/backtest?workspace="+empty, "bt-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	body := decode(t, res)
	if body["evaluable"] != false {
		t.Fatalf("候选不足时必须不可评估，得到 %v", body)
	}
	reason, _ := body["reason"].(string)
	if reason == "" {
		t.Fatalf("不可评估必须给出原因，得到 %v", body)
	}
}

func TestFocusRejectsUnknownAgent(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res, _ := doJSON(t, srv, http.MethodPost, "/api/v1/focus", map[string]any{"agent": "chrome"})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非白名单 agent 期望 400，得到 %d", res.StatusCode)
	}
}

func TestFocusRejectsBadBody(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	req, err := http.NewRequest(http.MethodPost, srv.baseURL()+"/api/v1/focus", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("空 body 期望 400，得到 %d", res.StatusCode)
	}
}

func TestFocusRejectsGet(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res := do(t, srv, http.MethodGet, "/api/v1/focus", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET 期望 400（只支持 POST），得到 %d", res.StatusCode)
	}
}
