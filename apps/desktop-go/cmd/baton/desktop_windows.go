//go:build windows

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"baton/internal/server"
	"baton/internal/wire"
)

// runDesktop 是桌面壳入口：先起内嵌 HTTP 服务拿到真实端口与随机 token，
// 再让窗口指向它。
//
// 为什么不用 Wails 自带的 asset server：前端所有请求都是 `fetch('/api/v1/...')`
// 相对路径，走同一个 origin 就不需要 CORS，也不必给 fetch 加 token 头改写逻辑。
// 代价是静态资源由我们自己的 handler 提供（dev 读磁盘，release 读 embed），
// 但那份代码在 B2 就有了，且 /health 与 API 同源，调试更直观。
func runDesktop() error {
	wire.Register()

	root := os.Getenv("BATON_ROOT")
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("取当前目录失败: %w", err)
		}
		root = wd
	}
	// 空字符串 = 用内嵌前端（单 exe 形态）；设了环境变量才读磁盘，便于改前端即时生效
	uiDir := os.Getenv("BATON_UI_DIR")

	srv, err := server.Start(server.Options{
		Port:  0, // 系统分配：避免固定端口被占导致「窗口打开但连不上」
		Token: os.Getenv("BATON_TOKEN"),
		Root:  root,
		UIDir: uiDir,
	})
	if err != nil {
		return err
	}

	var win *application.WebviewWindow
	quitting := false

	app := application.New(application.Options{
		Name:        "Baton",
		Description: "多智能体控制台",
		Windows: application.WindowsOptions{
			// 关掉「最后一个窗口关闭即退出」：托盘常驻是本应用的默认形态
			DisableQuitOnLastWindowClosed: true,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.baton.agent-baton",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				// 重复双击：把已存在的窗口拉到前台，而不是再起一个（再起会占用第二份端口与 token）
				if win != nil {
					win.UnMinimise()
					win.Show()
					win.Focus()
				}
			},
		},
		OnShutdown: func() { _ = srv.Close() },
	})

	win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Baton",
		Width:            1280,
		Height:           860,
		MinWidth:         900,
		MinHeight:        600,
		URL:              srv.URL,
		BackgroundColour: application.RGBA{Red: 30, Green: 31, Blue: 34, Alpha: 255},
	})

	// 关窗只隐藏：托盘图标与服务都保留，Ctrl+Shift+B 或托盘菜单再唤出
	win.OnWindowEvent(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if quitting {
			return
		}
		event.Cancel()
		win.Hide()
	})

	toggle := func() {
		if win.IsVisible() {
			win.Hide()
			return
		}
		win.UnMinimise()
		win.Show()
		win.Focus()
	}

	tray := app.SystemTray.New()
	tray.SetTooltip("Baton · 多智能体控制台")
	if icon, iconErr := trayIcon(); iconErr == nil {
		tray.SetIcon(icon)
	} else {
		fmt.Fprintf(os.Stderr, "托盘图标生成失败：%v\n", iconErr)
	}

	menu := app.NewMenu()
	menu.Add("显示窗口").OnClick(func(*application.Context) { win.UnMinimise(); win.Show(); win.Focus() })
	menu.Add("隐藏窗口").OnClick(func(*application.Context) { win.Hide() })
	menu.AddSeparator()
	menu.Add("退出 Baton").OnClick(func(*application.Context) {
		quitting = true
		app.Quit()
	})
	tray.SetMenu(menu)
	tray.OnClick(toggle)

	// 快捷键可能被其它应用占用：失败只告警，不阻断启动（与 Tauri 版一致）
	if shortcutErr := app.GlobalShortcut.Register("Ctrl+Shift+B", toggle); shortcutErr != nil {
		fmt.Fprintf(os.Stderr, "全局快捷键注册失败（可能被占用）：%v\n", shortcutErr)
	}

	fmt.Printf("Baton 桌面壳已启动\n  地址：%s\n  项目：%s\n  前端：%s\n", srv.URL, root, uiDir)
	return app.Run()
}

// trayIcon 在运行时画一个 32×32 的图标，而不是把二进制图片塞进仓库。
//
// 托盘图标必须是位图（Wails 在 Windows 上会解码成 HICON）；这里用标准库画一个
// 圆角方块 + 白色竖条，配色与界面 accent 一致，改色只需改一个常量。
func trayIcon() ([]byte, error) {
	const size = 32
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	accent := color.RGBA{R: 0x35, G: 0x74, B: 0xF0, A: 0xFF}
	white := color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// 圆角：四角各留 6px 半径的圆弧
			const radius = 6
			if (x < radius && y < radius && (radius-x)*(radius-x)+(radius-y)*(radius-y) > radius*radius) ||
				(x >= size-radius && y < radius && (x-(size-radius-1))*(x-(size-radius-1))+(radius-y)*(radius-y) > radius*radius) ||
				(x < radius && y >= size-radius && (radius-x)*(radius-x)+(y-(size-radius-1))*(y-(size-radius-1)) > radius*radius) ||
				(x >= size-radius && y >= size-radius && (x-(size-radius-1))*(x-(size-radius-1))+(y-(size-radius-1))*(y-(size-radius-1)) > radius*radius) {
				continue
			}
			img.Set(x, y, accent)
		}
	}
	// 中间一道白色竖条 + 一点缺口，远看像一条「接力棒」
	for y := 8; y < 24; y++ {
		for x := 13; x < 19; x++ {
			img.Set(x, y, white)
		}
	}

	buffer := &bytes.Buffer{}
	if err := png.Encode(buffer, img); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
