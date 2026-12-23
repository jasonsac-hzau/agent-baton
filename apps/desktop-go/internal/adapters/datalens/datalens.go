// Package datalens 读 CaDt-DataLens 的会话产物。
//
// 目录布局（源码 internal/sessionstore + internal/appdata）：
//
//	%APPDATA%\CandySweet\CaDt-DataLens\ai-sessions\
//	  ├─ <ws8>\              # 工作区分桶，桶内 ws.json 记录 {"workspace":"C:/…"}
//	  │   └─ session-xxxx\   # 每个会话一个目录
//	  │       ├─ meta.json
//	  │       └─ session.v1.jsonl
//	  └─ _unbound\           # 未绑定工作区的会话
//
// 正文只有三类记录：header / msg / truncate。truncate 只影响模型上下文重建，
// 面板是只读展示，忽略即可（代价是可能看到已被压缩掉的历史消息）。
package datalens

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"baton/internal/domain"
)

const (
	logName  = "session.v1.jsonl"
	metaName = "meta.json"
	wsName   = "ws.json"
)

// AppDataRoot 返回 %APPDATA%\CandySweet\CaDt-DataLens；APPDATA 缺失时退到
// ~/AppData/Roaming（非 Windows 环境或精简环境）。
func AppDataRoot() string {
	if appData := os.Getenv("APPDATA"); appData != "" {
		return filepath.Join(appData, "CandySweet", "CaDt-DataLens")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "AppData", "Roaming", "CandySweet", "CaDt-DataLens")
}

// SessionsRoot 返回 …\ai-sessions。
func SessionsRoot() string { return filepath.Join(AppDataRoot(), "ai-sessions") }

// Session 是一个会话。
type Session struct {
	LogPath   string
	MetaPath  string
	SessionID string
	Workspace string
	Title     string
	Size      int64
	MtimeMS   int64
}

func readJSONObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var parsed any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil
	}
	record, _ := parsed.(map[string]any)
	return record
}

func normalizePath(value string) string {
	absolute, err := filepath.Abs(value)
	if err != nil {
		absolute = value
	}
	return strings.ToLower(strings.ReplaceAll(absolute, "\\", "/"))
}

type bucket struct {
	dir       string
	workspace string
}

func listBuckets(root string) []bucket {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]bucket, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		workspace := ""
		if ws := readJSONObject(filepath.Join(dir, wsName)); ws != nil {
			if value, ok := ws["workspace"].(string); ok {
				workspace = value
			}
		}
		out = append(out, bucket{dir: dir, workspace: workspace})
	}
	return out
}

func sessionsInBucket(item bucket) []Session {
	entries, err := os.ReadDir(item.dir)
	if err != nil {
		return nil
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "session-") {
			continue
		}
		dir := filepath.Join(item.dir, entry.Name())
		logPath := filepath.Join(dir, logName)
		info, statErr := os.Stat(logPath)
		if statErr != nil {
			continue
		}
		metaPath := filepath.Join(dir, metaName)
		title := entry.Name()
		if meta := readJSONObject(metaPath); meta != nil {
			if value, ok := meta["title"].(string); ok && value != "" {
				title = value
			}
		}
		out = append(out, Session{
			LogPath:   logPath,
			MetaPath:  metaPath,
			SessionID: entry.Name(),
			Workspace: item.workspace,
			Title:     title,
			Size:      info.Size(),
			MtimeMS:   info.ModTime().UnixMilli(),
		})
	}
	return out
}

// FindLatest 取该项目最新会话。
//
// fallbackToAny=true 时，项目没有精确匹配就退到「所有桶里最新的一个」——
// 面板只看最近活动，不要求强绑定。
func FindLatest(projectRoot string, fallbackToAny bool) *Session {
	root := SessionsRoot()
	target := normalizePath(projectRoot)

	matched := make([]bucket, 0, 2)
	all := listBuckets(root)
	for _, item := range all {
		if item.workspace != "" && normalizePath(item.workspace) == target {
			matched = append(matched, item)
		}
	}
	pools := matched
	if len(pools) == 0 && fallbackToAny {
		pools = all
	}

	candidates := make([]Session, 0, 8)
	for _, item := range pools {
		candidates = append(candidates, sessionsInBucket(item)...)
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].MtimeMS > candidates[j].MtimeMS })
	best := candidates[0]
	return &best
}

// WorkspaceTrace 是工作区发现用的聚合结果。
type WorkspaceTrace struct {
	Workspace    string
	Sessions     int
	LastActiveMS int64
}

// ListSessions 列出某工作区下的全部会话，按 mtime 降序。
func ListSessions(root string) []Session {
	target := normalizePath(root)
	out := make([]Session, 0, 8)
	for _, item := range listBuckets(SessionsRoot()) {
		if item.workspace == "" || normalizePath(item.workspace) != target {
			continue
		}
		out = append(out, sessionsInBucket(item)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MtimeMS == out[j].MtimeMS {
			return out[i].SessionID > out[j].SessionID
		}
		return out[i].MtimeMS > out[j].MtimeMS
	})
	return out
}

// ListWorkspaces 列出所有带工作区的桶（供工作区发现）。
func ListWorkspaces() []WorkspaceTrace {
	all := listBuckets(SessionsRoot())
	out := make([]WorkspaceTrace, 0, len(all))
	for _, item := range all {
		if item.workspace == "" {
			continue
		}
		sessions := sessionsInBucket(item)
		lastActive := int64(0)
		for _, session := range sessions {
			if session.MtimeMS > lastActive {
				lastActive = session.MtimeMS
			}
		}
		out = append(out, WorkspaceTrace{Workspace: item.workspace, Sessions: len(sessions), LastActiveMS: lastActive})
	}
	return out
}

// ---------------------------------------------------------------------------
// 解析
// ---------------------------------------------------------------------------

// State 是可增量累积的解析结果。
type State struct {
	Events     []domain.Event
	TotalLines int
	FailedJSON int
	Dropped    int
	ByKind     map[string]int
	DropReason map[string]int

	offset int64
}

func newState() *State {
	return &State{ByKind: map[string]int{}, DropReason: map[string]int{}}
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*State{}
)

const maxCached = 4

// Parse 按字节游标增量解析。
func Parse(session Session, agent string) (*State, int64, error) {
	cacheMu.Lock()
	state := cache[session.LogPath]
	if state != nil && session.Size < state.offset {
		state = nil
	}
	cacheMu.Unlock()

	if state == nil {
		state = newState()
	}

	parsedBytes := int64(0)
	if session.Size > state.offset {
		file, err := os.Open(session.LogPath)
		if err != nil {
			return state, 0, err
		}
		buf := make([]byte, session.Size-state.offset)
		read, readErr := file.ReadAt(buf, state.offset)
		_ = file.Close()
		if readErr != nil && read == 0 {
			return state, 0, readErr
		}
		chunk := string(buf[:read])
		lastNewline := strings.LastIndexByte(chunk, '\n')
		if lastNewline >= 0 {
			complete := chunk[:lastNewline]
			for _, line := range strings.Split(complete, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				state.TotalLines++
				var raw any
				if jsonErr := json.Unmarshal([]byte(line), &raw); jsonErr != nil {
					state.FailedJSON++
					state.DropReason["invalid-json"]++
					continue
				}
				outcome := MapRecord(raw, recordContext{Agent: agent, Session: session.SessionID, Seq: state.TotalLines})
				if outcome.Event != nil {
					state.Events = append(state.Events, *outcome.Event)
					state.ByKind[string(outcome.Event.Kind)]++
					continue
				}
				state.Dropped++
				state.DropReason[outcome.Reason]++
			}
			parsedBytes = int64(len(complete)) + 1
			state.offset += parsedBytes
		}
	}

	cacheMu.Lock()
	cache[session.LogPath] = state
	for len(cache) > maxCached {
		for key := range cache {
			if key != session.LogPath {
				delete(cache, key)
				break
			}
		}
	}
	cacheMu.Unlock()

	return state, parsedBytes, nil
}

// ResetCache 清空缓存（测试用）。
func ResetCache() {
	cacheMu.Lock()
	cache = map[string]*State{}
	cacheMu.Unlock()
}

// Finalize 排序并截断尾部 N 条。
func Finalize(state *State, limit int) []domain.Event {
	sorted := make([]domain.Event, len(state.Events))
	copy(sorted, state.Events)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].TS == sorted[j].TS {
			return sorted[i].Seq < sorted[j].Seq
		}
		return sorted[i].TS < sorted[j].TS
	})
	if limit > 0 && len(sorted) > limit {
		sorted = sorted[len(sorted)-limit:]
	}
	return sorted
}

// ---------------------------------------------------------------------------
// 映射
// ---------------------------------------------------------------------------

type recordContext struct {
	Agent   string
	Session string
	Seq     int
}

// Outcome 是「一条记录 → 一个事件，或一个丢弃原因」。
type Outcome struct {
	Event  *domain.Event
	Reason string
}

func dropped(reason string) Outcome { return Outcome{Reason: reason} }

var toolKinds = map[string]domain.Kind{
	"run_command":        domain.KindCmd,
	"background_command": domain.KindCmd,
	"browser_navigate":   domain.KindCmd,
	"browser_click":      domain.KindCmd,
	"browser_wait":       domain.KindCmd,
	"edit_file":          domain.KindMod,
	"write_file":         domain.KindMod,
	"apply_patch":        domain.KindMod,
	"read_file":          domain.KindRead,
	"list_dir":           domain.KindRead,
	"glob":               domain.KindRead,
	"search_text":        domain.KindRead,
	"browser_screenshot": domain.KindRead,
	"browser_evaluate":   domain.KindRead,
}

var skipTools = map[string]bool{
	"ask_user": true, "app_control": true, "start_timer": true, "skill_use": true, "todo_write": true,
}

var wrappers = map[string]bool{"cd": true, "set": true, "export": true, "echo": true}

func clip(value string, max int) string {
	flat := strings.Join(strings.Fields(value), " ")
	runes := []rune(flat)
	if len(runes) > max {
		runes = runes[:max]
	}
	return string(runes)
}

func primaryCommand(command string) string {
	firstLine := command
	if index := strings.IndexByte(command, '\n'); index >= 0 {
		firstLine = command[:index]
	}
	for _, segment := range regexp.MustCompile(`&&|\|\||;`).Split(firstLine, -1) {
		trimmed := strings.TrimSpace(segment)
		trimmed = regexp.MustCompile(`^\$?[A-Za-z_][A-Za-z0-9_]*\s*=\s*`).ReplaceAllString(trimmed, "")
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		word := fields[0]
		if strings.HasPrefix(word, `"`) || strings.HasPrefix(word, "'") || strings.Contains(word, "=") {
			continue
		}
		if wrappers[strings.ToLower(word)] {
			continue
		}
		return clip(word, 24)
	}
	return clip(firstLine, 24)
}

func makeEvent(ctx recordContext, kind domain.Kind, ts int64, target, summary string) *domain.Event {
	return &domain.Event{
		Seq: ctx.Seq, TS: domain.ISOFromMS(ts), Kind: kind, Target: target,
		Summary: clip(summary, domain.MaxSummaryLength), Ref: "",
		Agent: ctx.Agent, Session: ctx.Session,
	}
}

func mapToolMessage(message map[string]any, ctx recordContext, ts int64) Outcome {
	name, _ := message["name"].(string)
	if name == "" {
		return dropped("tool-without-name")
	}
	if skipTools[name] {
		return dropped("skip-tool:" + name)
	}
	kind, known := toolKinds[name]
	if !known {
		return dropped("unmapped-tool:" + name)
	}

	args, _ := message["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	status, _ := message["status"].(string)

	if kind == domain.KindCmd {
		command, _ := args["command"].(string)
		target := name
		if command != "" {
			target = primaryCommand(command)
		}
		return Outcome{Event: makeEvent(ctx, domain.KindCmd, ts, target, status)}
	}

	path, _ := args["path"].(string)
	query, _ := args["query"].(string)
	target := name
	if path != "" {
		target = clip(path, 48)
	} else if query != "" {
		target = clip(query, 24)
	}
	return Outcome{Event: makeEvent(ctx, kind, ts, target, status)}
}

// MapRecord 是单条记录的映射入口。
func MapRecord(raw any, ctx recordContext) Outcome {
	record, ok := raw.(map[string]any)
	if !ok {
		return dropped("not-object")
	}
	recordType, _ := record["t"].(string)

	switch recordType {
	case "header", "truncate", "turn", "tool", "approval", "meta":
		// 结构性记录：正文内容已包含在 msg 里，单独映射会与 msg 重复计数
		return dropped("structural:" + recordType)
	case "msg":
	default:
		return dropped("unmapped-type:" + recordType)
	}

	message, _ := record["m"].(map[string]any)
	if message == nil {
		message = map[string]any{}
	}
	role, _ := message["role"].(string)
	ts := int64(0)
	if value, isNumber := message["ts"].(float64); isNumber {
		ts = int64(value)
	}
	content, _ := message["content"].(string)

	switch role {
	case "user":
		if strings.TrimSpace(content) == "" {
			return dropped("empty-user-message")
		}
		return Outcome{Event: makeEvent(ctx, domain.KindAsk, ts, "", content)}
	case "assistant":
		if strings.TrimSpace(content) == "" {
			return dropped("empty-assistant-message")
		}
		firstLine := content
		if index := strings.IndexByte(content, '\n'); index >= 0 {
			firstLine = content[:index]
		}
		event := makeEvent(ctx, domain.KindReply, ts, "", firstLine)
		event.Content = content
		return Outcome{Event: event}
	case "tool":
		return mapToolMessage(message, ctx, ts)
	default:
		return dropped("unknown-role:" + role)
	}
}
