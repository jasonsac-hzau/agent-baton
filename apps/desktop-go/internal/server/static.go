package server

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"baton/internal/assets"
)

// 前端资源三种来源，按优先级：
//
//  1. 磁盘目录（dev：改完刷新即见，不必重编）
//  2. 内嵌 FS（release：单 exe，见 internal/assets 的 build tag 说明）
//  3. 兜底说明页（干净克隆下 `go build` 也能跑起来）

// mimeByExt 与 Node 版 `src/server/http-util.ts` 的表保持一致：
// 前端只靠 Content-Type 判断能否内联预览，缺项会退化成下载。
var mimeByExt = map[string]string{
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".map":   "application/json; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".txt":   "text/plain; charset=utf-8",
	".md":    "text/markdown; charset=utf-8",
}

// unbuiltPage 是没有内嵌前端时的兜底页。
const unbuiltPage = `<!DOCTYPE html><html lang="zh-CN"><meta charset="utf-8">
<title>Baton · 前端未打包</title>
<style>:root{color-scheme:dark}body{margin:0;display:grid;place-items:center;min-height:100vh;
background:#1e1f22;color:#dfe1e5;font-family:system-ui,sans-serif}main{max-width:560px;padding:28px;
line-height:1.7}h1{font-size:18px;margin:0 0 12px}code{background:#2b2d30;padding:2px 6px;border-radius:4px}
p{color:#868a91;margin:8px 0}</style>
<main><h1>前端未打包</h1>
<p>当前二进制没有内嵌前端资源（编译时未带 <code>-tags assets</code>）。</p>
<p>正式打包：<code>npm run build:desktop</code></p>
<p>开发时直接读源码：<code>BATON_UI_DIR=apps/ui baton.exe</code></p></main></html>`

// serveUI 依次尝试磁盘、内嵌、兜底页。
func (s *Server) serveUI(urlPath string, w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if s.UIDir != "" {
		return serveStatic(s.UIDir, urlPath, w, r)
	}
	if embedded := assets.UI(); embedded != nil {
		return serveEmbedded(embedded, urlPath, w, r)
	}
	if urlPath == "/" || urlPath == "/index.html" {
		writeStatic(w, r, "text/html; charset=utf-8", []byte(unbuiltPage))
		return true
	}
	return false
}

// ResolveStatic 把 URL 路径解析成磁盘路径，并保证结果落在 dir 之内。
//
// 与 Node 版 resolveStatic 同策略：先 Clean 再 Join，最后用 Rel 判定越界。
// 注意不能只靠 `strings.Contains(p, "..")`——`..%2f`、`....//` 这类变体都能绕过。
func ResolveStatic(dir, urlPath string) (string, bool) {
	clean := path.Clean("/" + urlPath) // 去掉开头的 ../
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" {
		rel = "index.html"
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))

	base, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	target, err := filepath.Abs(full)
	if err != nil {
		return "", false
	}
	back, err := filepath.Rel(base, target)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

// serveStatic 命中返回 true；未命中（文件不存在）返回 false，由调用方回 404。
func serveStatic(dir string, urlPath string, w http.ResponseWriter, r *http.Request) bool {
	target, ok := ResolveStatic(dir, urlPath)
	if !ok {
		writeError(w, codeUsage, "路径越界", nil)
		return true
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return false
	}
	body, err := os.ReadFile(target)
	if err != nil {
		return false
	}
	writeStatic(w, r, mimeOf(target), body)
	return true
}

// serveEmbedded 与 serveStatic 同语义，只是数据来自内嵌 FS。
func serveEmbedded(fsys fs.FS, urlPath string, w http.ResponseWriter, r *http.Request) bool {
	rel := strings.TrimPrefix(path.Clean("/"+urlPath), "/")
	if rel == "" {
		rel = "index.html"
	}
	// fs.ValidPath 会拒掉 `..`、绝对路径、反斜杠——内嵌 FS 下的越界防线
	if !fs.ValidPath(rel) {
		writeError(w, codeUsage, "路径越界", nil)
		return true
	}
	body, err := fs.ReadFile(fsys, rel)
	if err != nil {
		return false
	}
	writeStatic(w, r, mimeOf(rel), body)
	return true
}

func mimeOf(name string) string {
	if mime, ok := mimeByExt[strings.ToLower(filepath.Ext(name))]; ok {
		return mime
	}
	return "application/octet-stream"
}

func writeStatic(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Length", strconv.Itoa(len(body)))
	// WebView2 对 127.0.0.1 的空缓存偶有残留：改了前端却看到旧页面，
	// 所以三件套都要下，只写 Cache-Control 不够。
	header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	header.Set("Pragma", "no-cache")
	header.Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}
