// Package workspace 负责「目录 → 是不是工作区、哪个工具碰过它」。
//
// 两级判定（WORKSPACE.md）：
//
//	L0 目录内标记文件（.baton / .workbuddy / AGENTS.md…）——快路径与展示信号
//	L1 会话产物里记录的 cwd —— 唯一可靠的归属判据（路径编码都是有损的）
package workspace

import (
	"os"
	"path/filepath"
	"strings"
)

// Normalize 统一路径表示：绝对路径 → 解析符号链接（失败保留原值）→ 正斜杠 → 去尾斜杠。
//
// 三个工具写盘时的路径形态各不相同：盘符大小写、正反斜杠、尾斜杠。
// 比较前必须统一，否则同一目录会被当成两个工作区。
func Normalize(input string) string {
	absolute, err := filepath.Abs(input)
	if err != nil {
		absolute = input
	}
	real := absolute
	if resolved, evalErr := filepath.EvalSymlinks(absolute); evalErr == nil {
		real = resolved
	}
	forward := strings.ReplaceAll(real, "\\", "/")
	if len(forward) > 1 {
		forward = strings.TrimRight(forward, "/")
		if forward == "" {
			forward = "/"
		}
	}
	return forward
}

// Key 是比较用的键：Windows 文件系统大小写不敏感，注册表查重必须忽略大小写。
func Key(input string) string { return strings.ToLower(Normalize(input)) }

// Name 取目录名（展示用别名）；根目录回退到完整路径。
func Name(path string) string {
	parts := strings.Split(Normalize(path), "/")
	filled := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			filled = append(filled, part)
		}
	}
	if len(filled) == 0 {
		return path
	}
	return filled[len(filled)-1]
}

// Markers 是目录内标记文件的扫描结果。
type Markers struct {
	// Managed 表示该目录已被 Baton 纳管（存在 .baton）
	Managed bool `json:"managed"`
	// Tools 是存在痕迹的工具
	Tools []string `json:"tools"`
	// Conventions 是存在的约定文件（其他 agent 会读）
	Conventions []string `json:"conventions"`
	IsGitRepo   bool     `json:"isGitRepo"`
}

var toolMarkers = []struct{ label, path string }{
	{"baton", ".baton"},
	{"workbuddy", ".workbuddy"},
	{"claude", ".claude"},
	{"dsh", ".dsh"},
	{"datalens", ".datalens"},
}

var conventionMarkers = []struct{ label, path string }{
	{"AGENTS.md", "AGENTS.md"},
	{"CLAUDE.md", "CLAUDE.md"},
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ScanMarkers 只回答「哪个工具碰过这个目录」，不回答「哪些会话属于它」。
// 实测反例：有会话但零标记的目录存在，所以它只能当快路径与展示信号。
func ScanMarkers(dir string) Markers {
	tools := make([]string, 0, len(toolMarkers))
	for _, spec := range toolMarkers {
		if exists(filepath.Join(dir, spec.path)) {
			tools = append(tools, spec.label)
		}
	}
	conventions := make([]string, 0, len(conventionMarkers))
	for _, spec := range conventionMarkers {
		if exists(filepath.Join(dir, spec.path)) {
			conventions = append(conventions, spec.label)
		}
	}
	managed := false
	for _, tool := range tools {
		if tool == "baton" {
			managed = true
		}
	}
	return Markers{
		Managed:     managed,
		Tools:       tools,
		Conventions: conventions,
		IsGitRepo:   exists(filepath.Join(dir, ".git")),
	}
}

// IsDir 判断路径存在且是目录。
func IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
