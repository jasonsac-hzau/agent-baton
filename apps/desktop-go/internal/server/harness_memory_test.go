package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"baton/internal/agent/event"
	"baton/internal/agent/memory"
	"baton/internal/agent/provider"
)

func writeMemoryFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHarnessMemoryDreamAPI(t *testing.T) {
	srv, ws := setupConfigServer(t)
	userDir := filepath.Join(os.Getenv("HOME"), ".baton", "memory")
	writeMemoryFile(t, userDir, "pin-a.md", "---\nid: pin-a\nname: 中文回答\ndescription: 始终中文\ntype: user\npinned: true\nstatus: active\nupdatedAt: 2026-12-19T00:00:00Z\n---\n始终用中文回答\n")
	writeMemoryFile(t, userDir, "dup-a.md", "---\nid: dup-a\nname: 简洁A\ndescription: 重复条目\ntype: user\npinned: false\nstatus: active\nupdatedAt: 2026-12-21T00:00:00Z\n---\n回答保持简洁不要寒暄\n")
	writeMemoryFile(t, userDir, "dup-b.md", "---\nid: dup-b\nname: 简洁B\ndescription: 重复条目副本\ntype: user\npinned: false\nstatus: active\nupdatedAt: 2026-12-20T00:00:00Z\n---\n回答保持简洁不要寒暄。\n")

	// 非 POST 拒绝
	res := do(t, srv, http.MethodGet, "/api/v1/harness/memory/dream", "test-token")
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET dream 应 400，得到 %d", res.StatusCode)
	}

	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/memory/dream", map[string]any{"workspace": ws})
	if res.StatusCode != http.StatusOK || body["ok"] != true {
		t.Fatalf("dream 接口失败: %d %#v", res.StatusCode, body)
	}
	var payload struct {
		OK     bool               `json:"ok"`
		Report memory.DreamReport `json:"report"`
	}
	raw, _ := json.Marshal(body)
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Report.Before != 3 || payload.Report.After != 2 || len(payload.Report.ArchivedIDs) != 1 || !payload.Report.IndexRebuilt {
		t.Fatalf("dream 报告不符: %#v", payload.Report)
	}
	if payload.Report.ArchivedIDs[0] != "user:dup-b" {
		t.Fatalf("应保留 updatedAt 更新的 dup-a 并归档 dup-b: %v", payload.Report.ArchivedIDs)
	}
	entries, _ := memory.Load(ws)
	if len(entries) != 2 {
		t.Fatalf("dream 后应剩 2 条 active: %#v", entries)
	}
	if _, err := os.Stat(filepath.Join(userDir, "MEMORY.md")); err != nil {
		t.Fatalf("dream 应重建 MEMORY.md: %v", err)
	}
}

func TestHarnessMemorySaveToolThroughLoop(t *testing.T) {
	srv, ws := setupConfigServer(t)
	srv.Agent.Provider = provider.Responses(
		provider.Response{ToolCalls: []provider.ToolCall{{
			ID: "m1", Name: "memory_save",
			Arguments: `{"content":"回答保持简洁直接","name":"回答风格","type":"user","pinned":true}`,
		}}},
		provider.Response{Content: "已记住你的偏好"},
	)
	srv.Agent.Config.Model = "test-model"
	res, body := doJSON(t, srv, http.MethodPost, "/api/v1/harness/sessions/run", map[string]any{
		"workspace": ws, "text": "记住：回答保持简洁直接", "mode": "yolo",
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("run 失败: %d %#v", res.StatusCode, body)
	}
	sessionID, _ := body["sessionId"].(string)
	if err := srv.Agent.Wait(sessionID); err != nil {
		t.Fatalf("等待 turn 失败: %v", err)
	}
	srv.Agent.WaitBackground()
	entries, _ := memory.Load(ws)
	if len(entries) != 1 || entries[0].Body != "回答保持简洁直接" || !entries[0].Pinned || entries[0].Source != "tool" {
		t.Fatalf("memory_save 工具未正确保存: %#v", entries)
	}
	events, _ := srv.Agent.Store.Read(sessionID)
	savedViaEvent, toolOK := false, false
	for _, item := range events {
		if item.Type == event.MemorySaved && event.String(item.Data, "source") == "tool" {
			savedViaEvent = true
		}
		if item.Type == event.ToolResult && event.String(item.Data, "name") == "memory_save" && event.BoolDefault(item.Data, "ok", false) {
			toolOK = true
		}
	}
	if !savedViaEvent || !toolOK {
		t.Fatalf("应记录 memory.saved 与成功工具结果: savedEvent=%v toolOK=%v", savedViaEvent, toolOK)
	}
	// 规则提取也会看到同一句“记住...”提示，但应与工具保存内容去重（不重复生成第二条）
	entries, _ = memory.Load(ws)
	if len(entries) != 1 {
		t.Fatalf("提取与工具保存应去重: %#v", entries)
	}
}
