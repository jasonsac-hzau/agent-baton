package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"baton/internal/shared/codes"
)

// 工作区文件读写（GET/PUT /api/v1/fs/*）。三个硬要求：
//
//  1. 路径必须落在工作区根内——`..`、符号链接、盘符切换都要拦；
//  2. 单层列目录，不递归、不建索引；
//  3. 写入必须带 ifMtime，否则会静默覆盖 agent 刚改过的文件。
const (
	fsMaxReadBytes  = 2 * 1024 * 1024
	fsMaxWriteBytes = 4 * 1024 * 1024
	fsMaxRawBytes   = 32 * 1024 * 1024
	fsSniffBytes    = 512
)

// 目录里出现这些名字一律不展示，避免把几万个文件塞进树。
var fsIgnored = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	".next": true, "target": true, ".cache": true, ".turbo": true,
}

// 走 /fs/raw 直接回流的类型；其余一律走 /fs/read 的文本链路。
var binaryMIME = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp", ".bmp": "image/bmp",
	".ico": "image/x-icon", ".avif": "image/avif", ".svg": "image/svg+xml",
	".pdf": "application/pdf",
	".mp4": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".wav": "audio/wav",
}

type fsEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Type  string `json:"type"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Ext   string `json:"ext"`
}

// ensureInside 解析相对路径并做双重校验：字面路径在根内 + realpath 也在根内。
// 目标不存在时（新建文件）退化为校验父目录。
func ensureInside(root, rel string) (string, bool) {
	base, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	target, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	if target != base && !strings.HasPrefix(target, base+string(filepath.Separator)) {
		return "", false
	}

	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", false
	}
	if realTarget, evalErr := filepath.EvalSymlinks(target); evalErr == nil {
		if realTarget != realBase && !strings.HasPrefix(realTarget, realBase+string(filepath.Separator)) {
			return "", false
		}
		return target, true
	}
	realParent, parentErr := filepath.EvalSymlinks(filepath.Dir(target))
	if parentErr != nil {
		return "", false
	}
	if realParent != realBase && !strings.HasPrefix(realParent, realBase+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

func (s *Server) handleFs(w http.ResponseWriter, r *http.Request, u *url.URL) bool {
	const prefix = "/api/v1/fs/"
	if !strings.HasPrefix(u.Path, prefix) {
		return false
	}
	action := strings.TrimPrefix(u.Path, prefix)

	root, err := s.resolveWorkspace(u)
	if err != nil {
		writeCodedError(w, err)
		return true
	}

	rel := strings.ReplaceAll(u.Query().Get("path"), "\\", "/")
	rel = strings.TrimLeft(rel, "/")

	target, inside := ensureInside(root, rel)
	if !inside {
		writeErrorStatus(w, http.StatusForbidden, codes.Usage, "路径越界或不可访问", nil)
		return true
	}

	switch {
	case action == "list" && r.Method == http.MethodGet:
		s.listDir(w, root, rel, target)
	case action == "read" && r.Method == http.MethodGet:
		s.readText(w, root, rel, target)
	case action == "raw" && r.Method == http.MethodGet:
		s.sendRaw(w, target)
	case action == "stat" && r.Method == http.MethodGet:
		s.statFile(w, target)
	case action == "write" && r.Method == http.MethodPut:
		s.writeText(w, root, target, r)
	default:
		writeErrorStatus(w, http.StatusNotFound, codes.Usage, "未知的文件接口："+action, nil)
	}
	return true
}

func (s *Server) listDir(w http.ResponseWriter, root, rel, target string) {
	dirents, err := os.ReadDir(target)
	if err != nil {
		writeError(w, codes.Internal, "读目录失败", map[string]any{"path": rel, "reason": err.Error()})
		return
	}

	entries := make([]fsEntry, 0, len(dirents))
	for _, dirent := range dirents {
		if fsIgnored[dirent.Name()] {
			continue
		}
		info, statErr := dirent.Info()
		if statErr != nil {
			continue
		}
		isDir := info.IsDir()
		name := dirent.Name()
		entryPath := name
		if rel != "" {
			entryPath = rel + "/" + name
		}
		entry := fsEntry{Name: name, Path: entryPath, Type: "file", Size: info.Size(), Mtime: info.ModTime().UnixMilli()}
		if isDir {
			entry.Type = "dir"
			entry.Size = 0
			entry.Ext = ""
		} else {
			entry.Ext = strings.ToLower(filepath.Ext(name))
		}
		entries = append(entries, entry)
	}

	// 目录在前，同类按名称不区分大小写——与 VSCode 的排序一致
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "root": root, "path": rel, "entries": entries})
}

func (s *Server) readText(w http.ResponseWriter, root, rel, target string) {
	info, err := os.Stat(target)
	if err != nil {
		writeError(w, codes.Internal, "读文件失败", map[string]any{"path": rel, "reason": err.Error()})
		return
	}
	if info.IsDir() {
		writeError(w, codes.Usage, "目标是目录，不能读取为文件", nil)
		return
	}
	mtime := info.ModTime().UnixMilli()
	if info.Size() > fsMaxReadBytes {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": "too-large", "size": info.Size(), "mtime": mtime})
		return
	}

	// 图片/PDF 在 NUL 探测之前分流：它们必然是二进制，但对前端是「可预览」
	ext := strings.ToLower(filepath.Ext(target))
	if mime, ok := binaryMIME[ext]; ok {
		kind := "media"
		switch {
		case mime == "application/pdf":
			kind = "pdf"
		case strings.HasPrefix(mime, "image/"):
			kind = "image"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "kind": kind, "size": info.Size(), "mtime": mtime, "mime": mime, "ext": ext,
		})
		return
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		writeError(w, codes.Internal, "读文件失败", map[string]any{"path": rel, "reason": err.Error()})
		return
	}
	head := raw
	if len(head) > fsSniffBytes {
		head = head[:fsSniffBytes]
	}
	if bytes.IndexByte(head, 0) >= 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": "binary", "size": info.Size(), "mtime": mtime})
		return
	}
	if !utf8.Valid(raw) || bytes.ContainsRune(raw, '\uFFFD') {
		// 非 UTF-8（GBK 等）：能看不能改，避免把编码问题带进保存链路
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "kind": "binary", "size": info.Size(), "mtime": mtime, "reason": "非 UTF-8 编码",
		})
		return
	}

	text := string(raw)
	lines := 0
	if len(text) > 0 {
		lines = strings.Count(text, "\n") + 1
	}
	eol := "lf"
	if strings.Contains(text, "\r\n") {
		eol = "crlf"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "kind": "text", "root": root, "path": rel,
		"size": info.Size(), "mtime": mtime, "text": text, "lines": lines, "eol": eol,
	})
}

// sendRaw 是二进制回流。前端必须用 fetch + blob URL 加载：
// 鉴权走 Authorization 头，`<img src>` / `<iframe src>` 带不了头。
func (s *Server) sendRaw(w http.ResponseWriter, target string) {
	info, err := os.Stat(target)
	if err != nil {
		writeError(w, codes.Internal, "读文件失败", map[string]any{"reason": err.Error()})
		return
	}
	if info.IsDir() {
		writeError(w, codes.Usage, "目标是目录，不能按文件读取", nil)
		return
	}
	if info.Size() > fsMaxRawBytes {
		writeErrorStatus(w, http.StatusRequestEntityTooLarge, codes.Usage, "文件超过 32 MB", nil)
		return
	}

	mime, ok := binaryMIME[strings.ToLower(filepath.Ext(target))]
	if !ok {
		mime = "application/octet-stream"
	}
	header := w.Header()
	header.Set("Content-Type", mime)
	header.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	header.Set("Cache-Control", "no-store")
	// SVG 可能内嵌脚本：即便前端用 img 加载，也在响应侧把能力收窄
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	file, err := os.Open(target)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = io.Copy(w, file)
}

func (s *Server) statFile(w http.ResponseWriter, target string) {
	info, err := os.Stat(target)
	if err != nil {
		writeError(w, codes.Internal, "读文件失败", map[string]any{"reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "size": info.Size(), "mtime": info.ModTime().UnixMilli(), "dir": info.IsDir(),
	})
}

func (s *Server) writeText(w http.ResponseWriter, root, target string, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	var body struct {
		Text    *string  `json:"text"`
		IfMtime *float64 `json:"ifMtime"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, fsMaxWriteBytes))
	if err := decoder.Decode(&body); err != nil {
		writeError(w, codes.Usage, "请求体不是合法 JSON", nil)
		return
	}
	if body.Text == nil {
		writeError(w, codes.Usage, "text 必须是字符串", nil)
		return
	}
	content := *body.Text
	if len(content) > fsMaxWriteBytes {
		writeErrorStatus(w, http.StatusRequestEntityTooLarge, codes.Usage, "内容超过 4194304 字节", nil)
		return
	}

	if before, statErr := os.Stat(target); statErr == nil {
		// 已存在的文件必须带版本号：不带就等于允许静默覆盖 agent 刚改的内容
		if body.IfMtime == nil || absDiff(before.ModTime().UnixMilli(), *body.IfMtime) > 1 {
			current, _ := os.ReadFile(target)
			writeJSON(w, http.StatusConflict, map[string]any{
				"ok": false,
				"error": map[string]any{
					"code":    codes.FileStale,
					"message": "文件已被外部修改或缺少版本号，未写入",
				},
				"current": map[string]any{"text": string(current), "mtime": before.ModTime().UnixMilli()},
			})
			return
		}
	}

	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		writeError(w, codes.Internal, "写入失败", map[string]any{"reason": err.Error()})
		return
	}
	after, err := os.Stat(target)
	if err != nil {
		writeError(w, codes.Internal, "写入后取状态失败", map[string]any{"reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "root": root, "mtime": after.ModTime().UnixMilli(), "size": after.Size(),
	})
}

// absDiff 返回 |a-b|；mtime 容差是 ±1ms（文件系统精度）。
func absDiff(a int64, b float64) float64 {
	diff := float64(a) - b
	if diff < 0 {
		return -diff
	}
	return diff
}
