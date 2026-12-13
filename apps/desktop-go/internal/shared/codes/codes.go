// Package codes 是错误码的唯一来源。
//
// 与 TypeScript 版 `src/shared/codes.ts` 逐条对应：HTTP 状态码、CLI 退出码都在这里定，
// 前端与 CLI 只认字符串。docs/20-spec/API.md §1.2 是文档侧的同源清单，两边必须一致。
package codes

// 错误码字面量。CI 会扫描代码里的 BATON_E_ 前缀做一致性校验，不要拼字符串。
const (
	Usage              = "BATON_E_USAGE"
	Auth               = "BATON_E_AUTH"
	StreamUnreadable   = "BATON_E_STREAM_UNREADABLE"
	AdapterUnavailable = "BATON_E_ADAPTER_UNAVAILABLE"
	FileStale          = "BATON_E_FILE_STALE"
	StreamCursorStale  = "BATON_E_STREAM_CURSOR_STALE"
	Internal           = "BATON_E_INTERNAL"
)

// HTTPStatus 把错误码映射成 HTTP 状态码。
func HTTPStatus(code string) int {
	switch code {
	case Usage:
		return 400
	case Auth:
		return 401
	case FileStale, StreamCursorStale:
		return 409
	case StreamUnreadable:
		return 422
	case AdapterUnavailable:
		return 503
	default:
		return 500
	}
}

// ExitCode 是 CLI 的退出码约定：0 成功 / 1 业务错误 / 2 用法错误 / 3 内部错误。
func ExitCode(code string) int {
	switch code {
	case Usage:
		return 2
	case Internal:
		return 3
	default:
		return 1
	}
}

// Error 是贯穿各层的错误值：带错误码，便于 HTTP 与 CLI 各自翻译成自己的形状。
type Error struct {
	Code    string
	Message string
	Detail  any
}

func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

// New 造一个带码错误。
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Newf 同 New，带 detail。
func Newf(code, message string, detail any) *Error {
	return &Error{Code: code, Message: message, Detail: detail}
}
