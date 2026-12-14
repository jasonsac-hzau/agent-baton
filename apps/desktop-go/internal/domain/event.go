// Package domain 是纯投影层：事件 → 消息 / 时间线 / 轮次，不碰文件系统。
//
// 与 TypeScript 版 `src/domain/**` 一一对应。之所以保持「纯函数 + 显式输入」，
// 是因为迁移期的唯一验收手段是 golden 快照逐字段对拍（testdata/golden/），
// 任何隐藏的全局状态都会让对拍变成猜谜。
package domain

import "regexp"

// Kind 是事件的五类 + fact（docs/20-spec/EVENT-MODEL.md）。
type Kind string

const (
	KindMod   Kind = "mod"
	KindRead  Kind = "read"
	KindDec   Kind = "dec"
	KindCmd   Kind = "cmd"
	KindAsk   Kind = "ask"
	KindReply Kind = "reply"
	KindFact  Kind = "fact"
)

// MaxSummaryLength 是摘要上限，超出由各 adapter 自己截断并加省略号。
const MaxSummaryLength = 60

// Event 是跨三工具的统一事件。
//
// `content` 只有 ask / reply 会带：用户提问与助手回复的全文。
// 其余类型留空——真实会话有上万条工具事件，带全文会让传输体积翻几十倍。
type Event struct {
	Seq     int    `json:"seq"`
	TS      string `json:"ts"`
	Kind    Kind   `json:"kind"`
	Target  string `json:"target"`
	Summary string `json:"summary"`
	Ref     string `json:"ref"`
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Content string `json:"content,omitempty"`
}

// SecretPatterns 命中即丢弃该事件（不落盘、不返回）。与 TS 版逐条对应。
var SecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9]{12,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{16,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`://[^\s/@]+:[^\s/@]+@`),
	regexp.MustCompile(`(?i)(?:password|passwd|token)\s*=\s*\S+`),
}

// ContainsSecret 判断文本里是否出现疑似凭据。
func ContainsSecret(text string) bool {
	for _, pattern := range SecretPatterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}
