package tools

import (
	"bufio"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"baton/internal/agent/tool"
)

const maxReadFileBytes = 8 * 1024 * 1024

func mapPathError(err error) tool.Result {
	if err == nil {
		return errResult("io_error", "未知错误", "")
	}
	message := err.Error()
	if strings.Contains(message, "超出工作区") {
		return errResult("outside_workspace", message, "只能访问工作区内的文件")
	}
	if os.IsNotExist(err) {
		return errResult("not_found", "文件或目录不存在", "请确认路径或使用 list_files/search_files 查找")
	}
	if os.IsPermission(err) {
		return errResult("permission_denied", "没有权限访问该路径", "")
	}
	return errResult("io_error", message, "")
}

func listFilesHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	rawPath, _ := tool.ArgString(args, "path")
	depth, ok := tool.ArgInt(args, "depth")
	if !ok || depth == 0 {
		depth = 1
	}
	if depth > 3 {
		depth = 3
	}
	dir, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return mapPathError(err)
	}
	if !info.IsDir() {
		return errResult("not_a_directory", "路径不是目录: "+rawPath, "读取文件请使用 read_file")
	}
	root, _ := workspaceRoot(env.Workspace)
	type queued struct {
		dir   string
		depth int
	}
	type entryOut struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}
	queue := []queued{{dir: dir, depth: 0}}
	entries := make([]entryOut, 0, 64)
	truncated := false
	for len(queue) > 0 && !truncated {
		if ctx.Err() != nil {
			return errResult("cancelled", "工具执行已取消", "")
		}
		current := queue[0]
		queue = queue[1:]
		dirEntries, readErr := os.ReadDir(current.dir)
		if readErr != nil {
			continue
		}
		sort.SliceStable(dirEntries, func(i, j int) bool {
			di, dj := dirEntries[i].IsDir(), dirEntries[j].IsDir()
			if di != dj {
				return di
			}
			return strings.ToLower(dirEntries[i].Name()) < strings.ToLower(dirEntries[j].Name())
		})
		for _, entry := range dirEntries {
			name := entry.Name()
			if entry.IsDir() && isIgnoredDir(name) {
				continue
			}
			full := filepath.Join(current.dir, name)
			if !insideRoot(root, resolveDeep(full)) {
				continue
			}
			kind := "file"
			size := int64(0)
			if entry.IsDir() {
				kind = "dir"
			} else if info, infoErr := entry.Info(); infoErr == nil {
				size = info.Size()
			}
			display := relDisplay(env.Workspace, full)
			if kind == "dir" {
				display += "/"
			}
			if len(entries) >= 500 {
				truncated = true
				break
			}
			entries = append(entries, entryOut{Path: display, Type: kind, Size: size})
			if kind == "dir" && current.depth+1 < depth {
				queue = append(queue, queued{dir: full, depth: current.depth + 1})
			}
		}
	}
	var b strings.Builder
	for _, entry := range entries {
		if entry.Type == "dir" {
			b.WriteString("d  " + entry.Path + "\n")
		} else {
			fmt.Fprintf(&b, "f  %s (%d bytes)\n", entry.Path, entry.Size)
		}
	}
	if b.Len() == 0 {
		b.WriteString("(empty directory)")
	}
	if truncated {
		b.WriteString("\n...[truncated at 500 entries]...")
	}
	summary := fmt.Sprintf("%d 项", len(entries))
	if truncated {
		summary += "（已截断）"
	}
	return tool.Result{OK: true, Data: map[string]any{"entries": entries, "truncated": truncated}, Render: strings.TrimRight(b.String(), "\n"), Summary: summary, Target: displayTarget(rawPath, ".")}
}

func displayTarget(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	return raw
}

func matchGlob(pattern, name string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	name = strings.ToLower(name)
	matched, err := filepath.Match(pattern, name)
	return err == nil && matched
}

func searchFilesHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	query, _ := tool.ArgString(args, "query")
	query = strings.TrimSpace(query)
	if query == "" {
		return errResult("invalid_args", "query 不能为空", "")
	}
	rawPath, _ := tool.ArgString(args, "path")
	maxResults, ok := tool.ArgInt(args, "maxResults")
	if !ok || maxResults <= 0 {
		maxResults = 50
	}
	if maxResults > 200 {
		maxResults = 200
	}
	start, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	if _, statErr := os.Stat(start); statErr != nil {
		return mapPathError(statErr)
	}
	root, _ := workspaceRoot(env.Workspace)
	isGlob := strings.ContainsAny(query, "*?[")
	lowerQuery := strings.ToLower(query)
	matches := make([]string, 0, 32)
	truncated := false
	walkErr := filepath.WalkDir(start, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == start {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if isIgnoredDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if !insideRoot(root, resolveDeep(path)) {
				return nil
			}
		}
		matched := false
		if isGlob {
			matched = matchGlob(query, name) || matchGlob(query, relDisplay(env.Workspace, path))
		} else {
			matched = strings.Contains(strings.ToLower(name), lowerQuery) || strings.Contains(strings.ToLower(relDisplay(env.Workspace, path)), lowerQuery)
		}
		if matched {
			if len(matches) >= maxResults {
				truncated = true
				return fs.SkipAll
			}
			matches = append(matches, relDisplay(env.Workspace, path))
		}
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return errResult("cancelled", "工具执行已取消", "")
	}
	sort.Strings(matches)
	render := "(no matches)"
	if len(matches) > 0 {
		render = strings.Join(matches, "\n")
	}
	if truncated {
		render += fmt.Sprintf("\n...[truncated at %d results]...", maxResults)
	}
	return tool.Result{
		OK: true, Data: map[string]any{"matches": matches, "truncated": truncated},
		Render: render, Summary: fmt.Sprintf("%d 个匹配", len(matches)),
	}
}

func searchContentHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	query, _ := tool.ArgString(args, "query")
	if strings.TrimSpace(query) == "" {
		return errResult("invalid_args", "query 不能为空", "")
	}
	rawPath, _ := tool.ArgString(args, "path")
	isRegex, _ := tool.ArgBool(args, "regex")
	caseSensitive, _ := tool.ArgBool(args, "caseSensitive")
	glob, _ := tool.ArgString(args, "glob")
	maxResults, ok := tool.ArgInt(args, "maxResults")
	if !ok || maxResults <= 0 {
		maxResults = 100
	}
	if maxResults > 300 {
		maxResults = 300
	}
	pattern := query
	if !isRegex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !caseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return errResult("invalid_args", "正则表达式不合法: "+err.Error(), "")
	}
	start, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	startInfo, err := os.Stat(start)
	if err != nil {
		return mapPathError(err)
	}
	var files []string
	if startInfo.IsDir() {
		walkErr := filepath.WalkDir(start, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if path == start {
				return nil
			}
			name := entry.Name()
			if entry.IsDir() {
				if isIgnoredDir(name) {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if walkErr != nil && ctx.Err() != nil {
			return errResult("cancelled", "工具执行已取消", "")
		}
	} else {
		files = []string{start}
	}
	results := make([]string, 0, 64)
	truncated := false
	for _, file := range files {
		if ctx.Err() != nil {
			return errResult("cancelled", "工具执行已取消", "")
		}
		rel := relDisplay(env.Workspace, file)
		if strings.TrimSpace(glob) != "" {
			patternGlob := strings.ReplaceAll(glob, "\\", "/")
			matched := matchGlob(patternGlob, filepath.Base(rel))
			if strings.Contains(patternGlob, "/") {
				matched = matched || matchGlob(patternGlob, rel)
			}
			if !matched {
				continue
			}
		}
		info, infoErr := os.Stat(file)
		if infoErr != nil || info.IsDir() || info.Size() > 2*1024*1024 {
			continue
		}
		raw, readErr := os.ReadFile(file)
		if readErr != nil || containsNUL(raw, 8192) {
			continue
		}
		scanner := bufio.NewScanner(strings.NewReader(string(raw)))
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSuffix(scanner.Text(), "\r")
			if !re.MatchString(line) {
				continue
			}
			if len(results) >= maxResults {
				truncated = true
				break
			}
			trimmed := strings.TrimSpace(line)
			if len([]rune(trimmed)) > 240 {
				trimmed = string([]rune(trimmed)[:240]) + "…"
			}
			results = append(results, fmt.Sprintf("%s:%d: %s", rel, lineNo, trimmed))
		}
		if truncated {
			break
		}
	}
	render := "(no matches)"
	if len(results) > 0 {
		render = strings.Join(results, "\n")
	}
	if truncated {
		render += fmt.Sprintf("\n...[truncated at %d matches]...", maxResults)
	}
	return tool.Result{
		OK: true, Data: map[string]any{"matches": results, "truncated": truncated},
		Render: render, Summary: fmt.Sprintf("%d 处匹配", len(results)),
	}
}

func readFileHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	rawPath, _ := tool.ArgString(args, "path")
	if strings.TrimSpace(rawPath) == "" {
		return errResult("invalid_args", "path 不能为空", "")
	}
	offset, hasOffset := tool.ArgInt(args, "offset")
	if !hasOffset || offset == 0 {
		offset = 1
	}
	if offset < 1 {
		return errResult("invalid_args", "offset 必须 >= 1", "")
	}
	limit, hasLimit := tool.ArgInt(args, "limit")
	if !hasLimit || limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	path, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return mapPathError(err)
	}
	if info.IsDir() {
		return errResult("is_directory", "路径是目录，不能按文件读取: "+rawPath, "目录请使用 list_files")
	}
	if info.Size() > maxReadFileBytes {
		return errResult("file_too_large", fmt.Sprintf("文件过大（%d bytes，上限 %d）", info.Size(), maxReadFileBytes), "请使用 search_content 查找片段，或拆分文件")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return mapPathError(err)
	}
	if containsNUL(raw, 8192) {
		return errResult("binary_file", "文件看起来是二进制，不能按文本读取", "")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := []string{}
	if text != "" {
		trimmed := strings.TrimSuffix(text, "\n")
		lines = strings.Split(trimmed, "\n")
	}
	total := len(lines)
	if total == 0 {
		if offset > 1 {
			return errResult("offset_out_of_range", fmt.Sprintf("offset %d 超出范围", offset), "文件为空")
		}
		return tool.Result{OK: true, Data: map[string]any{"lines": "", "totalLines": 0, "truncated": false}, Render: "(empty file)", Summary: "0 行（共 0 行）"}
	}
	if offset > total {
		return errResult("offset_out_of_range", fmt.Sprintf("offset %d 超出范围", offset), fmt.Sprintf("文件共 %d 行", total))
	}
	start := offset - 1
	end := start + limit
	if end > total {
		end = total
	}
	width := len(strconv.Itoa(total))
	var b strings.Builder
	for index := start; index < end; index++ {
		fmt.Fprintf(&b, "%*d\t%s\n", width, index+1, lines[index])
	}
	truncated := end < total
	summary := fmt.Sprintf("%d 行（共 %d 行）", end-start, total)
	if truncated {
		summary += "，可继续分页"
	}
	return tool.Result{
		OK:     true,
		Data:   map[string]any{"path": relDisplay(env.Workspace, path), "offset": offset, "limit": limit, "totalLines": total, "truncated": truncated},
		Render: strings.TrimRight(b.String(), "\n"), Summary: summary,
	}
}

func lineNumbersOf(content, needle string) []int {
	var out []int
	index := 0
	for {
		pos := strings.Index(content[index:], needle)
		if pos < 0 {
			break
		}
		absolute := index + pos
		out = append(out, strings.Count(content[:absolute], "\n")+1)
		index = absolute + len(needle)
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func editFileHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	rawPath, _ := tool.ArgString(args, "path")
	oldText, hasOld := tool.ArgString(args, "old")
	newText, hasNew := tool.ArgString(args, "new")
	if strings.TrimSpace(rawPath) == "" || !hasOld || !hasNew {
		return errResult("invalid_args", "path/old/new 均为必填字符串", "")
	}
	if oldText == "" {
		return errResult("invalid_args", "old 不能为空", "请提供要替换的原文片段")
	}
	path, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return mapPathError(err)
	}
	if info.IsDir() {
		return errResult("is_directory", "路径是目录，不能编辑", "")
	}
	if expectedMtime, hasMtime := tool.ArgInt(args, "ifMtime"); hasMtime && expectedMtime > 0 {
		if info.ModTime().UnixMilli() != int64(expectedMtime) {
			return errResult("conflict", "文件在读取后被修改（mtime 不匹配）", fmt.Sprintf("当前 mtime 为 %d，请重新读取后再编辑", info.ModTime().UnixMilli()))
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return mapPathError(err)
	}
	if containsNUL(raw, 8192) {
		return errResult("binary_file", "文件看起来是二进制，不能编辑", "")
	}
	content := string(raw)
	crlf := strings.Contains(content, "\r\n")
	oldCandidate := oldText
	newCandidate := newText
	if crlf {
		oldCandidate = strings.ReplaceAll(strings.ReplaceAll(oldText, "\r\n", "\n"), "\n", "\r\n")
		newCandidate = strings.ReplaceAll(strings.ReplaceAll(newText, "\r\n", "\n"), "\n", "\r\n")
	}
	count := strings.Count(content, oldCandidate)
	if count == 0 {
		return errResult("no_match", "未找到要替换的原文", "old 必须与文件内容完全一致（含空白和缩进）；请先 read_file 确认")
	}
	if count > 1 {
		lines := lineNumbersOf(content, oldCandidate)
		lineText := make([]string, 0, len(lines))
		for _, line := range lines {
			lineText = append(lineText, strconv.Itoa(line))
		}
		return errResult("ambiguous_match", fmt.Sprintf("old 在文件中出现 %d 次（行 %s）", count, strings.Join(lineText, ", ")), "请提供更多上下文使匹配唯一")
	}
	updated := strings.Replace(content, oldCandidate, newCandidate, 1)
	if err := atomicWriteFile(path, []byte(updated), expectedPerm(path)); err != nil {
		return mapPathError(err)
	}
	rel := relDisplay(env.Workspace, path)
	return tool.Result{
		OK: true, Data: map[string]any{"path": rel, "replacements": 1, "bytes": len(updated)},
		Render: fmt.Sprintf("已修改 %s（1 处替换，%d bytes）", rel, len(updated)), Summary: "1 处替换",
	}
}

func writeFileHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	rawPath, _ := tool.ArgString(args, "path")
	content, hasContent := tool.ArgString(args, "content")
	if strings.TrimSpace(rawPath) == "" || !hasContent {
		return errResult("invalid_args", "path 与 content 必填", "")
	}
	overwrite, _ := tool.ArgBool(args, "overwrite")
	path, err := securePath(env.Workspace, rawPath)
	if err != nil {
		return mapPathError(err)
	}
	if info, statErr := os.Stat(path); statErr == nil {
		if info.IsDir() {
			return errResult("is_directory", "路径是目录，不能写入", "")
		}
		if !overwrite {
			return errResult("file_exists", "文件已存在: "+rawPath, "修改已有文件优先用 edit_file/apply_patch；整文件覆写请设置 overwrite=true")
		}
	}
	if err := atomicWriteFile(path, []byte(content), expectedPerm(path)); err != nil {
		return mapPathError(err)
	}
	rel := relDisplay(env.Workspace, path)
	return tool.Result{
		OK: true, Data: map[string]any{"path": rel, "bytes": len(content)},
		Render: fmt.Sprintf("已写入 %s（%d bytes）", rel, len(content)), Summary: fmt.Sprintf("写入 %d bytes", len(content)),
	}
}

// RegisterFiles 注册文件/搜索类工具。
func RegisterFiles(reg *tool.Registry) error {
	tools := []tool.Tool{
		{
			Name: "list_files", Description: "列出工作区内某个目录的文件和子目录（跳过 .git/node_modules 等忽略目录）。",
			Parameters: objectSchema(map[string]any{
				"path":  stringProp("相对工作区的目录路径，默认工作区根目录"),
				"depth": intRangeProp("递归深度 1–3，默认 1", 1, 3),
			}),
			ReadOnly: true, ConcurrencySafe: true, Timeout: 15 * time.Second,
			Handler: listFilesHandler,
		},
		{
			Name: "search_files", Description: "按文件名/路径查找文件（子串不区分大小写；query 含 * ? [ 时按 glob 匹配）。",
			Parameters: objectSchema(map[string]any{
				"query":      stringProp("文件名子串或 glob 模式"),
				"path":       stringProp("限定目录（相对工作区），默认为整个工作区"),
				"maxResults": intRangeProp("最多返回数量 1–200，默认 50", 1, 200),
			}, "query"),
			ReadOnly: true, ConcurrencySafe: true, Timeout: 20 * time.Second,
			Handler: searchFilesHandler,
		},
		{
			Name: "search_content", Description: "在文件内容中搜索匹配行，返回 路径:行号: 文本；query 默认按字面量、不区分大小写。",
			Parameters: objectSchema(map[string]any{
				"query":         stringProp("要搜索的文本或正则"),
				"path":          stringProp("限定目录或文件（相对工作区），默认整个工作区"),
				"regex":         boolProp("true 时把 query 当作正则表达式"),
				"caseSensitive": boolProp("true 时区分大小写"),
				"glob":          stringProp("文件名过滤（如 *.go）"),
				"maxResults":    intRangeProp("最多匹配行数 1–300，默认 100", 1, 300),
			}, "query"),
			ReadOnly: true, ConcurrencySafe: true, Timeout: 30 * time.Second,
			Handler: searchContentHandler,
		},
		{
			Name: "read_file", Description: "按行范围读取工作区内文本文件（带行号）；必须分页读取大文件。",
			Parameters: objectSchema(map[string]any{
				"path":   stringProp("相对工作区的文件路径"),
				"offset": intProp("起始行号（1-based），默认 1"),
				"limit":  intRangeProp("最多读取行数 1–1000，默认 200", 1, 1000),
			}, "path"),
			ReadOnly: true, ConcurrencySafe: true, Timeout: 15 * time.Second,
			Handler: readFileHandler,
		},
		{
			Name: "edit_file", Description: "精确替换文件中的一段文本（old 必须在文件中唯一出现）；适合小改动。",
			Parameters: objectSchema(map[string]any{
				"path":    stringProp("相对工作区的文件路径"),
				"old":     stringProp("要替换的原文（必须唯一匹配，含空白/缩进）"),
				"new":     stringProp("替换后的文本"),
				"ifMtime": intProp("可选：读取时的 mtime 毫秒值，用于冲突检测"),
			}, "path", "old", "new"),
			ReadOnly: false, ConcurrencySafe: false, Timeout: 15 * time.Second,
			Handler: editFileHandler,
		},
		{
			Name: "write_file", Description: "新建文件或整文件覆写（覆写已有文件必须显式传 overwrite=true）。",
			Parameters: objectSchema(map[string]any{
				"path":      stringProp("相对工作区的文件路径"),
				"content":   stringProp("完整文件内容"),
				"overwrite": boolProp("覆盖已有文件时设为 true"),
			}, "path", "content"),
			ReadOnly: false, ConcurrencySafe: false, Timeout: 15 * time.Second,
			Handler: writeFileHandler,
		},
	}
	for _, item := range tools {
		if err := reg.Register(item); err != nil {
			return err
		}
	}
	return nil
}
