// Package harness 是本软件 Harness 会话的本地持久化（ADR-033）。
//
// 存储布局：~/.baton/harness/sessions/<sessionId>.json，每会话一个文件，
// 临时文件 + rename 原子写。会话按 workspace 归类，消息只记录用户输入
// （发送仍走剪贴板，不调用模型）；后续接入模型执行时可在同一消息结构上追加。
package harness

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ErrNotFound 表示会话不存在或 id 非法（对上层统一按 404 处理）。
var ErrNotFound = errors.New("harness session not found")

// ToolEntry 与前端 Message.tools 对齐（当前只落库用户消息，保留结构供后续扩展）。
type ToolEntry struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Summary string `json:"summary"`
	Failed  bool   `json:"failed"`
}

// Message 是会话里的一条消息，字段与 /messages 的 ChatMessage 一致。
type Message struct {
	ID           string      `json:"id"`
	Role         string      `json:"role"`
	Agent        string      `json:"agent"`
	TS           string      `json:"ts"`
	Text         string      `json:"text"`
	Reasoning    string      `json:"reasoning,omitempty"`
	Intermediate bool        `json:"intermediate,omitempty"`
	Tools        []ToolEntry `json:"tools"`
}

// Session 是一个本软件 Harness 会话。
type Session struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	Title     string    `json:"title"`
	CreatedAt string    `json:"createdAt"`
	UpdatedAt string    `json:"updatedAt"`
	Preview   string    `json:"preview"`
	Messages  []Message `json:"messages"`
}

const (
	isoFormat            = "2006-01-02T15:04:05.000Z"
	maxSessionsFileBytes = 8 * 1024 * 1024 // 单会话文件上限，防止误读入超大文件
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

var writeMu sync.Mutex

func nowISO() string { return time.Now().UTC().Format(isoFormat) }

// SessionsDir 返回会话存储目录（~/.baton/harness/sessions）。
func SessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".baton", "harness", "sessions")
}

func sessionPath(id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", ErrNotFound
	}
	dir := SessionsDir()
	if dir == "" {
		return "", errors.New("无法定位用户目录")
	}
	return filepath.Join(dir, id+".json"), nil
}

func newID(prefix string) string {
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand 失败极罕见；退回时间戳保证仍唯一
		return prefix + "-" + time.Now().UTC().Format("20060102150405.000")
	}
	return prefix + "-" + time.Now().UTC().Format("20060102150405") + "-" + hex.EncodeToString(buf)
}

func normalizeSession(session *Session) {
	if session.Messages == nil {
		session.Messages = []Message{}
	}
	for index := range session.Messages {
		if session.Messages[index].Tools == nil {
			session.Messages[index].Tools = []ToolEntry{}
		}
	}
}

func collapse(text string) string {
	fields := strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) })
	return strings.Join(fields, " ")
}

func truncateRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

func titleFrom(text string) string {
	title := truncateRunes(collapse(text), 24)
	if title == "" {
		return "新会话"
	}
	return title
}

func previewFrom(text string) string {
	return "你：" + truncateRunes(collapse(text), 32)
}

// Load 读取单个会话；不存在或 id 非法都返回 ErrNotFound。
func Load(id string) (*Session, error) {
	path, err := sessionPath(id)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, ErrNotFound
		}
		return nil, ErrNotFound
	}
	if info.Size() > maxSessionsFileBytes {
		return nil, errors.New("会话文件过大")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var session Session
	if err := json.Unmarshal(raw, &session); err != nil {
		return nil, err
	}
	normalizeSession(&session)
	return &session, nil
}

// Save 原子写会话文件（同目录临时文件 + rename）。
func Save(session *Session) error {
	if session.ID == "" || !idPattern.MatchString(session.ID) {
		return errors.New("会话 id 非法")
	}
	path, err := sessionPath(session.ID)
	if err != nil {
		return err
	}
	normalizeSession(session)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(body); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// List 列出全部会话，按 updatedAt 倒序（同时间按 id 倒序稳定）。
func List() ([]Session, error) {
	dir := SessionsDir()
	if dir == "" {
		return []Session{}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Session{}, nil
		}
		return nil, err
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		session, loadErr := Load(id)
		if loadErr != nil {
			continue // 损坏/非法文件跳过，不阻断列表
		}
		out = append(out, *session)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedAt == out[j].UpdatedAt {
			return out[i].ID > out[j].ID
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// Create 新建一个空会话，默认标题「新会话」。
func Create(workspace string) (*Session, error) {
	writeMu.Lock()
	defer writeMu.Unlock()
	stamp := nowISO()
	session := &Session{
		ID:        newID("hs"),
		Workspace: workspace,
		Title:     "新会话",
		CreatedAt: stamp,
		UpdatedAt: stamp,
		Preview:   "暂无消息",
		Messages:  []Message{},
	}
	if err := Save(session); err != nil {
		return nil, err
	}
	return session, nil
}

// AppendUserMessage 追加一条用户消息并更新标题/预览/更新时间。
// 只落库，不调用模型、不生成回复。
func AppendUserMessage(id, text string) (*Session, *Message, error) {
	writeMu.Lock()
	defer writeMu.Unlock()
	session, err := Load(id)
	if err != nil {
		return nil, nil, err
	}
	stamp := nowISO()
	message := Message{
		ID:    newID("m"),
		Role:  "user",
		Agent: "user",
		TS:    stamp,
		Text:  text,
		Tools: []ToolEntry{},
	}
	session.Messages = append(session.Messages, message)
	if session.Title == "" || session.Title == "新会话" {
		session.Title = titleFrom(text)
	}
	session.Preview = previewFrom(text)
	session.UpdatedAt = stamp
	if err := Save(session); err != nil {
		return nil, nil, err
	}
	return session, &message, nil
}
