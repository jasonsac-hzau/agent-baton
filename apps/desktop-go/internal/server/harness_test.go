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
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, t.TempDir())

	// 先纳管工作区（POST /workspaces 会把 active 指向它）
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/workspaces", map[string]any{"path": wsDir})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("纳管工作区失败：%d", res.StatusCode)
	}

	// GET /harness/sessions：包含注册表工作区组
	res = do(t, srv, http.MethodGet, "/api/v1/harness/sessions", "test-token")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，得到 %d", res.StatusCode)
	}
	var listPayload HarnessSessionsPayload
	if err := json.NewDecoder(res.Body).Decode(&listPayload); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	wantWs := workspace.Normalize(wsDir)
	if !listPayload.OK || len(listPayload.Groups) != 1 || workspace.Key(listPayload.Groups[0].Workspace) != workspace.Key(wantWs) {
		t.Fatalf("列表响应不符: %#v", listPayload)
	}
	if listPayload.Active == nil || *listPayload.Active == "" {
		t.Fatal("active 应为新纳管的工作区")
	}

	// POST /harness/sessions 新建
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
	res, _ = doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions", map[string]any{"workspace": filepath.Join(root, "unregistered")})
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("未纳管工作区应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodDelete, "/api/v1/harness/sessions", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("不支持的方法应 400，得到 %d", res.StatusCode)
	}
}
