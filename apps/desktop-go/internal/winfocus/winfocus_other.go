//go:build !windows

// Package winfocus 在非 Windows 平台上只提供「不可用」的实现。
//
// 为什么保留这个文件：Go 的 ./... 构建要求所有平台都能编译；
// 桌面壳本身也是 Windows 专用（Wails + WebView2），这里返回明确错误比编译失败更好排查。
package winfocus

import "fmt"

// Spec 是一个可聚焦目标的匹配规则。
type Spec struct {
	Exe  string
	Hint string
}

// Agents 是白名单。
var Agents = map[string]Spec{
	"workbuddy": {Exe: "workbuddy-app.exe", Hint: "WorkBuddy"},
	"dsh":       {Exe: "deepseek harness.exe", Hint: "DeepSeek"},
	"datalens":  {Exe: "datalens.exe", Hint: "DataLens"},
}

// ErrNotFound 表示目标窗口没开。
var ErrNotFound = fmt.Errorf("未找到目标窗口")

var errUnsupported = fmt.Errorf("窗口聚焦只支持 Windows")

// Find 在非 Windows 上一律返回「不支持」。
func Find(agent string) (uintptr, string, error) {
	if _, ok := Agents[agent]; !ok {
		return 0, "", fmt.Errorf("未知的智能体 %s", agent)
	}
	return 0, "", errUnsupported
}

// Activate 在非 Windows 上永远失败。
func Activate(_ uintptr) bool { return false }

// Reset 是空实现。
func Reset() {}
