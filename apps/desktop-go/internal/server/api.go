package server

import (
	"net/http"
	"net/url"
)

// handleAPI 分发 `/api/v1/*` 端点（`/health` 已在鉴权之前处理掉）。
//
// 返回 true 表示已处理；false 由上层回 404。按端点逐块补齐：
//
//	B2  /health（已完成）
//	B3  /workspaces{,/active} /messages /timeline /turns /route{,/backtest}
//	B4  /fs/{list,read,raw,stat,write}
//	B5  /focus
//
// 不做通用路由表：端点数量固定（14 条路径），显式分支比反射式的 mux
// 更容易与 API.md 逐条对照，也省掉一层匹配开销。
func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request, u *url.URL) bool {
	return false
}
