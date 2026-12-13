package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestServer 起一个真实监听的服务（端口 0），返回基础信息与清理函数。
// 不用 httptest.ResponseRecorder，是为了让 Host 校验与真实端口一起被测到。
func newTestServer(t *testing.T, uiDir string) *Server {
	t.Helper()
	srv, err := Start(Options{Port: 0, Token: "test-token", Root: t.TempDir(), UIDir: uiDir})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func do(t *testing.T, srv *Server, method, path, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL[:strings.Index(srv.URL, "/?")]+path, nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	return res
}

func TestHealthNeedsNoToken(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res := do(t, srv, http.MethodGet, "/api/v1/health", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if body["ok"] != true || body["version"] != Version {
		t.Fatalf("响应不符: %#v", body)
	}
	if _, exists := body["dispatch"]; exists {
		t.Fatal("dispatch 字段应随 CLI 派发一起删除")
	}
}

func TestAPIWithoutTokenIs401(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res := do(t, srv, http.MethodGet, "/api/v1/messages", "")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401，得到 %d", res.StatusCode)
	}
}

func TestAPIWithWrongTokenIs401(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res := do(t, srv, http.MethodGet, "/api/v1/messages", "wrong")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401，得到 %d", res.StatusCode)
	}
}

func TestAPIWithTokenButUnknownEndpointIs404(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	res := do(t, srv, http.MethodGet, "/api/v1/nope", "test-token")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("期望 404，得到 %d", res.StatusCode)
	}
	var body errorBody
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if body.Error.Code != "BATON_E_USAGE" {
		t.Fatalf("错误码不符: %s", body.Error.Code)
	}
}

func TestHostMismatchIs403(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(srv.handle))
	t.Cleanup(server.Close)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/health", nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	// httptest 用的是自己的端口，Host 与 srv.Port 不一致，应被挡下
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("期望 403，得到 %d", res.StatusCode)
	}
}

func TestStaticServesIndexAndAssets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "js", "app.js"), []byte("export const a = 1;"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, dir)

	res := do(t, srv, http.MethodGet, "/", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type 不符: %s", ct)
	}
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("缺少 no-store: %s", cc)
	}

	res = do(t, srv, http.MethodGet, "/js/app.js", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("Content-Type 不符: %s", ct)
	}
}

func TestResolveStaticNeverEscapesBase(t *testing.T) {
	base := t.TempDir()
	// 这些「越界」写法在 Clean 阶段就被夹回根内，所以判定的是**结果必须仍在 base 内**，
	// 而不是拒绝：拒绝会让 `/../index.html` 这种正常请求也 403，行为与 Node 版不一致。
	cases := []string{
		"/../secret.txt",
		"/..%2fsecret.txt",
		"/js/../../secret.txt",
		"/....//secret.txt",
		"/./index.html",
	}
	for _, raw := range cases {
		full, ok := ResolveStatic(base, raw)
		if !ok {
			continue // 直接拒绝也是安全的
		}
		rel, err := filepath.Rel(base, full)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("%q 解析到 base 之外：%s", raw, full)
		}
	}
	if _, ok := ResolveStatic(base, "/index.html"); !ok {
		t.Fatal("正常路径应通过")
	}
}

func TestBearerOK(t *testing.T) {
	if BearerOK("Bearer abc", "abc") != true {
		t.Fatal("正确 token 应通过")
	}
	if BearerOK("Bearer abd", "abc") != false {
		t.Fatal("错误 token 应拒绝")
	}
	if BearerOK("abc", "abc") != false {
		t.Fatal("缺少 Bearer 前缀应拒绝")
	}
	if BearerOK("Bearer ", "") != false {
		t.Fatal("空 token 应拒绝")
	}
}

func TestHostAllowed(t *testing.T) {
	if !HostAllowed("127.0.0.1:7788", 7788) {
		t.Fatal("回环地址应通过")
	}
	if !HostAllowed("localhost:7788", 7788) {
		t.Fatal("localhost 应通过")
	}
	if HostAllowed("127.0.0.1:7789", 7788) {
		t.Fatal("端口不符应拒绝")
	}
	if HostAllowed("evil.example:7788", 7788) {
		t.Fatal("外部域名应拒绝")
	}
}
