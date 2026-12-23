package server

import (
	"net/http"
	"strings"

	"baton/internal/assets"
)

// AssetHandler 是桌面端的「同源 http.Handler」：交给 Wails 的 AssetServer 用。
//
// Wails 会在它外面套一层中间件（/wails/runtime.js、/wails/transport.js、事件流都在
// 那层被截走），真正落到这里的只有：
//   - 前端静态资源（uiDir 非空读磁盘，否则内嵌 FS）
//   - /api/v1/fs/*：编辑器的文件读写与二进制回流走同源 fetch（不含 token）
//
// 其余 /api/*（messages/workspaces/route/focus）在桌面端由 bindings 直接调
// Service 方法，不再经过 HTTP。
func NewAssetHandler(s *Service, uiDir string) http.Handler {
	srv := &Server{Service: s}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/v1/fs/") {
			srv.handleFs(w, r, r.URL)
			return
		}
		// 桌面端 Harness agent 的流式事件/运行控制走同源 HTTP（SSE 无法经 bindings）。
		if strings.HasPrefix(p, "/api/v1/harness/") && srv.dispatchHarnessAgent(w, r, r.URL) {
			return
		}
		if strings.HasPrefix(p, "/api/") {
			writeErrorStatus(w, http.StatusNotFound, codeUsage, "接口不存在（桌面端数据接口走 bindings）", nil)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErrorStatus(w, http.StatusNotFound, codeUsage, "资源不存在", nil)
			return
		}
		if uiDir != "" && serveStatic(uiDir, p, w, r) {
			return
		}
		if fsys := assets.UI(); fsys != nil {
			if serveEmbedded(fsys, p, w, r) {
				return
			}
		}
		writeErrorStatus(w, http.StatusNotFound, codeUsage, "资源不存在", nil)
	})
}
