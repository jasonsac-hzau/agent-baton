// Package dsh 读 dsh 的会话产物（~/.dsh/sessions/<enc>/<session>/session.v4.jsonl.zstd）。
//
// 最麻烦的一处：文件是**多帧拼接**的 zstd，每次追加新增一帧。一次性解压只拿到第一帧
// （实测 9.8MB 文件只解出 1 行），所以必须按 magic 拆帧逐帧解。
//
// 与 Node 版的关键差异：`zstdDecompressSync` 遇到截断帧**不报错、返回 0 字节**，
// 而 Go 的 DecodeAll 会返回 error。两种信号都必须当作「这帧还没写完」，
// 否则游标会越过它，那一批事件永久丢失。
package dsh

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"baton/internal/domain"
)

// SessionFileName 是每个会话目录里的文件名。
const SessionFileName = "session.v4.jsonl.zstd"

var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// EncodeProjectPath 是 dsh 的目录编码：盘符与分隔符压平、空格转 ~0020、两侧加 `--`。
//
//	C:\sac\sac-sheep → --C-sac-sac-sheep--
func EncodeProjectPath(root string) string {
	absolute, err := filepath.Abs(root)
	if err != nil {
		absolute = root
	}
	posix := strings.ReplaceAll(absolute, "\\", "/")
	if len(posix) > 1 && posix[1] == ':' {
		posix = posix[:1] + posix[2:]
	}
	posix = strings.ReplaceAll(posix, "/", "-")
	posix = strings.ReplaceAll(posix, ":", "-")
	posix = strings.ReplaceAll(posix, " ", "~0020")
	return "--" + posix + "--"
}

// SessionsRoot 返回 ~/.dsh/sessions。
func SessionsRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".dsh", "sessions")
}

// Session 是一个会话文件。
type Session struct {
	Path      string
	SessionID string
	Size      int64
	MtimeMS   int64
}

// FindLatest 取该项目下最新的会话文件。
func FindLatest(root string) *Session {
	sessions := ListSessions(root)
	if len(sessions) == 0 {
		return nil
	}
	return &sessions[0]
}

// ListSessions 列出该项目下的全部会话文件，按 mtime 降序。
func ListSessions(root string) []Session {
	dir := filepath.Join(SessionsRoot(), EncodeProjectPath(root))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(dir, entry.Name(), SessionFileName)
		info, statErr := os.Stat(full)
		if statErr != nil {
			continue
		}
		out = append(out, Session{
			Path:      full,
			SessionID: entry.Name(),
			Size:      info.Size(),
			MtimeMS:   info.ModTime().UnixMilli(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MtimeMS == out[j].MtimeMS {
			return out[i].SessionID > out[j].SessionID
		}
		return out[i].MtimeMS > out[j].MtimeMS
	})
	return out
}

// ---------------------------------------------------------------------------
// 多帧 zstd
// ---------------------------------------------------------------------------

// FrameResult 是逐帧解压的结果。
type FrameResult struct {
	Lines []string
	// NextOffset 停在最后一个完整帧之后；未写完的末帧不推进游标
	NextOffset int64
	Frames     int
}

var decoder = func() *zstd.Decoder {
	instance, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	if err != nil {
		panic(err)
	}
	return instance
}()

// ReadFrames 按 magic 拆帧，逐帧解压，返回新增行。
func ReadFrames(path string, fromOffset int64, toOffset *int64) (FrameResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return FrameResult{}, err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return FrameResult{}, err
	}
	end := info.Size()
	if toOffset != nil && *toOffset < end {
		end = *toOffset
	}
	start := fromOffset
	if start < 0 || start > end {
		start = end
	}
	if end-start <= 0 {
		return FrameResult{NextOffset: start}, nil
	}

	buf := make([]byte, end-start)
	read, err := file.ReadAt(buf, start)
	if err != nil && read == 0 {
		return FrameResult{}, err
	}
	chunk := buf[:read]

	offsets := make([]int, 0, 8)
	cursor := 0
	for {
		index := bytes.Index(chunk[cursor:], zstdMagic)
		if index < 0 {
			break
		}
		absolute := cursor + index
		offsets = append(offsets, absolute)
		cursor = absolute + len(zstdMagic)
	}
	if len(offsets) == 0 {
		return FrameResult{NextOffset: start + int64(read)}, nil
	}

	lines := make([]string, 0, 32)
	consumed := 0
	frames := 0

	for index, offset := range offsets {
		to := len(chunk)
		if index+1 < len(offsets) {
			to = offsets[index+1]
		}
		text, decodeErr := decoder.DecodeAll(chunk[offset:to], nil)
		if decodeErr != nil {
			// 末帧还没写完（Go 的 DecodeAll 对截断帧返回 error，与 Node 返回 0 字节等价）
			break
		}
		isLast := index == len(offsets)-1
		if len(text) == 0 && isLast {
			// 截断帧解出 0 字节：视为未写完，不推进游标
			break
		}
		for _, line := range strings.Split(string(text), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
		consumed = to
		frames++
	}

	return FrameResult{Lines: lines, NextOffset: start + int64(consumed), Frames: frames}, nil
}

// ---------------------------------------------------------------------------
// 解析（按帧增量）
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

// Parse 增量解析会话；返回值 bytes 为本轮实际解码的字节数（0 表示命中缓存）。
func Parse(session Session, agent string) (*State, int64, error) {
	cacheMu.Lock()
	state := cache[session.Path]
	if state != nil && session.Size < state.offset {
		state = nil
	}
	cacheMu.Unlock()

	if state == nil {
		state = newState()
	}

	from := state.offset
	result, err := ReadFrames(session.Path, from, &session.Size)
	if err != nil {
		return state, 0, err
	}
	parsedBytes := result.NextOffset - from

	if parsedBytes > 0 {
		for _, line := range result.Lines {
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
		state.offset = result.NextOffset
	}

	cacheMu.Lock()
	cache[session.Path] = state
	for len(cache) > maxCached {
		for key := range cache {
			if key != session.Path {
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

// HARNESS_NOISE 是宿主自己写进会话的提示语，不是用户输入。
var harnessNoiseRe = regexp.MustCompile(`^\s*(Time sampled while preparing turn|<system-reminder>|Summary of the conversation so far)`)

var toolKinds = map[string]domain.Kind{
	"pwsh":        domain.KindCmd,
	"bash":        domain.KindCmd,
	"shell":       domain.KindCmd,
	"read":        domain.KindRead,
	"read_image":  domain.KindRead,
	"grep":        domain.KindRead,
	"glob":        domain.KindRead,
	"edit":        domain.KindMod,
	"write":       domain.KindMod,
	"apply_patch": domain.KindMod,
}

var skipTools = map[string]bool{
	"present": true, "list_agents": true, "job_kill": true, "job_output": true, "skill": true, "subagent": true,
}

func clip(value string, max int) string {
	flat := strings.Join(strings.Fields(value), " ")
	runes := []rune(flat)
	if len(runes) > max {
		runes = runes[:max]
	}
	return string(runes)
}

// textOf 取 content 块数组里的文本（字符串块或 {type:"text",text} 块）。
func textOf(blocks any) string {
	list, ok := blocks.([]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(list))
	for _, block := range list {
		switch typed := block.(type) {
		case string:
			parts = append(parts, typed)
		case map[string]any:
			if typed["type"] == "text" {
				if text, isText := typed["text"].(string); isText {
					parts = append(parts, text)
				}
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func parseArguments(raw any) map[string]any {
	switch typed := raw.(type) {
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return map[string]any{}
		}
		if record, ok := parsed.(map[string]any); ok {
			return record
		}
		return map[string]any{}
	case map[string]any:
		return typed
	default:
		return map[string]any{}
	}
}

var wrappers = map[string]bool{"cd": true, "set": true, "export": true, "echo": true}

// primaryCommand 取命令链里第一个真实可执行名，跳过 cd / 变量赋值 / echo 三类包装。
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

func makeEvent(ctx recordContext, kind domain.Kind, ts, target, summary, ref string) Outcome {
	return Outcome{Event: &domain.Event{
		Seq: ctx.Seq, TS: ts, Kind: kind, Target: target,
		Summary: summary, Ref: ref, Agent: ctx.Agent, Session: ctx.Session,
	}}
}

func mapToolCall(record map[string]any, ctx recordContext, ts string) Outcome {
	data, _ := record["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
	}
	name, _ := data["name"].(string)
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

	args := parseArguments(data["arguments"])
	ref := ""
	if callID, ok := data["callId"].(string); ok && callID != "" {
		if len(callID) > 8 {
			callID = callID[:8]
		}
		ref = "call:" + callID
	}

	if kind == domain.KindCmd {
		command, _ := args["command"].(string)
		if command == "" {
			return dropped("cmd-without-command")
		}
		description, _ := args["description"].(string)
		return makeEvent(ctx, domain.KindCmd, ts, primaryCommand(command), clip(description, domain.MaxSummaryLength), ref)
	}

	path, _ := args["path"].(string)
	if path == "" {
		path, _ = args["file_path"].(string)
	}
	pattern, _ := args["pattern"].(string)
	target := ""
	if path != "" {
		target = clip(path, 48)
	} else {
		target = clip(pattern, 24)
	}
	return makeEvent(ctx, kind, ts, target, "", ref)
}

// MapRecord 是单条记录的映射入口。
func MapRecord(raw any, ctx recordContext) Outcome {
	record, ok := raw.(map[string]any)
	if !ok {
		return dropped("not-object")
	}
	recordType, _ := record["type"].(string)

	ts := time.UnixMilli(time.Now().UnixMilli()).UTC().Format("2006-01-02T15:04:05.000Z")
	if ms, isNumber := record["time"].(float64); isNumber {
		ts = time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	data, _ := record["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
	}

	switch recordType {
	case "user/message":
		text := textOf(data["content"])
		if text == "" {
			return dropped("empty-user-message")
		}
		if harnessNoiseRe.MatchString(text) {
			return dropped("harness-noise")
		}
		outcome := makeEvent(ctx, domain.KindAsk, ts, "", clip(text, domain.MaxSummaryLength), "")
		if outcome.Event != nil {
			outcome.Event.Content = text
		}
		return outcome
	case "assistant/message":
		message, _ := data["message"].(map[string]any)
		text := textOf(message["content"])
		if text == "" {
			return dropped("assistant-message-without-text")
		}
		outcome := makeEvent(ctx, domain.KindReply, ts, "", clip(text, domain.MaxSummaryLength), "")
		if outcome.Event != nil {
			outcome.Event.Content = text
		}
		return outcome
	case "tool/call":
		return mapToolCall(record, ctx, ts)
	case "tool/result", "turn/start", "turn/end", "step/start", "step/end", "workspace/changes", "session":
		return dropped("structural:" + recordType)
	default:
		return dropped("unmapped-type:" + recordType)
	}
}
