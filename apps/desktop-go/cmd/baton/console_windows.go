//go:build windows

package main

import (
	"os"
	"syscall"
)

// attachParentConsole 把 CLI 模式的输出接回启动它的控制台。
//
// 为什么需要它：成品是单个 baton.exe，用 `-H windowsgui` 链接（双击不弹黑框）。
// 但同一个二进制也承担 `baton serve` —— 若不加这一步，在终端里跑会「什么都不打印」，
// 因为 windowsgui 进程默认没有控制台句柄。
//
// 从资源管理器双击时没有父控制台，AttachConsole 失败，此时保持无输出即可。
func attachParentConsole() {
	// 已经有有效标准输出（终端 / 管道 / 重定向）：不要抢占，否则 `baton serve | head`
	// 会把输出写到控制台而不是管道——实测踩过，表现为「命令什么都不打印」。
	if os.Stdout != nil && os.Stdout.Fd() != 0 && os.Stdout.Fd() != ^uintptr(0) {
		return
	}

	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	attachConsole := kernel32.NewProc("AttachConsole")
	const attachParentProcess = ^uintptr(0) // (DWORD)-1

	if ok, _, _ := attachConsole.Call(attachParentProcess); ok == 0 {
		return
	}
	// 附着之后要重新打开 CONOUT$：原有的 0/1/2 句柄仍然指向无效设备
	if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
	}
}
