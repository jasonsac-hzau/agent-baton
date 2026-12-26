// Package event 定义 Harness 会话的 append-only 事件日志（ADR-035）。
//
// 事件日志是唯一事实来源：UI 消息、token 统计、压缩 epoch、审批审计都由事件派生。
// 每行一个 JSON 对象，存放在 ~/.baton/harness/sessions/<id>.events.jsonl。
package event

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Version 是当前事件 schema 版本。
const Version = 1

// Type 是事件类型。
type Type string

const (
	SessionStarted Type = "session.started"

	TurnStarted   Type = "turn.started"
	TurnCompleted Type = "turn.completed"
	TurnAborted   Type = "turn.aborted"
	TurnFailed    Type = "turn.failed"

	UserMessage   Type = "user.message"
	InputQueued   Type = "input.queued"
	InputConsumed Type = "input.consumed"

	ModelRequest        Type = "model.request"
	ModelReasoningDelta Type = "model.reasoning.delta"
	ModelDelta          Type = "model.delta"
	ModelResponse       Type = "model.response"

	ToolCall             Type = "tool.call"
	ToolResult           Type = "tool.result"
	ToolApprovalRequest  Type = "tool.approval_requested"
	ToolApprovalResolved Type = "tool.approval_resolved"
	PolicyDecision       Type = "policy.decision"

	ContextCompactionStart Type = "context.compaction_start"
	ContextSummary         Type = "context.summary"
	ContextCompactionEnd   Type = "context.compaction_end"
	ContextReset           Type = "context.reset"
	ContextMicrocompact    Type = "context.microcompact"
	ContextPruned          Type = "context.pruned"
	ContextTrim            Type = "context.trim"

	TodoUpdated Type = "todo.updated"
	AskUser     Type = "ask_user.requested"

	SubagentStarted   Type = "subagent.started"
	SubagentCompleted Type = "subagent.completed"

	MemorySaved   Type = "memory.saved"
	MemoryDreamed Type = "memory.dreamed"

	MetricsCheckpoint Type = "metrics.checkpoint"
	Warning           Type = "warning"
	Error             Type = "error"
)

var validTypes = map[Type]bool{
	SessionStarted: true, TurnStarted: true, TurnCompleted: true, TurnAborted: true, TurnFailed: true,
	UserMessage: true, InputQueued: true, InputConsumed: true,
	ModelRequest: true, ModelReasoningDelta: true, ModelDelta: true, ModelResponse: true,
	ToolCall: true, ToolResult: true, ToolApprovalRequest: true, ToolApprovalResolved: true, PolicyDecision: true,
	ContextCompactionStart: true, ContextSummary: true, ContextCompactionEnd: true,
	ContextReset: true, ContextMicrocompact: true, ContextPruned: true, ContextTrim: true,
	TodoUpdated: true, AskUser: true, SubagentStarted: true, SubagentCompleted: true,
	MemorySaved: true, MemoryDreamed: true,
	MetricsCheckpoint: true, Warning: true, Error: true,
}

// IsValidType 判断事件类型是否属于 schema。
func IsValidType(t Type) bool { return validTypes[t] }

// Event 是日志里的单条事件。
type Event struct {
	V      int            `json:"v"`
	Seq    int64          `json:"seq"`
	TS     string         `json:"ts"`
	Type   Type           `json:"type"`
	TurnID string         `json:"turnId,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
}

const isoFormat = "2006-01-02T15:04:05.000Z"

// NowISO 返回 UTC 毫秒时间戳字符串（与现有 API 一致）。
func NowISO() string { return time.Now().UTC().Format(isoFormat) }

// Validate 检查事件是否符合 schema（seq > 0、ts 非空、类型合法）。
func (e Event) Validate() error {
	if e.V != Version {
		return fmt.Errorf("unsupported event version %d", e.V)
	}
	if e.Seq <= 0 {
		return errors.New("event seq must be > 0")
	}
	if strings.TrimSpace(e.TS) == "" {
		return errors.New("event ts must not be empty")
	}
	if !IsValidType(e.Type) {
		return fmt.Errorf("unknown event type %q", e.Type)
	}
	return nil
}

// New 构造一条已通过校验的事件。
func New(seq int64, turnID string, t Type, data map[string]any) Event {
	if data == nil {
		data = map[string]any{}
	}
	return Event{V: Version, Seq: seq, TS: NowISO(), Type: t, TurnID: turnID, Data: data}
}

// Data 取值辅助；缺失或类型不符返回零值。

func String(data map[string]any, key string) string {
	if data == nil {
		return ""
	}
	if value, ok := data[key].(string); ok {
		return value
	}
	return ""
}

func Int64(data map[string]any, key string) int64 {
	if data == nil {
		return 0
	}
	switch value := data[key].(type) {
	case float64:
		return int64(value)
	case int:
		return int64(value)
	case int64:
		return value
	case json.Number:
		parsed, _ := value.Int64()
		return parsed
	}
	return 0
}

func Float64(data map[string]any, key string) float64 {
	if data == nil {
		return 0
	}
	switch value := data[key].(type) {
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	}
	return 0
}

func Bool(data map[string]any, key string) bool {
	if data == nil {
		return false
	}
	value, _ := data[key].(bool)
	return value
}

func Strings(data map[string]any, key string) []string {
	if data == nil {
		return nil
	}
	raw, ok := data[key].([]any)
	if !ok {
		if typed, ok := data[key].([]string); ok {
			return append([]string(nil), typed...)
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Map 返回嵌套对象（data[key] 为 map[string]any）。
func Map(data map[string]any, key string) map[string]any {
	if data == nil {
		return nil
	}
	value, _ := data[key].(map[string]any)
	return value
}

// ---------------------------------------------------------------------------
// 日志存储
// ---------------------------------------------------------------------------

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// ErrInvalidSessionID 表示会话 id 不合法（路径穿越等）。
var ErrInvalidSessionID = errors.New("invalid session id")

// Store 管理某个目录下所有会话的事件日志。
type Store struct {
	dir   string
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewStore 创建事件存储；dir 通常是 harness.SessionsDir()。
func NewStore(dir string) *Store {
	return &Store{dir: dir, locks: make(map[string]*sync.Mutex)}
}

// Dir 返回事件存储目录。
func (s *Store) Dir() string { return s.dir }

func (s *Store) lockFor(sessionID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock := s.locks[sessionID]
	if lock == nil {
		lock = &sync.Mutex{}
		s.locks[sessionID] = lock
	}
	return lock
}

// Path 返回会话事件文件路径。
func (s *Store) Path(sessionID string) (string, error) {
	if !idPattern.MatchString(sessionID) {
		return "", ErrInvalidSessionID
	}
	if s.dir == "" {
		return "", errors.New("event store dir is empty")
	}
	return filepath.Join(s.dir, sessionID+".events.jsonl"), nil
}

// Read 读取会话的全部事件；文件不存在返回空切片。
// 若文件末尾存在崩溃留下的半行（无换行且不是合法 JSON），忽略该半行。
func (s *Store) Read(sessionID string) ([]Event, error) {
	path, err := s.Path(sessionID)
	if err != nil {
		return nil, err
	}
	lock := s.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()
	return readFile(path)
}

func readFile(path string) ([]Event, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Event{}, nil
		}
		return nil, err
	}
	lines := strings.Split(string(raw), "\n")
	events := make([]Event, 0, len(lines))
	for index, text := range lines {
		line := strings.TrimSpace(text)
		if line == "" {
			continue
		}
		last := index == len(lines)-1
		var item Event
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			// 最后一行可能是进程崩溃留下的半行（没有换行结尾）；其它位置损坏直接报错。
			if last && !strings.HasSuffix(string(raw), "\n") {
				break
			}
			return nil, fmt.Errorf("events line %d: %w", index+1, err)
		}
		if err := item.Validate(); err != nil {
			return nil, fmt.Errorf("events line %d: %w", index+1, err)
		}
		events = append(events, item)
	}
	return events, nil
}

// Append 追加一条事件并分配递增 seq；返回写入后的事件。
func (s *Store) Append(sessionID, turnID string, t Type, data map[string]any) (Event, error) {
	path, err := s.Path(sessionID)
	if err != nil {
		return Event{}, err
	}
	lock := s.lockFor(sessionID)
	lock.Lock()
	defer lock.Unlock()

	existing, err := readFile(path)
	if err != nil {
		return Event{}, err
	}
	var lastSeq int64
	if len(existing) > 0 {
		lastSeq = existing[len(existing)-1].Seq
	}
	item := New(lastSeq+1, turnID, t, data)
	if err := item.Validate(); err != nil {
		return Event{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return Event{}, err
	}
	body, err := json.Marshal(item)
	if err != nil {
		return Event{}, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return Event{}, err
	}
	if _, err := file.Write(append(body, '\n')); err != nil {
		_ = file.Close()
		return Event{}, err
	}
	if err := file.Close(); err != nil {
		return Event{}, err
	}
	return item, nil
}

// LastSeq 返回当前最大 seq（没有事件时为 0）。
func (s *Store) LastSeq(sessionID string) (int64, error) {
	events, err := s.Read(sessionID)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	return events[len(events)-1].Seq, nil
}

// Usage 是从事件日志派生的用量统计。
type Usage struct {
	Requests          int `json:"requests"`
	InputTokens       int `json:"inputTokens"`
	CachedInputTokens int `json:"cachedInputTokens"`
	OutputTokens      int `json:"outputTokens"`
	TotalTokens       int `json:"totalTokens"`
	Compactions       int `json:"compactions"`
	CompactionSaved   int `json:"compactionSavedTokens"`
	ToolCalls         int `json:"toolCalls"`
	ToolFailures      int `json:"toolFailures"`
	TurnCount         int `json:"turns"`
}

// SumUsage 汇总 model.response / context.summary / tool.result 事件。
func SumUsage(events []Event) Usage {
	var usage Usage
	for _, item := range events {
		switch item.Type {
		case TurnStarted:
			usage.TurnCount++
		case ModelResponse:
			usage.Requests++
			if raw := Map(item.Data, "usage"); raw != nil {
				usage.InputTokens += int(Int64(raw, "inputTokens"))
				usage.CachedInputTokens += int(Int64(raw, "cachedInputTokens"))
				usage.OutputTokens += int(Int64(raw, "outputTokens"))
				usage.TotalTokens += int(Int64(raw, "totalTokens"))
			}
		case ContextSummary:
			usage.Compactions++
			usage.CompactionSaved += int(Int64(item.Data, "savedTokens"))
		case ToolCall:
			usage.ToolCalls++
		case ToolResult:
			if Int64(item.Data, "exitCode") != 0 || !BoolDefault(item.Data, "ok", true) {
				usage.ToolFailures++
			}
		}
	}
	return usage
}

// BoolDefault 取布尔值，缺失时返回 fallback。
func BoolDefault(data map[string]any, key string, fallback bool) bool {
	if data == nil {
		return fallback
	}
	if value, ok := data[key].(bool); ok {
		return value
	}
	return fallback
}
