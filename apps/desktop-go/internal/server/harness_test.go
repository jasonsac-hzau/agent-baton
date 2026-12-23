package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"baton/internal/workspace"
)

func TestHarnessSessionAPI(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	wsDir := filepath.Join(root, "ws")
	externalDir := filepath.Join(root, "external")
	for _, dir := range []string{wsDir, externalDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	srv := newTestServer(t, t.TempDir())

	// 外部工作区纳管（POST /workspaces）与 Baton Harness 工作区完全分离。
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/workspaces", map[string]any{"path": externalDir})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("纳管外部工作区失败：%d %#v", res.StatusCode, body)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions", "test-token")
	var listPayload HarnessSessionsPayload
	if err := json.NewDecoder(res.Body).Decode(&listPayload); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !listPayload.OK || len(listPayload.Groups) != 0 {
		t.Fatalf("外部工作区纳管不应出现在 Harness 工作区: %#v", listPayload)
	}

	// 直接登记任意本地文件夹为 Harness 工作区（不写外部注册表）。
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/workspaces", map[string]any{"path": wsDir})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("登记 Harness 工作区失败：%d %#v", res.StatusCode, body)
	}
	wantWs := workspace.Normalize(wsDir)
	if body["ok"] != true {
		t.Fatalf("Harness 工作区响应不符: %#v", body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("Harness 工作区列表不符: %#v", body)
	}
	if item, _ := items[0].(map[string]any); workspace.Key(item["path"].(string)) != workspace.Key(wantWs) {
		t.Fatalf("Harness 工作区路径不符: %#v", item)
	}
	// 外部注册表只应有 externalDir，不允许写入 Harness 选择目录。
	if raw, err := os.ReadFile(filepath.Join(home, ".baton", "workspaces.json")); err == nil {
		var external workspace.Registry
		if err := json.Unmarshal(raw, &external); err == nil {
			for _, record := range external.Items {
				if workspace.Key(record.Path) == workspace.Key(wsDir) {
					t.Fatalf("Harness 工作区不应写入外部注册表: %s", raw)
				}
			}
		}
	}

	// 原生文件夹选择器（桌面壳注入）返回路径；未注入时给出明确错误。
	pickDir := filepath.Join(root, "picked")
	if err := os.MkdirAll(pickDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv.WorkspacePicker = func() (string, error) { return pickDir, nil }
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/workspaces/pick", nil)
	if res.StatusCode != http.StatusOK || workspace.Key(body["path"].(string)) != workspace.Key(pickDir) {
		t.Fatalf("pick 响应不符: %d %#v", res.StatusCode, body)
	}
	srv.WorkspacePicker = func() (string, error) { return "", nil }
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/workspaces/pick", nil)
	if res.StatusCode != http.StatusOK || body["path"] != "" {
		t.Fatalf("取消选择应返回空路径: %d %#v", res.StatusCode, body)
	}
	srv.WorkspacePicker = nil
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/workspaces/pick", nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("无 picker 应 400，得到 %d", res.StatusCode)
	}

	// GET /harness/sessions：包含 Harness 独立注册表工作区组
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(&listPayload); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !listPayload.OK || len(listPayload.Groups) != 1 || workspace.Key(listPayload.Groups[0].Workspace) != workspace.Key(wantWs) {
		t.Fatalf("列表响应不符: %#v", listPayload)
	}
	if listPayload.Active == nil || *listPayload.Active == "" {
		t.Fatal("active 应为 Harness 工作区")
	}

	// POST /harness/sessions 新建（wsDir 未进入外部注册表也能直接建会话）
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions", map[string]any{"workspace": wsDir})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("新建会话失败：%d %#v", res.StatusCode, body)
	}
	sessionMap, _ := body["session"].(map[string]any)
	id, _ := sessionMap["id"].(string)
	if id == "" {
		t.Fatalf("新建响应缺少 session.id: %#v", body)
	}
	if sessionMap["title"] != "新会话" || sessionMap["workspace"] != wantWs {
		t.Fatalf("新建会话字段不符: %#v", sessionMap)
	}
	if messages, _ := sessionMap["messages"].([]any); len(messages) != 0 {
		t.Fatalf("新会话 messages 应为空数组: %#v", sessionMap["messages"])
	}

	// GET /harness/sessions/messages?id=
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/messages?id="+id, "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("读取会话失败：%d", res.StatusCode)
	}
	var detail HarnessSessionPayload
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if !detail.OK || detail.Session.ID != id || len(detail.Session.Messages) != 0 {
		t.Fatalf("会话详情不符: %#v", detail)
	}

	// POST /harness/sessions/messages 追加用户消息
	res, body = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/messages", map[string]any{
		"id": id, "text": "帮我看一下三个工具的当前状态",
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("追加消息失败：%d %#v", res.StatusCode, body)
	}
	sessionMap, _ = body["session"].(map[string]any)
	if sessionMap["title"] != "帮我看一下三个工具的当前状态" {
		t.Fatalf("标题未按首条消息更新: %#v", sessionMap["title"])
	}
	if sessionMap["messageCount"].(float64) != 1 {
		t.Fatalf("messageCount 应为 1: %#v", sessionMap["messageCount"])
	}
	messages, _ := sessionMap["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("应返回 1 条消息: %#v", sessionMap["messages"])
	}
	msg, _ := messages[0].(map[string]any)
	if msg["role"] != "user" || msg["text"] != "帮我看一下三个工具的当前状态" {
		t.Fatalf("消息字段不符: %#v", msg)
	}
	if tools, ok := msg["tools"].([]any); !ok || len(tools) != 0 {
		t.Fatalf("tools 应为空数组: %#v", msg["tools"])
	}

	// 列表里能看到新会话
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions", "test-token")
	if err := json.NewDecoder(res.Body).Decode(&listPayload); err != nil {
		t.Fatal(err)
	}
	if len(listPayload.Groups) != 1 || len(listPayload.Groups[0].Sessions) != 1 {
		t.Fatalf("列表应包含 1 个会话: %#v", listPayload.Groups)
	}
	if listPayload.Groups[0].Sessions[0].MessageCount != 1 {
		t.Fatalf("列表 messageCount 不符: %#v", listPayload.Groups[0].Sessions[0])
	}

	// 错误分支
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/messages?id=nope", "test-token")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("未知会话应 404，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions/messages?id=../evil", "test-token")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("非法 id 应 404，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/messages", map[string]any{"id": id, "text": "   "})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("空文本应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/messages", map[string]any{"id": "missing", "text": "hi"})
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在会话追加应 404，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions", map[string]any{"workspace": filepath.Join(root, "missing-dir")})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("不存在的目录应 400，得到 %d", res.StatusCode)
	}
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/workspaces", map[string]any{"path": filepath.Join(root, "missing-dir")})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("登记不存在目录应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodDelete, "/api/v1/harness/sessions", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("不支持的方法应 400，得到 %d", res.StatusCode)
	}
}
