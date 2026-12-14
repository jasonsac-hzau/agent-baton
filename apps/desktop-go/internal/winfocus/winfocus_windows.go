//go:build windows

// Package winfocus 把目标智能体的桌面窗口切到前台。
//
// 与 Node 版的差别：那边 spawn `plugins/workbuddy-uia/main.py`（Python + uiautomation），
// 这里直接用 Win32 API，零外部运行时。匹配规则与插件逐条对齐：
//   - 精确 exe 名优先（区分同名窗口：浏览器标签标题里也可能出现 WorkBuddy）
//   - 再按窗口标题兜底，但必须排除 chrome / msedge 进程
package winfocus

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Spec 是一个可聚焦目标的匹配规则。
type Spec struct {
	Exe  string // 精确 exe 名（小写比较）
	Hint string // 窗口标题兜底关键字
}

// Agents 是白名单：只接受这三种，不接受任意进程名——否则这就是个
// 「远程激活任意窗口」的接口。
var Agents = map[string]Spec{
	"workbuddy": {Exe: "workbuddy-app.exe", Hint: "WorkBuddy"},
	"dsh":       {Exe: "deepseek harness.exe", Hint: "DeepSeek"},
	"datalens":  {Exe: "datalens.exe", Hint: "DataLens"},
}

// ErrNotFound 表示目标窗口没开；调用方据此返回 404 而不是 500。
var ErrNotFound = fmt.Errorf("未找到目标窗口")

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procEnumWindows                = user32.NewProc("EnumWindows")
	procGetWindowTextW             = user32.NewProc("GetWindowTextW")
	procGetClassNameW              = user32.NewProc("GetClassNameW")
	procIsWindowVisible            = user32.NewProc("IsWindowVisible")
	procIsIconic                   = user32.NewProc("IsIconic")
	procShowWindow                 = user32.NewProc("ShowWindow")
	procSetForegroundWindow        = user32.NewProc("SetForegroundWindow")
	procGetForegroundWindow        = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessID   = user32.NewProc("GetWindowThreadProcessId")
	procFlashWindowEx              = user32.NewProc("FlashWindowEx")
	procGetWindowRect              = user32.NewProc("GetWindowRect")
	procAttachThreadInput          = user32.NewProc("AttachThreadInput")
	procGetCurrentThreadID         = kernel32.NewProc("GetCurrentThreadId")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
)

const (
	processQueryLimitedInformation = 0x1000
	swRestore                      = 9
	flashwStop                     = 0x00000000
	flashwAll                      = 0x00000003
	flashwTimer                    = 0x00000004
	minWidthPx                     = 120
	minHeightPx                    = 40
)

type rect struct{ Left, Top, Right, Bottom int32 }

type flashInfo struct {
	Size    uint32
	Hwnd    windows.Handle
	Flags   uint32
	Count   uint32
	Timeout uint32
}

func windowText(hwnd windows.Handle) string {
	buf := make([]uint16, 512)
	length, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if length == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:length])
}

func className(hwnd windows.Handle) string {
	buf := make([]uint16, 256)
	length, _, _ := procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if length == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:length])
}

func processID(hwnd windows.Handle) uint32 {
	var pid uint32
	procGetWindowThreadProcessID.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	return pid
}

// exeName 按进程号取可执行文件名。用于区分同名窗口（浏览器标题里也可能含 WorkBuddy）。
func exeName(pid uint32) string {
	handle, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer procCloseHandle.Call(handle)

	buf := make([]uint16, windows.MAX_PATH)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return ""
	}
	full := windows.UTF16ToString(buf[:size])
	if index := strings.LastIndexByte(full, '\\'); index >= 0 {
		return strings.ToLower(full[index+1:])
	}
	return strings.ToLower(full)
}

func visible(hwnd windows.Handle) bool {
	ok, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	if ok == 0 {
		return false
	}
	var box rect
	procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&box)))
	return (box.Right-box.Left) >= minWidthPx && (box.Bottom-box.Top) >= minHeightPx
}

// Find 找目标窗口：精确 exe 优先，标题兜底（排除浏览器进程）。返回句柄与标题。
func Find(agent string) (windows.Handle, string, error) {
	spec, ok := Agents[agent]
	if !ok {
		return 0, "", fmt.Errorf("未知的智能体 %s", agent)
	}

	var byExe, byName windows.Handle
	var byExeTitle, byNameTitle string

	callback := windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		handle := windows.Handle(hwnd)
		if !visible(handle) {
			return 1 // 继续枚举
		}
		title := windowText(handle)
		if title == "" {
			return 1
		}
		exe := exeName(processID(handle))
		switch {
		case exe == spec.Exe && byExe == 0:
			byExe, byExeTitle = handle, title
		case strings.Contains(title, spec.Hint) && className(handle) == "Chrome_WidgetWin_1" && byName == 0:
			// 浏览器标签页标题里也可能出现同名，排除掉浏览器进程
			if !strings.Contains(exe, "chrome") && !strings.Contains(exe, "msedge") {
				byName, byNameTitle = handle, title
			}
		}
		return 1
	})
	procEnumWindows.Call(callback, 0)

	if byExe != 0 {
		return byExe, byExeTitle, nil
	}
	if byName != 0 {
		return byName, byNameTitle, nil
	}
	return 0, "", ErrNotFound
}

// Activate 把窗口切到前台。返回 false 表示系统拒绝了前台化（已改为闪动提示）。
func Activate(hwnd windows.Handle) bool {
	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 {
		procShowWindow.Call(uintptr(hwnd), swRestore)
	}

	// 前台化限制：SetForegroundWindow 只对「当前前台线程」或刚获得输入权的进程生效。
	// 常见手法是 AttachThreadInput 到前台窗口的线程，否则第一次调用多半被系统静默拒绝。
	foreground, _, _ := procGetForegroundWindow.Call()
	if foreground != 0 {
		var foregroundPID uint32
		procGetWindowThreadProcessID.Call(foreground, uintptr(unsafe.Pointer(&foregroundPID)))
		foregroundThread, _, _ := procGetWindowThreadProcessID.Call(foreground, 0)
		currentThread, _, _ := procGetCurrentThreadID.Call()
		if foregroundThread != 0 && foregroundThread != currentThread {
			procAttachThreadInput.Call(currentThread, foregroundThread, 1)
			procSetForegroundWindow.Call(uintptr(hwnd))
			procAttachThreadInput.Call(currentThread, foregroundThread, 0)
		}
	}
	procSetForegroundWindow.Call(uintptr(hwnd))

	active, _, _ := procGetForegroundWindow.Call()
	if active == uintptr(hwnd) {
		return true
	}

	// 切不过去就闪一下任务栏：用户至少知道该看哪里
	info := flashInfo{Size: uint32(unsafe.Sizeof(flashInfo{})), Hwnd: hwnd, Flags: flashwAll | flashwTimer, Count: 3, Timeout: 0}
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&info)))
	return false
}

// Reset 是给测试与诊断留的占位（Windows 侧没有需要清理的状态）。
func Reset() { _ = flashwStop }
