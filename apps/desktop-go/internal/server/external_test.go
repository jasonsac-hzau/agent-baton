package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"baton/internal/adapters/datalens"
	"baton/internal/adapters/dsh"
	"baton/internal/adapters/workbuddy"
	"baton/internal/wire"
	"baton/internal/workspace"
)

func TestExternalWorkspacesAPI(t *testing.T) {
	root := t.TempDir()
	ws := buildFixture(t, root)
	workbuddy.ResetCache()
	dsh.ResetCache()
	datalens.ResetCache()
	resetExternalCache()
	workspace.InvalidateDiscovery()
	wire.Register()

	srv, err := Start(Options{Port: 0, Token: "test-token", Root: ws, UIDir: t.TempDir()})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	if res, _ := doJSON(t, srv, http.MethodPost, "/api/v1/workspaces", map[string]any{"path": ws}); res.StatusCode != http.StatusOK {
		t.Fatalf("纳管工作区失败：%d", res.StatusCode)
	}

	wantTitle := map[string]string{
		"workbuddy": "把服务拉起来，前后端同源",
		"datalens":  "报表生成",
	}
	for _, agent := range []string{"workbuddy", "dsh", "datalens"} {
		res := do(t, srv, http.MethodGet, "/api/v1/external/workspaces?harness="+agent, "test-token")
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s 期望 200，得到 %d", agent, res.StatusCode)
		}
		var payload ExternalWorkspacesPayload
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
			t.Fatalf("%s 解析失败: %v", agent, err)
		}
		if !payload.OK || payload.Harness != agent {
			t.Fatalf("%s 响应头不符: %#v", agent, payload)
		}
		if len(payload.Groups) != 1 {
			t.Fatalf("%s 应有 1 个工作区，得到 %#v", agent, payload.Groups)
		}
		group := payload.Groups[0]
		if workspace.Key(group.Workspace) != workspace.Key(ws) {
			t.Fatalf("%s 工作区不符: %s != %s", agent, group.Workspace, ws)
		}
		if !group.Registered || !group.Active {
			t.Fatalf("%s 标记不符: registered=%v active=%v", agent, group.Registered, group.Active)
		}
		if len(group.Sessions) == 0 {
			t.Fatalf("%s 应至少有一个会话", agent)
		}
		session := group.Sessions[0]
		if session.ID == "" || session.Title == "" || session.UpdatedAt == "" {
			t.Fatalf("%s 会话摘要字段缺失: %#v", agent, session)
		}
		if expected, ok := wantTitle[agent]; ok && session.Title != expected {
			t.Fatalf("%s 标题不符: 期望 %q 得到 %q", agent, expected, session.Title)
		}
	}

	// workspace 过滤
	res := do(t, srv, http.MethodGet, "/api/v1/external/workspaces?harness=workbuddy&workspace="+url.QueryEscape(ws), "test-token")
	var filtered ExternalWorkspacesPayload
	if err := json.NewDecoder(res.Body).Decode(&filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Groups) != 1 {
		t.Fatalf("按工作区过滤应返回 1 组，得到 %d", len(filtered.Groups))
	}
	res = do(t, srv, http.MethodGet, "/api/v1/external/workspaces?harness=workbuddy&workspace="+url.QueryEscape(root+"/other"), "test-token")
	var other ExternalWorkspacesPayload
	if err := json.NewDecoder(res.Body).Decode(&other); err != nil {
		t.Fatal(err)
	}
	if len(other.Groups) != 0 {
		t.Fatalf("不存在的工作区应返回空分组，得到 %#v", other.Groups)
	}

	// 非法 harness / 方法
	res = do(t, srv, http.MethodGet, "/api/v1/external/workspaces?harness=nope", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 harness 应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodGet, "/api/v1/external/workspaces", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺少 harness 应 400，得到 %d", res.StatusCode)
	}
	res = do(t, srv, http.MethodPost, "/api/v1/external/workspaces?harness=dsh", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST 应 400，得到 %d", res.StatusCode)
	}
}
