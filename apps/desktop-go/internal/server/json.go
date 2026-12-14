package server

import (
	"encoding/json"
	"net/http"

	"baton/internal/shared/codes"
)

// writeJSON 统一响应出口：Content-Type 固定、写失败只记日志。
func writeJSON(w http.ResponseWriter, status int, body any) {
	payload, err := json.Marshal(body)
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"BATON_E_INTERNAL","message":"响应序列化失败"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// 与 Node 版一致：轮询类接口绝不能被 WebView 缓存
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

// errorBody 是错误响应体（docs/20-spec/API.md §1.1）。
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail,omitempty"`
}

// writeError 把错误码翻成状态码后输出。
func writeError(w http.ResponseWriter, code, message string, detail any) {
	writeErrorStatus(w, codes.HTTPStatus(code), code, message, detail)
}

// writeErrorStatus 是同一个出口，但显式指定 HTTP 状态。
//
// 存在两种情况：同一个错误码可以有多个状态（`BATON_E_AUTH` 既用于 token 无效 401，
// 也用于 Host 不被允许 403；`BATON_E_USAGE` 既用于参数错 400，也用于接口不存在 404）。
// Node 版靠调用点手写状态，这里保留同样的自由度，避免把「码 → 状态」变成假映射。
func writeErrorStatus(w http.ResponseWriter, status int, code, message string, detail any) {
	writeJSON(w, status, errorBody{Error: errorDetail{
		Code:    code,
		Message: message,
		Detail:  detail,
	}})
}
