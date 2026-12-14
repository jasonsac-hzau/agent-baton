// Package workbuddy 读 WorkBuddy 的会话产物（~/.workbuddy/projects/<enc>/<session>.jsonl）。
//
// 移植自 `src/adapters/workbuddy/{locator,parser,mapping}.ts`，行为逐字段对齐：
// 迁移期唯一验收手段是 golden 快照（testdata/golden/），所以这里的取舍都不许"顺手改好"。
package workbuddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"baton/internal/domain"
)

// EncodeProjectPath 是 WorkBuddy 的目录编码：去盘符冒号、分隔符转连字符、空格转 ~0020。
//
//	C:\sac\agent-baton → C-sac-agent-baton
func EncodeProjectPath(root string) string {
	posix := strings.ReplaceAll(root, "\\", "/")
	// 去掉盘符后的冒号：C:/x → C/x
	if len(posix) > 1 && posix[1] == ':' {
		posix = posix[:1] + posix[2:]
	}
	posix = strings.ReplaceAll(posix, "/", "-")
	return strings.ReplaceAll(posix, " ", "~0020")
}

// ProjectsDir 返回 ~/.workbuddy/projects。
func ProjectsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".workbuddy", "projects")
}

// Session 是一个会话文件的元信息。
type Session struct {
	Path      string
	SessionID string
	MtimeMS   int64
	SizeBytes int64
}

// ListSessions 列出某项目的全部会话文件，按修改时间降序。
func ListSessions(root string) []Session {
	dir := filepath.Join(ProjectsDir(), EncodeProjectPath(root))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		out = append(out, Session{
			Path:      full,
			SessionID: strings.TrimSuffix(entry.Name(), ".jsonl"),
			MtimeMS:   info.ModTime().UnixMilli(),
			SizeBytes: info.Size(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MtimeMS > out[j].MtimeMS })
	return out
}

// FindLatest 取最近写入的会话；没有则 nil。
func FindLatest(root string) *Session {
	sessions := ListSessions(root)
	if len(sessions) == 0 {
		return nil
	}
	return &sessions[0]
}

// ---------------------------------------------------------------------------
// 解析状态：可按字节游标增量累积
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
	return &State{
		ByKind:     map[string]int{},
		DropReason: map[string]int{},
	}
}

// Options 是解析上下文。
type Options struct {
	RootPath string
	Agent    string
	Session  string
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*State{}
)

const maxCachedFiles = 4

// ReadSession 按字节游标增量读取会话文件，返回累积状态。
//
// 未变化时零解析（直接返回缓存）：面板每 3 秒轮询一次，而真实会话可以到 10MB 以上，
// 每轮全量重解析会把后续请求全堵住。
func ReadSession(path string, opts Options) (*State, int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	size := info.Size()

	cacheMu.Lock()
	state := cache[path]
	if state != nil && size < state.offset {
		// 文件被截断或替换（轮转）：游标失效，重新全量
		state = nil
	}
	cacheMu.Unlock()

	if state != nil && size == state.offset {
		return state, 0, nil
	}

	from := int64(0)
	if state != nil {
		from = state.offset
	}
	if state == nil {
		state = newState()
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, size-from)
	read, err := file.ReadAt(buf, from)
	if err != nil && read == 0 {
		return state, 0, err
	}
	chunk := buf[:read]

	// 只消费到最后一个换行为止：末尾半行留到下次补齐，否则会解析出半条 JSON 并永久丢事件
	lastNewline := -1
	for i := len(chunk) - 1; i >= 0; i-- {
		if chunk[i] == '\n' {
			lastNewline = i
			break
		}
	}
	if lastNewline < 0 {
		return state, 0, nil
	}
	complete := string(chunk[:lastNewline+1])
	ingestLines(state, strings.Split(strings.TrimSuffix(complete, "\n"), "\n"), opts)
	state.offset = from + int64(len(complete))

	cacheMu.Lock()
	cache[path] = state
	for len(cache) > maxCachedFiles {
		for key := range cache {
			if key != path {
				delete(cache, key)
				break
			}
		}
	}
	cacheMu.Unlock()

	return state, int64(len(complete)), nil
}

// ResetCache 清空缓存（测试用）。
func ResetCache() {
	cacheMu.Lock()
	cache = map[string]*State{}
	cacheMu.Unlock()
}

// FinalizeEvents 排序并截断尾部 N 条。
func FinalizeEvents(state *State, limit int) []domain.Event {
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

func ingestLines(state *State, lines []string, opts Options) {
	for _, line := range lines {
		state.TotalLines++
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var raw any
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			state.FailedJSON++
			state.DropReason["invalid-json"]++
			continue
		}
		ctx := recordContext{RootPath: opts.RootPath, Agent: opts.Agent, Session: opts.Session, Seq: state.TotalLines}
		outcome := MapRecord(raw, ctx)
		if outcome.Event != nil {
			state.Events = append(state.Events, *outcome.Event)
			state.ByKind[string(outcome.Event.Kind)]++
			continue
		}
		state.Dropped++
		state.DropReason[outcome.Reason]++
	}
}

// ProbeCwd 从会话文件头部读 `"cwd":"…"`，用于反查工作区。
//
// 为什么不用路径编码：三工具的编码都是有损的（`C:/a-b` 与 `C:/a/b` 会编码成同一个名字）。
// 实测 WorkBuddy 的 cwd 出现在第 3 行，前 20 行有 18 行带它。
func ProbeCwd(path string) string {
	const headBytes = 32 * 1024
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, headBytes)
	read, err := file.Read(buf)
	if err != nil && read == 0 {
		return ""
	}
	text := string(buf[:read])

	const marker = `"cwd"`
	index := strings.Index(text, marker)
	for index >= 0 {
		rest := text[index+len(marker):]
		colon := strings.Index(rest, ":")
		if colon >= 0 {
			value := strings.TrimSpace(rest[colon+1:])
			if strings.HasPrefix(value, `"`) {
				if end := strings.Index(value[1:], `"`); end >= 0 {
					escaped := value[1 : 1+end]
					var decoded string
					if json.Unmarshal([]byte(`"`+escaped+`"`), &decoded) == nil {
						return decoded
					}
				}
			}
		}
		next := strings.Index(text[index+len(marker):], marker)
		if next < 0 {
			break
		}
		index += len(marker) + next
	}
	return ""
}

// itoa 供 mapping 内部拼 ref 用。
func itoa(value int) string { return strconv.Itoa(value) }

// nowMS 便于测试注入。
var nowMS = func() int64 { return time.Now().UnixMilli() }
