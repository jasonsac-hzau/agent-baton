//go:build assets

// Package assets 把前端资源嵌进二进制，让成品是**单个 exe**。
//
// 只在 `go build -tags assets` 时编译本文件；配合 `scripts/build-ui-assets.mjs`
// 先把 apps/ui 复制到本目录的 ui/ 下（该目录被 .gitignore 忽略）。
package assets

import (
	"embed"
	"io/fs"
)

//go:embed all:ui
var embedded embed.FS

// UI 返回以 ui/ 为根的前端资源文件系统。
func UI() fs.FS {
	sub, err := fs.Sub(embedded, "ui")
	if err != nil {
		// 只可能在 embed 声明写错时发生，属于编译期就能发现的问题
		panic(err)
	}
	return sub
}
