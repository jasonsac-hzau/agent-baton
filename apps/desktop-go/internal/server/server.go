// Package server 是 Baton 的数据面：内嵌 HTTP 服务，只监听 127.0.0.1。
//
// 设计要点（见 docs/40-decisions/DECISIONS.md ADR-029）：
//   - 窗口 URL 指向本服务，而不是 Wails 自带 asset server —— 前端所有
//     `fetch('/api/v1/...')` 相对路径因此一行不用改，也不需要 CORS。
//   - 端口允许 0（系统分配）：Wails 侧要拿到真实端口才能拼 URL，所以
//     Start 返回后才可以建窗口。
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"baton/internal/shared/codes"
)

// Version 是产品版本，与 package.json 一致；前端只显示，不参与判定。
const Version = "0.1.0"

const codeUsage = codes.Usage

// Options 是启动参数。
type Options struct {
	// Port 为 0 时由系统分配（桌面壳用这个，避免固定端口被占）。
	Port int
	// Token 为空时随机生成；BATON_TOKEN 可固定它。
	Token string
	// Root 是缺省工作区（`?workspace=` 缺失时的兜底）。
	Root string
	// UIDir 是前端资源目录；dev 读磁盘，release 读 embed。
	UIDir string
}

// Server 持有运行中的服务；业务体格挂在嵌入的 *Service 上（handler 直接调用）。
type Server struct {
	*Service
	Port  int
	Token string
	URL   string
	Root  string
	UIDir string

	httpSrv *http.Server
	once    sync.Once
}

// Start 绑定端口并开始服务。返回时端口已是真实值。
func Start(opts Options) (*Server, error) {
	token := opts.Token
	if token == "" {
		generated, err := NewToken()
		if err != nil {
			return nil, err
		}
		token = generated
	}

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return nil, fmt.Errorf("监听端口失败: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port

	s := &Server{
		Service: NewService(opts.Root),
		Port:    port,
		Token:   token,
		URL:     fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token),
		Root:    opts.Root,
		UIDir:   opts.UIDir,
	}
	s.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if serveErr := s.httpSrv.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// 端口被占用之外的服务错误没有恢复路径，记录后退出由上层决定
			fmt.Printf("服务异常退出: %v\n", serveErr)
		}
	}()
	return s, nil
}

// Close 停服务；可重复调用。
func (s *Server) Close() error {
	var err error
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = s.httpSrv.Shutdown(ctx)
	})
	return err
}

// handle 是唯一入口：Host 校验 → 静态资源 → 鉴权 → 端点分发。
//
// 顺序不能调换：Host 校验必须在最前（否则 DNS rebinding 请求能读到静态资源），
// 而 /health 要在鉴权之前（桌面壳靠它判断服务是否就绪，此时还没有 token）。
func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	parsed, err := url.ParseRequestURI(r.URL.RequestURI())
	if err != nil {
		writeError(w, codeUsage, "请求路径不合法", nil)
		return
	}
	if !HostAllowed(r.Host, s.Port) {
		// 与 Node 版一致：Host 不被允许是 403，而 token 无效是 401——两者共用
		// BATON_E_AUTH，所以状态码必须显式给，不能靠码去映射。
		writeErrorStatus(w, http.StatusForbidden, codes.Auth, "Host 不被允许", nil)
		return
	}

	if !strings.HasPrefix(parsed.Path, "/api/") {
		if s.serveUI(parsed.Path, w, r) {
			return
		}
		writeErrorStatus(w, http.StatusNotFound, codeUsage, "资源不存在", nil)
		return
	}

	if parsed.Path == "/api/v1/health" {
		s.handleHealth(w, r, parsed)
		return
	}

	if !BearerOK(r.Header.Get("Authorization"), s.Token) {
		writeError(w, codes.Auth, "token 无效", nil)
		return
	}

	if s.handleAPI(w, r, parsed) {
		return
	}
	writeErrorStatus(w, http.StatusNotFound, codeUsage, "接口不存在", nil)
}

// healthBody 与 Node 版一致；`dispatch` 字段随 CLI 派发一起删除（API.md §2.1）。
type healthBody struct {
	OK        bool   `json:"ok"`
	Version   string `json:"version"`
	Workspace string `json:"workspace"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request, u *url.URL) {
	if r.Method != http.MethodGet {
		writeError(w, codeUsage, "只支持 GET", nil)
		return
	}
	writeJSON(w, http.StatusOK, healthBody{OK: true, Version: Version, Workspace: s.workspace(u)})
}

// workspace 解析 `?workspace=`；后续 B3/B4 的读视图都走它。
//
// TODO(B3): 接注册表（~/.baton/workspaces.json）+ 目录存在性校验，
// 现在只做「有就用、没有就用 Root」的最小实现。
func (s *Server) workspace(u *url.URL) string {
	if raw := u.Query().Get("workspace"); raw != "" {
		return raw
	}
	return s.Root
}
