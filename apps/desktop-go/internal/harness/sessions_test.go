package harness

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestCreateListAndAppend(t *testing.T) {
	home := isolateHome(t)

	first, err := Create("C:/ws/a")
	if err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	if !strings.HasPrefix(first.ID, "hs-") {
		t.Fatalf("id 前缀不符: %s", first.ID)
	}
	if first.Title != "新会话" || first.Preview != "暂无消息" || len(first.Messages) != 0 {
		t.Fatalf("新会话默认值不符: %#v", first)
	}
	if first.Messages == nil {
		t.Fatal("messages 必须是空数组而不是 nil")
	}

	second, err := Create("C:/ws/b")
	if err != nil {
		t.Fatalf("创建第二个会话失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".baton", "harness", "sessions", first.ID+".json")); err != nil {
		t.Fatalf("会话文件应落在 ~/.baton/harness/sessions/: %v", err)
	}

	updated, message, err := AppendUserMessage(first.ID, "帮我看一下 workbuddy 的会话")
	if err != nil {
		t.Fatalf("追加消息失败: %v", err)
	}
	if message.Role != "user" || message.Agent != "user" || message.Text != "帮我看一下 workbuddy 的会话" {
		t.Fatalf("消息字段不符: %#v", message)
	}
	if message.Tools == nil {
		t.Fatal("tools 必须是空数组而不是 nil")
	}
	if updated.Title != "帮我看一下 workbuddy 的会话" {
		t.Fatalf("首条消息应更新标题，得到 %q", updated.Title)
	}
	if !strings.HasPrefix(updated.Preview, "你：") {
		t.Fatalf("preview 前缀不符: %q", updated.Preview)
	}
	if updated.UpdatedAt == "" || updated.CreatedAt == "" {
		t.Fatal("时间戳不能为空")
	}
	if len(updated.Messages) != 1 {
		t.Fatalf("应有 1 条消息，得到 %d", len(updated.Messages))
	}

	loaded, err := Load(first.ID)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if len(loaded.Messages) != 1 || loaded.Title != updated.Title {
		t.Fatalf("持久化内容不符: %#v", loaded)
	}

	all, err := List()
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("应有 2 个会话，得到 %d", len(all))
	}
	found := map[string]bool{}
	for _, session := range all {
		found[session.ID] = true
	}
	if !found[first.ID] || !found[second.ID] {
		t.Fatalf("列表缺少会话: %#v", found)
	}
}

func TestSecondMessageKeepsTitle(t *testing.T) {
	isolateHome(t)
	session, err := Create("C:/ws/a")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AppendUserMessage(session.ID, "第一条问题"); err != nil {
		t.Fatal(err)
	}
	next, _, err := AppendUserMessage(session.ID, "第二条问题")
	if err != nil {
		t.Fatal(err)
	}
	if next.Title != "第一条问题" {
		t.Fatalf("标题应由首条消息决定，得到 %q", next.Title)
	}
	if len(next.Messages) != 2 {
		t.Fatalf("应有 2 条消息，得到 %d", len(next.Messages))
	}
	if !strings.Contains(next.Preview, "第二条问题") {
		t.Fatalf("preview 应反映最新消息: %q", next.Preview)
	}
}

func TestLongTitleTruncated(t *testing.T) {
	isolateHome(t)
	session, err := Create("C:/ws/a")
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("长", 60)
	next, _, err := AppendUserMessage(session.ID, long)
	if err != nil {
		t.Fatal(err)
	}
	runes := []rune(next.Title)
	if len(runes) > 25 || !strings.HasSuffix(next.Title, "…") {
		t.Fatalf("标题应截断到 24 字符 + 省略号，得到 %q", next.Title)
	}
}

func TestNotFoundAndInvalidID(t *testing.T) {
	isolateHome(t)
	if _, err := Load("missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在应返回 ErrNotFound，得到 %v", err)
	}
	if _, err := Load("../evil"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("路径穿越 id 应返回 ErrNotFound，得到 %v", err)
	}
	if _, err := Load(strings.Repeat("a", 81)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("超长 id 应返回 ErrNotFound，得到 %v", err)
	}
	if _, _, err := AppendUserMessage("missing-id", "hi"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("追加到不存在会话应返回 ErrNotFound，得到 %v", err)
	}
}
