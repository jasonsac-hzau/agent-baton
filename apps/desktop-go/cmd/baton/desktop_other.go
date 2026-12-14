//go:build !windows

package main

import "fmt"

// runDesktop 在非 Windows 平台上不可用。
//
// 桌面壳依赖 WebView2（Windows 专有），而内嵌服务本身是跨平台的；
// 这里返回明确错误而不是让 wails 的 linux 依赖把整个构建拖垮。
func runDesktop() error {
	return fmt.Errorf("桌面壳只支持 Windows；在其它平台请用 `baton serve`")
}
