//go:build !assets

// Package assets 的桩实现：不带 `-tags assets` 时，二进制里没有前端资源。
//
// 这样「克隆下来直接 go build」永远能过——正式发布用
// `npm run build:desktop`（先复制前端，再带 tag 编译）。
package assets

import "io/fs"

// UI 返回 nil 表示前端未内嵌；服务端会退化成一条说明页。
func UI() fs.FS { return nil }
