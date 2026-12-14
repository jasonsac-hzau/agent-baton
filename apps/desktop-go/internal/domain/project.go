package domain

import (
	"path/filepath"
	"strings"
)

// NormalizeRoot 统一项目根表示：绝对路径 + POSIX 分隔符 + 盘符小写。
//
// 三工具各有一套有损的目录编码（WorkBuddy 把 `/` 压成 `-`，dsh 再加 `--…--`），
// 而 `C:\a` 与 `c:/a` 必须被当成同一个项目，所以比较前统一成这一种形态。
func NormalizeRoot(input string) string {
	absolute, err := filepath.Abs(input)
	if err != nil {
		absolute = input
	}
	posix := strings.ReplaceAll(absolute, string(filepath.Separator), "/")
	if len(posix) > 2 && posix[1] == ':' && posix[2] == '/' {
		posix = strings.ToLower(posix[:1]) + posix[2:]
	}
	return posix
}

// ToRelativePosix 把绝对路径转成相对项目根的 POSIX 路径；不在项目内返回空串。
//
// 返回空串而不是 nil：调用方（workbuddy 的 mod 目标）会退化成文件名，
// 用一个「零值即无意义」的字符串比双返回值更好读。
func ToRelativePosix(root, target string) string {
	rel, err := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(target))
	if err != nil {
		return ""
	}
	rel = strings.ReplaceAll(rel, string(filepath.Separator), "/")
	if rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
		return ""
	}
	return rel
}

// ProjectName 取路径最后一段，用于工作区别名。
func ProjectName(root string) string {
	trimmed := strings.TrimRight(strings.ReplaceAll(root, "\\", "/"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 {
		return root
	}
	return parts[len(parts)-1]
}
