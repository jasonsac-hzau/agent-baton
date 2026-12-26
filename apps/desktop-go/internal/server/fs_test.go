package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baton/internal/workspace"
)

// fs 系列的行为测试。golden 只覆盖三种正常路径（list / read 文本 / stat），
// 这里补的是「越界、冲突、上限、二进制分流」——它们不出现在快照里，但一旦回归
// 就是数据损坏（静默覆盖）或安全漏洞（路径逃逸）。

func newFsServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	return newTestServer(t, t.TempDir()), root
}

func fsPath(root, path string, extra string) string {
	query := url.Values{}
	query.Set("workspace", root)
	if path != "" {
		query.Set("path", path)
	}
	base := "/api/v1/fs/"
	if extra != "" {
		base = extra
	}
	return base + "?" + query.Encode()
}

func doJSON(t *testing.T, srv *Server, method, path string, body any) (*http.Response, map[string]any) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	req, err := http.NewRequest(method, srv.baseURL()+path, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求失败: %v", err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	var decoded map[string]any
	_ = json.NewDecoder(res.Body).Decode(&decoded)
	return res, decoded
}

func TestFsTraversalIs403(t *testing.T) {
	srv, root := newFsServer(t)
	cases := []string{"..", "../..", "../../windows/win.ini", "sub/../../a.txt"}
	for _, raw := range cases {
		res := do(t, srv, http.MethodGet, fsPath(root, raw, "/api/v1/fs/list"), "test-token")
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%q 期望 403，得到 %d", raw, res.StatusCode)
		}
	}
}

func TestFsUnknownActionIs404(t *testing.T) {
	srv, root := newFsServer(t)
	res := do(t, srv, http.MethodGet, fsPath(root, "a.txt", "/api/v1/fs/nope"), "test-token")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("期望 404，得到 %d", res.StatusCode)
	}
}

func TestFsReadDirIs400(t *testing.T) {
	srv, root := newFsServer(t)
	res := do(t, srv, http.MethodGet, fsPath(root, "sub", "/api/v1/fs/read"), "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("期望 400，得到 %d", res.StatusCode)
	}
}

func TestFsReadTooLarge(t *testing.T) {
	srv, root := newFsServer(t)
	big := filepath.Join(root, "big.txt")
	if err := os.WriteFile(big, make([]byte, fsMaxReadBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	res := do(t, srv, http.MethodGet, fsPath(root, "big.txt", "/api/v1/fs/read"), "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["kind"] != "too-large" {
		t.Fatalf("期望 too-large，得到 %v", body["kind"])
	}
}

func TestFsReadBinaryAndNonUTF8(t *testing.T) {
	srv, root := newFsServer(t)

	// 文件名不能用 nul.*：Windows 把 NUL 及带扩展名的 NUL.* 当保留设备，
	// 写入会被丢弃，读回空文件而误判成文本。
	zero := filepath.Join(root, "zero.bin")
	if err := os.WriteFile(zero, []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	res := do(t, srv, http.MethodGet, fsPath(root, "zero.bin", "/api/v1/fs/read"), "test-token")
	_ = json.NewDecoder(res.Body).Decode(&body)
	if body["kind"] != "binary" {
		t.Fatalf("NUL 文件期望 binary，得到 %v", body["kind"])
	}
	if _, hasReason := body["reason"]; hasReason {
		t.Fatal("NUL 探测应为无 reason 的 binary")
	}

	gbk := filepath.Join(root, "gbk.txt")
	// GBK 的「中文」：D6 D0 CE C4，不是合法 UTF-8
	if err := os.WriteFile(gbk, []byte{0xD6, 0xD0, 0xCE, 0xC4}, 0o644); err != nil {
		t.Fatal(err)
	}
	body = nil
	res = do(t, srv, http.MethodGet, fsPath(root, "gbk.txt", "/api/v1/fs/read"), "test-token")
	_ = json.NewDecoder(res.Body).Decode(&body)
	if body["kind"] != "binary" || body["reason"] != "非 UTF-8 编码" {
		t.Fatalf("非 UTF-8 期望 binary + reason，得到 %v / %v", body["kind"], body["reason"])
	}
}

func TestFsReadImageIsPreviewable(t *testing.T) {
	srv, root := newFsServer(t)
	if err := os.WriteFile(filepath.Join(root, "x.png"), []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}
	res := do(t, srv, http.MethodGet, fsPath(root, "x.png", "/api/v1/fs/read"), "test-token")
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	if body["kind"] != "image" || body["mime"] != "image/png" || body["ext"] != ".png" {
		t.Fatalf("期望 image/png，得到 %v", body)
	}
}

func TestFsRawHeadersAndLimit(t *testing.T) {
	srv, root := newFsServer(t)
	if err := os.WriteFile(filepath.Join(root, "x.png"), []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := do(t, srv, http.MethodGet, fsPath(root, "x.png", "/api/v1/fs/raw"), "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type 不符: %s", ct)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("缺少 nosniff")
	}
	if res.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("缺少 CSP")
	}
	if res.Header.Get("Content-Length") != "7" {
		t.Fatalf("Content-Length 不符: %s", res.Header.Get("Content-Length"))
	}

	huge := filepath.Join(root, "huge.bin")
	file, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(fsMaxRawBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	res = do(t, srv, http.MethodGet, fsPath(root, "huge.bin", "/api/v1/fs/raw"), "test-token")
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限期望 413，得到 %d", res.StatusCode)
	}
}

func TestFsWriteRequiresIfMtime(t *testing.T) {
	srv, root := newFsServer(t)
	res, body := doJSON(t, srv, http.MethodPut, fsPath(root, "a.txt", "/api/v1/fs/write"), map[string]any{"text": "changed\n"})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("缺少 ifMtime 期望 409，得到 %d", res.StatusCode)
	}
	errorBody, _ := body["error"].(map[string]any)
	if errorBody["code"] != "BATON_E_FILE_STALE" {
		t.Fatalf("错误码不符: %v", errorBody["code"])
	}
	current, _ := body["current"].(map[string]any)
	if current["text"] != "hello\n" {
		t.Fatalf("409 必须带回当前内容，得到 %v", current["text"])
	}

	// 磁盘内容必须没被改动
	raw, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || string(raw) != "hello\n" {
		t.Fatalf("409 后文件被改了: %q", string(raw))
	}
}

func TestFsWriteStaleMtime(t *testing.T) {
	srv, root := newFsServer(t)
	res, _ := doJSON(t, srv, http.MethodPut, fsPath(root, "a.txt", "/api/v1/fs/write"),
		map[string]any{"text": "changed\n", "ifMtime": 1})
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("过期 mtime 期望 409，得到 %d", res.StatusCode)
	}
}

func TestFsWriteSuccessAndCreate(t *testing.T) {
	srv, root := newFsServer(t)
	info, err := os.Stat(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}

	res, body := doJSON(t, srv, http.MethodPut, fsPath(root, "a.txt", "/api/v1/fs/write"),
		map[string]any{"text": "changed\n", "ifMtime": float64(info.ModTime().UnixMilli())})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d（%v）", res.StatusCode, body)
	}
	raw, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || string(raw) != "changed\n" {
		t.Fatalf("内容未写入: %q", string(raw))
	}
	// root 是归一化后的形态（正斜杠），与 Node 的 normalizeWorkspacePath 一致
	if body["root"] != workspace.Normalize(root) {
		t.Fatalf("root 不符: %v", body["root"])
	}

	// 新文件允许不带 ifMtime（父目录越界校验仍然生效）
	res, _ = doJSON(t, srv, http.MethodPut, fsPath(root, "sub/new.txt", "/api/v1/fs/write"),
		map[string]any{"text": "new\n"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("新建期望 200，得到 %d", res.StatusCode)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "sub", "new.txt")); err != nil || string(raw) != "new\n" {
		t.Fatalf("新文件内容不符: %q", string(raw))
	}
}

func TestFsWriteRejectsOversize(t *testing.T) {
	srv, root := newFsServer(t)
	bomb := strings.Repeat("x", fsMaxWriteBytes+10)
	res, _ := doJSON(t, srv, http.MethodPut, fsPath(root, "a.txt", "/api/v1/fs/write"),
		map[string]any{"text": bomb})
	if res.StatusCode != http.StatusRequestEntityTooLarge && res.StatusCode != http.StatusBadRequest {
		t.Fatalf("超限期望 413/400，得到 %d", res.StatusCode)
	}
}

// baseURL 供 doJSON 拼绝对地址（do 只用 path，这里需要 body 版本）。
func (s *Server) baseURL() string {
	return "http://127.0.0.1:" + itoa(s.Port)
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 6)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
