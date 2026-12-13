package server

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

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
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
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

	header := w.Header()
	if mime, ok := mimeByExt[strings.ToLower(filepath.Ext(target))]; ok {
		header.Set("Content-Type", mime)
	} else {
		header.Set("Content-Type", "application/octet-stream")
	}
	// WebView2 对 127.0.0.1 的空缓存偶有残留：改了前端却看到旧页面，
	// 所以三件套都要下，只写 Cache-Control 不够。
	header.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	header.Set("Pragma", "no-cache")
	header.Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return true
	}
	_, _ = w.Write(body)
	return true
}
