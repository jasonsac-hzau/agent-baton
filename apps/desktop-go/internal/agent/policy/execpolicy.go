// Package policy 实现 Harness 权限模式、exec policy（可执行文件身份 + argv 前缀）、
// 审批 broker 与工具 Gate。
package policy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"baton/internal/agent/sandbox"
)

// Action 是策略判定结果。
type Action string

const (
	ActionAllow Action = "allow"
	ActionAsk   Action = "ask"
	ActionDeny  Action = "deny"
)

func actionRank(action Action) int {
	switch action {
	case ActionDeny:
		return 3
	case ActionAsk:
		return 2
	case ActionAllow:
		return 1
	}
	return 0
}

func stricter(a, b Action) Action {
	if actionRank(a) >= actionRank(b) {
		return a
	}
	return b
}

// Rule 是一条 argv 前缀规则：Prefix[0] 是可执行文件身份，其后是参数前缀。
type Rule struct {
	Action Action
	Prefix []string
	Source string
}

// Decision 是一次命令评估结果。
type Decision struct {
	Action Action
	Reason string
	Rule   *Rule
}

// ExecPolicy 是规则表（内置 + 项目收紧规则）。
type ExecPolicy struct {
	rules   []Rule
	Sources []string
}

// BuiltinRules 返回内置安全规则：deny > ask（默认）> allow（只读命令）。
func BuiltinRules() []Rule {
	mk := func(action Action, prefix ...string) Rule {
		return Rule{Action: action, Prefix: prefix, Source: "builtin"}
	}
	return []Rule{
		// 破坏性 / 提权 / 网络默认拒绝（不可通过审批绕过）
		mk(ActionDeny, "rm", "-rf"), mk(ActionDeny, "rm", "-fr"), mk(ActionDeny, "rm", "-r", "-f"),
		mk(ActionDeny, "rmdir", "/s"), mk(ActionDeny, "rd", "/s"), mk(ActionDeny, "del", "/s"),
		mk(ActionDeny, "format"), mk(ActionDeny, "diskpart"), mk(ActionDeny, "mkfs"),
		mk(ActionDeny, "shutdown"), mk(ActionDeny, "reboot"), mk(ActionDeny, "restart-computer"), mk(ActionDeny, "stop-computer"),
		mk(ActionDeny, "sudo"), mk(ActionDeny, "su"), mk(ActionDeny, "runas"),
		mk(ActionDeny, "curl"), mk(ActionDeny, "wget"), mk(ActionDeny, "invoke-webrequest"), mk(ActionDeny, "iwr"),
		mk(ActionDeny, "ssh"), mk(ActionDeny, "scp"), mk(ActionDeny, "nc"), mk(ActionDeny, "netcat"),
		mk(ActionDeny, "git", "push"), mk(ActionDeny, "git", "reset", "--hard"),
		mk(ActionDeny, "git", "clean", "-fd"), mk(ActionDeny, "git", "clean", "-fdx"),
		// 只读命令允许（在 guarded/plan 下无需审批）
		mk(ActionAllow, "git", "status"), mk(ActionAllow, "git", "diff"), mk(ActionAllow, "git", "log"),
		mk(ActionAllow, "git", "branch"), mk(ActionAllow, "git", "rev-parse"), mk(ActionAllow, "git", "show"),
		mk(ActionAllow, "git", "ls-files"),
		mk(ActionAllow, "ls"), mk(ActionAllow, "dir"), mk(ActionAllow, "pwd"), mk(ActionAllow, "cd"),
		mk(ActionAllow, "echo"), mk(ActionAllow, "cat"), mk(ActionAllow, "type"), mk(ActionAllow, "head"),
		mk(ActionAllow, "tail"), mk(ActionAllow, "wc"), mk(ActionAllow, "rg"), mk(ActionAllow, "grep"),
		mk(ActionAllow, "go", "version"), mk(ActionAllow, "go", "env"), mk(ActionAllow, "node", "--version"),
		mk(ActionAllow, "npm", "--version"), mk(ActionAllow, "python", "--version"),
	}
}

// NewExecPolicy 用给定规则构造策略。
func NewExecPolicy(rules []Rule) *ExecPolicy {
	return &ExecPolicy{rules: append([]Rule(nil), rules...)}
}

func normalizeExecutable(raw string) string {
	name := strings.ToLower(strings.TrimSpace(raw))
	if index := strings.LastIndexAny(name, `/\`); index >= 0 {
		name = name[index+1:]
	}
	name = strings.TrimSuffix(name, ".exe")
	return name
}

func matchesPrefix(prefix, tokens []string) bool {
	if len(prefix) == 0 || len(tokens) < len(prefix) {
		return false
	}
	if normalizeExecutable(prefix[0]) != normalizeExecutable(tokens[0]) {
		return false
	}
	for index := 1; index < len(prefix); index++ {
		if strings.ToLower(prefix[index]) != strings.ToLower(tokens[index]) {
			return false
		}
	}
	return true
}

// Evaluate 评估命令（按 &&/||/;/管道 拆分后逐段判定，取最严结果）。
// defaultAction 用于没有规则命中的简单命令：plan=deny，guarded=ask，yolo=allow。
func (p *ExecPolicy) Evaluate(command string, defaultAction Action) Decision {
	if strings.TrimSpace(command) == "" {
		return Decision{Action: stricter(ActionAsk, defaultAction), Reason: "空命令"}
	}
	if sandbox.HasUnsafeShell(command) {
		return Decision{Action: stricter(ActionAsk, defaultAction), Reason: "命令包含命令替换/反引号，无法静态分析"}
	}
	segments, ok := sandbox.SplitCompound(command)
	if !ok {
		return Decision{Action: stricter(ActionAsk, defaultAction), Reason: "命令结构无法可靠解析"}
	}
	overall := Decision{Action: ActionAllow, Reason: "所有子命令允许"}
	any := false
	for _, segment := range segments {
		tokens, err := sandbox.Tokenize(segment)
		if err != nil || len(tokens) == 0 {
			return Decision{Action: stricter(ActionAsk, defaultAction), Reason: "命令无法解析: " + segment}
		}
		// 去掉前置环境变量赋值（KEY=VALUE cmd）
		start := 0
		for start < len(tokens) && isEnvAssignment(tokens[start]) {
			start++
		}
		if start >= len(tokens) {
			decision := Decision{Action: stricter(ActionAsk, defaultAction), Reason: "只包含环境变量赋值: " + segment}
			if !any || actionRank(decision.Action) > actionRank(overall.Action) {
				overall = decision
			}
			any = true
			continue
		}
		argv := tokens[start:]
		segmentDecision := p.evaluateSegment(argv, defaultAction)
		if !any || actionRank(segmentDecision.Action) > actionRank(overall.Action) {
			overall = segmentDecision
		}
		any = true
	}
	return overall
}

func isEnvAssignment(token string) bool {
	eq := strings.Index(token, "=")
	if eq <= 0 {
		return false
	}
	for index, r := range token[:eq] {
		if index == 0 {
			if !(unicode.IsLetter(r) || r == '_') {
				return false
			}
			continue
		}
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
			return false
		}
	}
	return true
}

func (p *ExecPolicy) evaluateSegment(argv []string, defaultAction Action) Decision {
	var matched *Rule
	best := Action("")
	for index := range p.rules {
		rule := &p.rules[index]
		if !matchesPrefix(rule.Prefix, argv) {
			continue
		}
		if best == "" || actionRank(rule.Action) > actionRank(best) {
			best = rule.Action
			matched = rule
		}
	}
	if matched == nil {
		reason := "未命中规则，使用默认策略 " + string(defaultAction)
		return Decision{Action: defaultAction, Reason: reason}
	}
	reason := fmt.Sprintf("命中 %s 规则: %s", matched.Source, strings.Join(matched.Prefix, " "))
	return Decision{Action: best, Reason: reason, Rule: matched}
}

// LoadExecPolicy 加载内置规则 + 工作区项目规则（项目只能收紧：allow 规则会被忽略）。
func LoadExecPolicy(workspace string) (*ExecPolicy, []string) {
	all := BuiltinRules()
	warnings := []string{}
	path := filepath.Join(workspace, ".baton", "exec-policy.toml")
	if raw, err := os.ReadFile(path); err == nil {
		rules, parseWarnings := ParseProjectPolicy(string(raw))
		warnings = append(warnings, parseWarnings...)
		for _, rule := range rules {
			if rule.Action == ActionAllow {
				warnings = append(warnings, "项目策略不能放宽为 allow，已忽略: "+strings.Join(rule.Prefix, " "))
				continue
			}
			all = append(all, rule)
		}
	}
	return &ExecPolicy{rules: all, Sources: []string{"builtin", path}}, warnings
}

// ParseProjectPolicy 解析最小 TOML 子集：
//
//	[[rule]]
//	action = "ask"
//	prefix = ["npm", "install"]
func ParseProjectPolicy(raw string) ([]Rule, []string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	rules := make([]Rule, 0, 4)
	warnings := []string{}
	var current *Rule
	lineNo := 0
	flush := func() {
		if current == nil {
			return
		}
		if current.Action == "" || len(current.Prefix) == 0 {
			warnings = append(warnings, fmt.Sprintf("exec-policy.toml 第 %d 行附近：rule 缺少 action 或 prefix，已忽略", lineNo))
		} else {
			rules = append(rules, *current)
		}
		current = nil
	}
	for _, line := range lines {
		lineNo++
		text := stripComment(line)
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if text == "[[rule]]" {
			flush()
			current = &Rule{Source: "project"}
			continue
		}
		if current == nil {
			warnings = append(warnings, fmt.Sprintf("exec-policy.toml 第 %d 行：不在 [[rule]] 内，已忽略", lineNo))
			continue
		}
		eq := strings.Index(text, "=")
		if eq <= 0 {
			warnings = append(warnings, fmt.Sprintf("exec-policy.toml 第 %d 行：无法解析", lineNo))
			continue
		}
		key := strings.TrimSpace(text[:eq])
		value := strings.TrimSpace(text[eq+1:])
		switch key {
		case "action":
			action := Action(strings.ToLower(unquote(value)))
			switch action {
			case ActionAllow, ActionAsk, ActionDeny:
				current.Action = action
			default:
				warnings = append(warnings, fmt.Sprintf("exec-policy.toml 第 %d 行：action 必须是 allow/ask/deny", lineNo))
			}
		case "prefix":
			prefix, err := parseStringArray(value)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("exec-policy.toml 第 %d 行：%v", lineNo, err))
				continue
			}
			current.Prefix = prefix
		default:
			// 未知键忽略（向前兼容）
		}
	}
	flush()
	return rules, warnings
}

func stripComment(line string) string {
	inSingle, inDouble := false, false
	for index, r := range line {
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:index]
			}
		}
	}
	return line
}

func unquote(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

func parseStringArray(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		return nil, errors.New("prefix 必须是字符串数组，例如 [\"npm\", \"install\"]")
	}
	inner := strings.TrimSpace(value[1 : len(value)-1])
	if inner == "" {
		return nil, nil
	}
	out := []string{}
	var cur strings.Builder
	quote := rune(0)
	hasToken := false
	for _, r := range inner {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			hasToken = true
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			hasToken = true
			continue
		}
		if r == ',' {
			token := strings.TrimSpace(cur.String())
			if token != "" {
				out = append(out, token)
			}
			cur.Reset()
			hasToken = false
			continue
		}
		if !unicode.IsSpace(r) {
			cur.WriteRune(r)
			hasToken = true
		}
	}
	if quote != 0 {
		return nil, errors.New("prefix 数组引号未闭合")
	}
	if hasToken {
		token := strings.TrimSpace(cur.String())
		if token != "" {
			out = append(out, token)
		}
	}
	return out, nil
}

// CommandAllowKey 生成会话级“始终允许”的命令键（仅对完全相同的规范化命令生效）。
func CommandAllowKey(command string) string {
	return "cmd|" + strings.Join(strings.Fields(command), " ")
}

// CanonicalExecutableInfo 返回用于测试/展示的可执行文件身份与参数。
func CanonicalExecutableInfo(command string) (string, []string, error) {
	segments, ok := sandbox.SplitCompound(command)
	if !ok || len(segments) == 0 {
		return "", nil, errors.New("命令无法解析")
	}
	tokens, err := sandbox.Tokenize(segments[0])
	if err != nil || len(tokens) == 0 {
		return "", nil, errors.New("命令无法解析")
	}
	start := 0
	for start < len(tokens) && isEnvAssignment(tokens[start]) {
		start++
	}
	if start >= len(tokens) {
		return "", nil, errors.New("没有可执行文件")
	}
	exe := normalizeExecutable(tokens[start])
	if runtime.GOOS == "windows" {
		exe = strings.ToLower(exe)
	}
	return exe, tokens[start+1:], nil
}
