//go:build !windows

package main

// attachParentConsole 在非 Windows 平台是空操作：终端本来就继承标准输出。
func attachParentConsole() {}
