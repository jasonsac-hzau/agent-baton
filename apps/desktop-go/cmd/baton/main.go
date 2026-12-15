// Command baton 是 Baton 的入口：`baton serve` 起内嵌服务，
// `baton workspace …` 管理工作区。桌面壳（Wails）在 B6 接入，届时同一个
// 二进制在无参数时直接开窗口。
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"baton/internal/server"
)

// readyPrefix 是桌面壳解析端口的约定，不要改这一行（Node 版同名常量）。
const readyPrefix = "BATON_READY port="

const usage = `用法：
  baton serve [--port 7788|0] [--root <目录>] [--ui-dir <目录>]
  baton workspace scan
`

func main() {
	args := os.Args[1:]
	// 无参数 = 桌面模式（双击 exe 的主路径）；有参数才走 CLI
	if len(args) == 0 {
		if err := runDesktop(); err != nil {
			fmt.Fprintf(os.Stderr, "桌面壳启动失败：%v\n", err)
			os.Exit(3)
		}
		return
	}
	// CLI 模式：成品用 -H windowsgui 链接，必须自己把输出接回父控制台
	attachParentConsole()
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	switch args[0] {
	case "serve":
		if err := serve(args[1:]); err != nil {
			fmt.Fprintf(os.Stderr, "启动失败：%v\n", err)
			os.Exit(3)
		}
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "未知命令：%s\n\n%s", args[0], usage)
		os.Exit(2)
	}
}

func serve(argv []string) error {
	port := 7788
	root, _ := os.Getwd()
	uiDir := ""

	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--port":
			i++
			if i >= len(argv) {
				return fmt.Errorf("--port 缺少取值")
			}
			if _, err := fmt.Sscanf(argv[i], "%d", &port); err != nil || port < 0 || port > 65535 {
				return fmt.Errorf("--port 必须是 0–65535 的整数（0 表示自动分配）")
			}
		case "--root":
			i++
			if i >= len(argv) {
				return fmt.Errorf("--root 缺少取值")
			}
			root = argv[i]
		case "--ui-dir":
			i++
			if i >= len(argv) {
				return fmt.Errorf("--ui-dir 缺少取值")
			}
			uiDir = argv[i]
		default:
			return fmt.Errorf("未知参数：%s", argv[i])
		}
	}

	if uiDir == "" {
		// 源码树里跑（go run / 普通 build）：直接读 apps/ui，改前端不必重编。
		// 找不到源码目录就留空，交给内嵌 FS（release 形态）。
		if dir := defaultUIDir(); isDir(dir) {
			uiDir = dir
		}
	}

	srv, err := server.Start(server.Options{
		Port:  port,
		Token: os.Getenv("BATON_TOKEN"),
		Root:  root,
		UIDir: uiDir,
	})
	if err != nil {
		return err
	}

	// 机器可读行放最前，壳只需要这一行
	fmt.Printf("%s%d\n", readyPrefix, srv.Port)
	fmt.Printf("Baton 控制台已启动\n  地址：%s\n  项目：%s\n  按 Ctrl+C 停止\n", srv.URL, root)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	return srv.Close()
}

// isDir 判断路径是否为目录。
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// defaultUIDir 从二进制位置反推仓库内的前端产物目录（apps/ui/dist）。
// 优先 dist（tsc 产出），其次源码目录（仅在旧布局下存在）。
//
// 开发态二进制在 apps/desktop-go/ 下（go run / go build），上一级就是 apps/，
// 所以 `../ui` 成立；安装后由壳显式传 --ui-dir 或走 embed，不会用到这里。
func defaultUIDir() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "ui"),
			filepath.Join(dir, "..", "ui"),
			filepath.Join(dir, "..", "..", "apps", "ui", "dist"),
			filepath.Join(dir, "..", "..", "apps", "ui"),
		)
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(wd, "apps", "ui", "dist"),
			filepath.Join(wd, "apps", "ui"),
			filepath.Join(wd, "..", "ui"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return "ui"
}
