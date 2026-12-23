// Package sandbox 实现 Harness 的沙箱策略（读取/工作区写入/完全访问）、命令路径检查与能力上报。
//
// v1 在所有平台诚实上报 partial：通过路径白名单 + 命令参数路径解析实现；
// 不声称 OS 级隔离（Windows restricted token / bwrap 等作为后续增强）。
package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
)

// Mode 是沙箱模式。
type Mode string

const (
	ModeReadOnly         Mode = "read-only"
	ModeWorkspaceWrite   Mode = "workspace-write"
	ModeDangerFullAccess Mode = "danger-full-access"
)

// ModeForPermission 把权限模式映射为沙箱模式。
func ModeForPermission(permission string) Mode {
	switch strings.ToLower(strings.TrimSpace(permission)) {
	case "plan":
		return ModeReadOnly
	case "yolo":
		return ModeWorkspaceWrite
	default:
		return ModeWorkspaceWrite
	}
}

// Capability 是沙箱能力上报（让模型/UI 知道当前限制是完整还是部分）。
type Capability struct {
	Mode    Mode   `json:"mode"`
	Support string `json:"support"` // full | partial
	Backend string `json:"backend"`
}

// CapabilityFor 返回当前运行环境的沙箱能力（v1 诚实上报 partial）。
func CapabilityFor(mode Mode) Capability {
	if mode == "" {
		mode = ModeWorkspaceWrite
	}
	return Capability{Mode: mode, Support: "partial", Backend: runtime.GOOS + "-path-policy"}
}

// Tokenize 解析 shell 风格命令为参数（支持单/双引号与有限转义）。
func Tokenize(command string) ([]string, error) {
	runes := []rune(command)
	tokens := make([]string, 0, 8)
	var cur strings.Builder
	inSingle, inDouble, escaped, hasToken := false, false, false, false
	flush := func() {
		if hasToken {
			tokens = append(tokens, cur.String())
			cur.Reset()
			hasToken = false
		}
	}
	for index := 0; index < len(runes); index++ {
		r := runes[index]
		if escaped {
			cur.WriteRune(r)
			hasToken = true
			escaped = false
			continue
		}
		if r == '\\' && !inSingle {
			if index+1 < len(runes) {
				next := runes[index+1]
				if unicode.IsSpace(next) || next == '"' || next == '\'' || next == '\\' {
					escaped = true
					hasToken = true
					continue
				}
			}
			cur.WriteRune(r)
			hasToken = true
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			hasToken = true
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
			} else {
				cur.WriteRune(r)
			}
			hasToken = true
			continue
		}
		switch r {
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case ' ', '\t', '\r':
			flush()
		default:
			cur.WriteRune(r)
			hasToken = true
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	if inSingle || inDouble {
		return nil, errors.New("命令引号未闭合")
	}
	flush()
	return tokens, nil
}

// SplitCompound 把复合命令按 &&、||、;、|、换行拆成简单命令段；ok=false 表示无法可靠解析。
func SplitCompound(command string) ([]string, bool) {
	runes := []rune(command)
	var segments []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	flush := func() bool {
		seg := strings.TrimSpace(cur.String())
		cur.Reset()
		if seg == "" {
			return false
		}
		segments = append(segments, seg)
		return true
	}
	for index := 0; index < len(runes); index++ {
		r := runes[index]
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && !inSingle {
			nextIsSpecial := index+1 < len(runes) && (runes[index+1] == '"' || runes[index+1] == '\'' || runes[index+1] == '\\' || unicode.IsSpace(runes[index+1]))
			if nextIsSpecial {
				escaped = true
				cur.WriteRune(r)
				continue
			}
			cur.WriteRune(r)
			continue
		}
		if inSingle {
			cur.WriteRune(r)
			if r == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			cur.WriteRune(r)
			if r == '"' {
				inDouble = false
			}
			continue
		}
		if r == '\'' {
			inSingle = true
			cur.WriteRune(r)
			continue
		}
		if r == '"' {
			inDouble = true
			cur.WriteRune(r)
			continue
		}
		if r == '\n' || r == '\r' {
			if !flush() {
				return nil, false
			}
			continue
		}
		if r == ';' {
			if !flush() {
				return nil, false
			}
			continue
		}
		if r == '&' && index+1 < len(runes) && runes[index+1] == '&' {
			if !flush() {
				return nil, false
			}
			index++
			continue
		}
		if r == '|' {
			if !flush() {
				return nil, false
			}
			if index+1 < len(runes) && runes[index+1] == '|' {
				index++
			}
			continue
		}
		cur.WriteRune(r)
	}
	if inSingle || inDouble {
		return nil, false
	}
	if strings.TrimSpace(cur.String()) != "" {
		if !flush() {
			return nil, false
		}
	}
	if len(segments) == 0 {
		return nil, false
	}
	return segments, true
}

// HasUnsafeShell 检测命令替换、反引号等难以静态分析的结构（策略侧会按 ask/deny 处理）。
func HasUnsafeShell(command string) bool {
	return strings.Contains(command, "`") || strings.Contains(command, "$(")
}

// NormalizeRoot 返回工作区的规范绝对路径（尽量解析符号链接）。
func NormalizeRoot(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ""
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		abs = workspace
	}
	if real, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(abs)
}

// IsInside 判断 target 是否位于 root 内（Windows 大小写不敏感）。
func IsInside(root, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
		return true
	}
	if runtime.GOOS == "windows" {
		lowerRoot := strings.ToLower(root)
		lowerTarget := strings.ToLower(target)
		sep := string(os.PathSeparator)
		return lowerTarget == lowerRoot || strings.HasPrefix(lowerTarget, strings.TrimRight(lowerRoot, sep)+sep)
	}
	return false
}

func resolveDeep(path string) string {
	path = filepath.Clean(path)
	missing := make([]string, 0, 2)
	current := path
	for {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				real = filepath.Join(real, missing[index])
			}
			return filepath.Clean(real)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path)
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

var windowsDriveRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func looksAbsolute(token string) bool {
	if windowsDriveRe.MatchString(token) || filepath.IsAbs(filepath.FromSlash(token)) {
		return true
	}
	if runtime.GOOS != "windows" && strings.HasPrefix(token, "/") {
		return true
	}
	return false
}

func isWindowsFlagLike(token string) bool {
	// 在 Windows 上 cmd 的开关（dir /s、del /q）形如 /x；仅当看起来不像 POSIX 绝对路径时按开关处理。
	if runtime.GOOS != "windows" || !strings.HasPrefix(token, "/") {
		return false
	}
	if strings.HasPrefix(token, "//") {
		return false
	}
	rest := token[1:]
	if strings.ContainsAny(rest, "/\\") {
		return false
	}
	return len([]rune(rest)) <= 4
}

func stripRedirection(token string) (string, bool) {
	index := 0
	for index < len(token) && token[index] >= '0' && token[index] <= '9' {
		index++
	}
	if index >= len(token) || (token[index] != '<' && token[index] != '>') {
		return token, false
	}
	for index < len(token) && (token[index] == '<' || token[index] == '>' || token[index] == '&') {
		index++
	}
	return token[index:], true
}

// CheckCommand 检查命令参数中是否引用了工作区外路径（路径穿越/绝对路径/用户目录）。
func CheckCommand(workspace, command string, mode Mode) (bool, string) {
	if mode == ModeDangerFullAccess {
		return true, ""
	}
	root := NormalizeRoot(workspace)
	if root == "" {
		return false, "工作区为空，无法校验命令路径"
	}
	segments, ok := SplitCompound(command)
	if !ok {
		return false, "命令结构无法可靠解析（引号未闭合或为空段）"
	}
	for _, segment := range segments {
		tokens, err := Tokenize(segment)
		if err != nil {
			return false, "命令无法解析: " + err.Error()
		}
		for _, token := range tokens {
			candidates := []string{}
			if stripped, isRedir := stripRedirection(token); isRedir {
				if stripped == "" || (len(stripped) >= 2 && stripped[0] == '&' && stripped[1] >= '0' && stripped[1] <= '9') {
					continue // 2>&1 之类的 fd 重定向
				}
				candidates = append(candidates, stripped)
			} else if strings.Contains(token, "=") && !strings.HasPrefix(token, "-") && !looksAbsolute(token) {
				// KEY=VALUE / --path=/x：检查等号右侧
				if parts := strings.SplitN(token, "=", 2); len(parts) == 2 {
					candidates = append(candidates, parts[1])
				}
			} else if strings.HasPrefix(token, "-") && strings.Contains(token, "=") {
				if parts := strings.SplitN(token, "=", 2); len(parts) == 2 {
					candidates = append(candidates, parts[1])
				}
			}
			if len(candidates) == 0 {
				candidates = []string{token}
			}
			for _, candidate := range candidates {
				candidate = strings.TrimSpace(candidate)
				if candidate == "" || strings.HasPrefix(candidate, "-") || strings.Contains(candidate, "://") {
					continue
				}
				if isWindowsFlagLike(candidate) {
					continue
				}
				if strings.HasPrefix(candidate, "~") {
					return false, "命令引用了用户目录路径: " + candidate
				}
				if candidate == "/dev/null" || strings.EqualFold(candidate, "nul") {
					continue
				}
				if runtime.GOOS == "windows" && strings.HasPrefix(candidate, "/") {
					return false, "命令引用了工作区外的绝对路径: " + candidate
				}
				candidatePath := filepath.FromSlash(candidate)
				if looksAbsolute(candidate) {
					resolved := resolveDeep(candidatePath)
					if !IsInside(root, resolved) {
						return false, "命令引用了工作区外的绝对路径: " + candidate
					}
					continue
				}
				if hasParentSegment(candidate) {
					joined := filepath.Clean(filepath.Join(root, candidatePath))
					if !IsInside(root, joined) {
						return false, "命令通过 .. 引用了工作区外路径: " + candidate
					}
				}
			}
		}
	}
	return true, ""
}

func hasParentSegment(token string) bool {
	parts := strings.FieldsFunc(token, func(r rune) bool { return r == '/' || r == '\\' })
	for _, part := range parts {
		if part == ".." {
			return true
		}
	}
	return false
}

// CheckWritePath 检查写操作路径是否被沙箱允许。
func CheckWritePath(workspace, rawPath string, mode Mode) (bool, string) {
	if mode == ModeDangerFullAccess {
		return true, ""
	}
	if mode == ModeReadOnly {
		return false, "只读沙箱禁止写入: " + rawPath
	}
	root := NormalizeRoot(workspace)
	if root == "" {
		return false, "工作区为空"
	}
	candidate := filepath.FromSlash(strings.TrimSpace(rawPath))
	if candidate == "" {
		return false, "路径为空"
	}
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return false, err.Error()
	}
	resolved := resolveDeep(abs)
	if !IsInside(root, resolved) {
		return false, "写入路径超出工作区: " + rawPath
	}
	return true, ""
}
