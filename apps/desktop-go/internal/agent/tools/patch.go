package tools

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"baton/internal/agent/tool"
)

type patchOp struct {
	kind     string // add | delete | update
	path     string
	addLines []string
	hunks    [][]string
}

type patchHunk struct {
	lines []string
}

func parsePatch(raw string) ([]patchOp, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	// 去掉首尾空行，但保留正文行的相对位置
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return nil, fmt.Errorf("patch 为空")
	}
	lines = lines[start:end]
	if strings.TrimSpace(lines[0]) != "*** Begin Patch" {
		return nil, fmt.Errorf("patch 必须以 *** Begin Patch 开头")
	}
	if strings.TrimSpace(lines[len(lines)-1]) != "*** End Patch" {
		return nil, fmt.Errorf("patch 必须以 *** End Patch 结尾")
	}
	body := lines[1 : len(lines)-1]
	ops := make([]patchOp, 0, 4)
	index := 0
	for index < len(body) {
		header := strings.TrimSpace(body[index])
		switch {
		case strings.HasPrefix(header, "*** Add File:"):
			path := strings.TrimSpace(strings.TrimPrefix(header, "*** Add File:"))
			if path == "" {
				return nil, fmt.Errorf("Add File 缺少路径")
			}
			op := patchOp{kind: "add", path: path}
			index++
			for index < len(body) && !strings.HasPrefix(strings.TrimSpace(body[index]), "*** ") {
				line := body[index]
				if line == "" {
					op.addLines = append(op.addLines, "")
				} else if strings.HasPrefix(line, "+") {
					op.addLines = append(op.addLines, line[1:])
				} else {
					return nil, fmt.Errorf("Add File(%s) 第 %d 行必须以 + 开头", path, index+1)
				}
				index++
			}
			ops = append(ops, op)
		case strings.HasPrefix(header, "*** Delete File:"):
			path := strings.TrimSpace(strings.TrimPrefix(header, "*** Delete File:"))
			if path == "" {
				return nil, fmt.Errorf("Delete File 缺少路径")
			}
			ops = append(ops, patchOp{kind: "delete", path: path})
			index++
		case strings.HasPrefix(header, "*** Update File:"):
			path := strings.TrimSpace(strings.TrimPrefix(header, "*** Update File:"))
			if path == "" {
				return nil, fmt.Errorf("Update File 缺少路径")
			}
			op := patchOp{kind: "update", path: path}
			index++
			current := patchHunk{}
			flush := func() {
				if len(current.lines) > 0 {
					op.hunks = append(op.hunks, current.lines)
					current = patchHunk{}
				}
			}
			for index < len(body) && !strings.HasPrefix(strings.TrimSpace(body[index]), "*** ") {
				line := body[index]
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "@@") {
					flush()
					index++
					continue
				}
				if trimmed == "*** End of File" {
					index++
					continue
				}
				if line == "" {
					// 容忍模型把空上下文行写成空串
					current.lines = append(current.lines, " ")
					index++
					continue
				}
				switch line[0] {
				case ' ', '-', '+':
					current.lines = append(current.lines, line)
				default:
					return nil, fmt.Errorf("Update File(%s) 第 %d 行前缀非法（只允许 空格/+/-/@@）", path, index+1)
				}
				index++
			}
			flush()
			if len(op.hunks) == 0 {
				return nil, fmt.Errorf("Update File(%s) 没有任何 hunk", path)
			}
			ops = append(ops, op)
		default:
			return nil, fmt.Errorf("无法识别的补丁指令: %s", header)
		}
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("patch 不包含任何文件操作")
	}
	return ops, nil
}

func applyHunks(content string, hunks [][]string, fileLabel string) (string, error) {
	crlf := strings.Contains(content, "\r\n")
	working := strings.ReplaceAll(content, "\r\n", "\n")
	trailingNewline := strings.HasSuffix(working, "\n")
	var lines []string
	if working != "" {
		lines = strings.Split(strings.TrimSuffix(working, "\n"), "\n")
	}
	cursor := 0
	for hunkIndex, hunk := range hunks {
		oldLines := make([]string, 0, len(hunk))
		newLines := make([]string, 0, len(hunk))
		hasChange := false
		for _, line := range hunk {
			if line == "" {
				continue
			}
			switch line[0] {
			case ' ':
				oldLines = append(oldLines, line[1:])
				newLines = append(newLines, line[1:])
			case '-':
				oldLines = append(oldLines, line[1:])
				hasChange = true
			case '+':
				newLines = append(newLines, line[1:])
				hasChange = true
			default:
				return "", fmt.Errorf("hunk 行前缀非法")
			}
			if line[0] == ' ' && len(line) > 1 {
				// 空白内容已按原样保留
			}
		}
		if !hasChange {
			return "", fmt.Errorf("%s 第 %d 个 hunk 没有 -/+ 变更", fileLabel, hunkIndex+1)
		}
		matchAt := -1
		if len(oldLines) == 0 {
			matchAt = cursor
			if matchAt > len(lines) {
				matchAt = len(lines)
			}
		} else {
			for pos := cursor; pos+len(oldLines) <= len(lines); pos++ {
				matched := true
				for offset := range oldLines {
					if lines[pos+offset] != oldLines[offset] {
						matched = false
						break
					}
				}
				if matched {
					matchAt = pos
					break
				}
			}
		}
		if matchAt < 0 {
			return "", fmt.Errorf("%s 第 %d 个 hunk 未匹配到原文（请重新 read_file 后生成精确补丁）", fileLabel, hunkIndex+1)
		}
		tail := append([]string{}, lines[matchAt+len(oldLines):]...)
		lines = append(lines[:matchAt], append(append([]string{}, newLines...), tail...)...)
		cursor = matchAt + len(newLines)
	}
	result := strings.Join(lines, "\n")
	if len(lines) > 0 && trailingNewline {
		result += "\n"
	}
	if len(lines) > 0 && !trailingNewline && content == "" {
		result += "\n"
	}
	if crlf {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	return result, nil
}

func applyPatchHandler(ctx context.Context, args map[string]any, env tool.Env) tool.Result {
	patchText, _ := tool.ArgString(args, "patch")
	if strings.TrimSpace(patchText) == "" {
		return errResult("invalid_args", "patch 不能为空", "使用 *** Begin Patch ... *** End Patch 格式")
	}
	ops, err := parsePatch(patchText)
	if err != nil {
		return errResult("invalid_patch", err.Error(), "补丁格式：*** Begin Patch / *** Add|Update|Delete File: <path> / hunks / *** End Patch")
	}

	type fileState struct {
		abs     string
		rel     string
		existed bool
		data    []byte
		perm    os.FileMode
	}
	original := map[string]*fileState{}
	order := make([]string, 0, len(ops))
	getState := func(op patchOp) (*fileState, error) {
		abs, pathErr := securePath(env.Workspace, op.path)
		if pathErr != nil {
			return nil, pathErr
		}
		if existing, ok := original[abs]; ok {
			return existing, nil
		}
		state := &fileState{abs: abs, rel: relDisplay(env.Workspace, abs), perm: 0o644}
		if info, statErr := os.Stat(abs); statErr == nil {
			if info.IsDir() {
				return nil, fmt.Errorf("路径是目录: %s", op.path)
			}
			raw, readErr := os.ReadFile(abs)
			if readErr != nil {
				return nil, readErr
			}
			state.existed = true
			state.data = raw
			state.perm = info.Mode().Perm()
		} else if !os.IsNotExist(statErr) {
			return nil, statErr
		}
		original[abs] = state
		order = append(order, abs)
		return state, nil
	}

	// 先在内存中计算所有文件的最终内容，任何校验失败都不写盘（避免半写）。
	type change struct {
		state  *fileState
		action string // write | delete
	}
	changes := make([]change, 0, len(ops))
	desired := map[string]*fileState{} // 记录当前内存态（同一文件多次操作）
	for _, op := range ops {
		if ctx.Err() != nil {
			return errResult("cancelled", "工具执行已取消", "")
		}
		state, stateErr := getState(op)
		if stateErr != nil {
			if strings.Contains(stateErr.Error(), "超出工作区") {
				return errResult("outside_workspace", stateErr.Error(), "只能修改工作区内的文件")
			}
			return errResult("io_error", stateErr.Error(), "")
		}
		current := desired[state.abs]
		if current == nil {
			current = &fileState{abs: state.abs, rel: state.rel, existed: state.existed, data: append([]byte(nil), state.data...), perm: state.perm}
			desired[state.abs] = current
		}
		switch op.kind {
		case "add":
			if current.existed || len(current.data) > 0 {
				return errResult("patch_failed", "Add File 目标已存在: "+op.path, "如需修改已有文件请使用 Update File")
			}
			content := strings.Join(op.addLines, "\n")
			if len(op.addLines) > 0 {
				content += "\n"
			}
			current.data = []byte(content)
			current.existed = true
		case "delete":
			if !current.existed && len(current.data) == 0 {
				return errResult("patch_failed", "Delete File 目标不存在: "+op.path, "")
			}
			current.data = nil
			current.existed = false
		case "update":
			if !current.existed && len(current.data) == 0 {
				return errResult("patch_failed", "Update File 目标不存在: "+op.path, "新建文件请使用 Add File")
			}
			updated, applyErr := applyHunks(string(current.data), op.hunks, op.path)
			if applyErr != nil {
				return errResult("patch_failed", applyErr.Error(), "补丁未应用；请重新读取文件内容并生成上下文完全一致的 hunk")
			}
			current.data = []byte(updated)
			current.existed = true
		}
	}
	for _, abs := range order {
		orig := original[abs]
		final := desired[abs]
		if orig == nil || final == nil {
			continue
		}
		if !final.existed && len(final.data) == 0 {
			if !orig.existed {
				continue // Add 后又 Delete，净效果为不存在
			}
			changes = append(changes, change{state: final, action: "delete"})
			continue
		}
		changes = append(changes, change{state: final, action: "write"})
	}

	// 提交并记录回滚信息
	type rollback struct {
		path    string
		existed bool
		data    []byte
		perm    os.FileMode
	}
	applied := make([]map[string]any, 0, len(changes))
	done := make([]rollback, 0, len(changes))
	rollbackAll := func() {
		for index := len(done) - 1; index >= 0; index-- {
			item := done[index]
			if item.existed {
				_ = atomicWriteFile(item.path, item.data, item.perm)
			} else {
				_ = os.Remove(item.path)
			}
		}
	}
	for _, item := range changes {
		orig := original[item.state.abs]
		if orig == nil {
			continue
		}
		var writeErr error
		if item.action == "delete" {
			writeErr = os.Remove(item.state.abs)
			if writeErr != nil && os.IsNotExist(writeErr) {
				writeErr = nil
			}
		} else {
			perm := orig.perm
			if perm == 0 {
				perm = 0o644
			}
			writeErr = atomicWriteFile(item.state.abs, item.state.data, perm)
		}
		if writeErr != nil {
			rollbackAll()
			return errResult("io_error", "写入失败，已回滚已修改文件: "+writeErr.Error(), "")
		}
		done = append(done, rollback{path: item.state.abs, existed: orig.existed, data: orig.data, perm: orig.perm})
		opName := "modify"
		if item.action == "delete" {
			opName = "delete"
		} else if !orig.existed {
			opName = "add"
		}
		applied = append(applied, map[string]any{"op": opName, "path": item.state.rel})
	}
	var b strings.Builder
	b.WriteString("Applied patch:\n")
	for _, entry := range applied {
		fmt.Fprintf(&b, "- %s %s\n", entry["op"], entry["path"])
	}
	return tool.Result{
		OK: true, Data: map[string]any{"applied": applied, "filesChanged": len(applied)},
		Render: strings.TrimRight(b.String(), "\n"), Summary: fmt.Sprintf("%d 个文件", len(applied)),
	}
}

func registerPatch(reg *tool.Registry) error {
	return reg.Register(tool.Tool{
		Name: "apply_patch", Description: "用结构化补丁一次修改多个文件（推荐的主要编辑方式）。格式：*** Begin Patch ... *** End Patch，包含 *** Add File/*** Update File/*** Delete File；Update 的 hunk 行前缀为空格(上下文)、-(删除)、+(新增)，可用 @@ 分隔多个 hunk。",
		Parameters: objectSchema(map[string]any{
			"patch": stringProp("完整补丁文本（*** Begin Patch 到 *** End Patch）"),
		}, "patch"),
		ReadOnly: false, ConcurrencySafe: false, Timeout: 15 * time.Second,
		Handler: applyPatchHandler,
	})
}
