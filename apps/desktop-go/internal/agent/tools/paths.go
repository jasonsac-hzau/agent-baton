package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ignoredDirs 是遍历/搜索时跳过的目录（与文件面板保持一致，并补充常见产物目录）。
var ignoredDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true, ".next": true,
	"target": true, ".cache": true, ".turbo": true, ".venv": true, "venv": true,
	"__pycache__": true, ".idea": true, ".DS_Store": true, ".baton": true,
}

func isIgnoredDir(name string) bool { return ignoredDirs[name] }

// workspaceRoot 返回规范化后的工作区真实根目录。
func workspaceRoot(workspace string) (string, error) {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return "", fmt.Errorf("workspace 为空")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	if real, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		return filepath.Clean(real), nil
	}
	return filepath.Clean(abs), nil
}

func insideRoot(root, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	rel, err := filepath.Rel(root, target)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
		return true
	}
	if runtime.GOOS == "windows" {
		lowerRoot := strings.ToLower(root)
		lowerTarget := strings.ToLower(target)
		sep := string(os.PathSeparator)
		return lowerTarget == lowerRoot || strings.HasPrefix(lowerTarget, strings.TrimRight(lowerRoot, sep)+sep)
	}
	return false
}

// resolveDeep 解析路径最深的已存在前缀（处理符号链接/junction），再拼回不存在的后缀。
func resolveDeep(path string) string {
	path = filepath.Clean(path)
	missing := make([]string, 0, 4)
	current := path
	for {
		if real, err := filepath.EvalSymlinks(current); err == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				real = filepath.Join(real, missing[index])
			}
			return filepath.Clean(real)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path)
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// securePath 把相对/绝对路径解析到工作区根内；穿越、越界符号链接一律拒绝。
func securePath(workspace, raw string) (string, error) {
	root, err := workspaceRoot(workspace)
	if err != nil {
		return "", err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return root, nil
	}
	candidate := filepath.FromSlash(raw)
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	// Windows 下盘符大小写/斜杠先 Clean；先做字面根内校验（允许工作区根本身是符号链接）。
	absCandidate, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	absCandidate = filepath.Clean(absCandidate)
	lexicalInside := insideRoot(root, absCandidate)
	if !lexicalInside {
		// 工作区可能通过符号链接访问：再按 workspace 原路径的绝对形式比较一次
		rawRoot, _ := filepath.Abs(workspace)
		if realRoot, evalErr := filepath.EvalSymlinks(rawRoot); evalErr == nil && insideRoot(filepath.Clean(realRoot), absCandidate) {
			lexicalInside = true
		}
	}
	if !lexicalInside {
		return "", fmt.Errorf("路径超出工作区范围: %s", raw)
	}
	resolved := resolveDeep(absCandidate)
	if !insideRoot(root, resolved) {
		return "", fmt.Errorf("路径解析后超出工作区范围（符号链接/链接点）: %s", raw)
	}
	return resolved, nil
}

// relDisplay 返回相对工作区的正斜杠路径（用于输出/摘要，避免暴露本机绝对路径）。
func relDisplay(workspace, abs string) string {
	root, err := workspaceRoot(workspace)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

// atomicWriteFile 同目录临时文件 + rename 原子写。
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".baton-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// expectedPerm 保留已有文件权限；新建默认 0644。
func expectedPerm(path string) os.FileMode {
	if info, err := os.Stat(path); err == nil {
		return info.Mode().Perm()
	}
	return 0o644
}

func containsNUL(data []byte, limit int) bool {
	if len(data) > limit {
		data = data[:limit]
	}
	for _, b := range data {
		if b == 0 {
			return true
		}
	}
	return false
}
