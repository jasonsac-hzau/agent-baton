package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"baton/internal/agent/event"
	"baton/internal/harness"
	"baton/internal/shared/codes"
)

// 桌面端 Harness 事件流：仅监听 127.0.0.1 的随机端口 WebSocket 服务。
//
// 为什么不用 Wails AssetHandler 的 SSE：Windows 下 response writer 会缓冲到
// Finish 才交给 WebView2，增量响应无法到达。浏览器 `baton serve` 仍走 SSE；
// 桌面端在 Wails 壳里起一个 loopback WS 服务，前端用随机 token 订阅事件，
// 事件日志 + seq/since 负责重放与缺口修复（ADR-046）。
//
// 安全边界：
//   - 只绑定 127.0.0.1:0，不暴露外部网卡；
//   - 随机 256-bit token 经 WebSocket subprotocol 传递，不放 URL/query；
//   - 校验 Host（复用 HostAllowed）与 Origin 白名单；
//   - 每连接有界发送队列，慢消费者断开后由客户端带 since 重连续传。

const (
	harnessWSPath            = "/api/v1/harness/events/ws"
	harnessWSPingInterval    = 20 * time.Second
	harnessWSWriteTimeout    = 10 * time.Second
	harnessWSOutboundQueue   = 256
	harnessWSMaxConnections  = 16
	harnessWSReadLimit       = 64 << 10
	harnessWSProtocolVersion = "baton.v1"
	harnessWSTokenPrefix     = "baton.token."
)

type harnessWSClientMessage struct {
	Op        string `json:"op"`
	SessionID string `json:"sessionId"`
	Since     int64  `json:"since"`
}

type harnessWSServerMessage struct {
	Type      string       `json:"type"`
	SessionID string       `json:"sessionId,omitempty"`
	Event     *event.Event `json:"event,omitempty"`
	Message   string       `json:"message,omitempty"`
}

type harnessWSSubscription struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type harnessWSConn struct {
	server *HarnessStreamServer
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	outbound chan []byte

	mu   sync.Mutex
	subs map[string]*harnessWSSubscription
}

// HarnessStreamServer 是桌面端的本地 Harness 事件 WebSocket 服务。
type HarnessStreamServer struct {
	svc   *Service
	token string
	port  int
	ln    net.Listener
	http  *http.Server

	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	wg        sync.WaitGroup

	mu    sync.Mutex
	conns map[*harnessWSConn]struct{}
}

// StartHarnessStream 启动 127.0.0.1 随机端口的事件流服务，并把地址/token
// 注入 Service 供桌面前端通过同源 /api/v1/harness/stream-info 获取。
func StartHarnessStream(svc *Service) (*HarnessStreamServer, error) {
	if svc == nil || svc.Agent == nil || svc.Agent.Store == nil {
		return nil, errors.New("Harness agent 未初始化")
	}
	token, err := NewToken()
	if err != nil {
		return nil, fmt.Errorf("生成事件流 token 失败：%w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("监听本地事件流端口失败：%w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	h := &HarnessStreamServer{
		svc: svc, token: token, port: port, ln: ln,
		ctx: ctx, cancel: cancel,
		conns: map[*harnessWSConn]struct{}{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(harnessWSPath, h.handleWebSocket)
	h.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	svc.HarnessStreamInfo = func() (string, string) {
		return fmt.Sprintf("ws://127.0.0.1:%d%s", port, harnessWSPath), token
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		if serveErr := h.http.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "事件流服务异常退出: %v\n", serveErr)
		}
	}()
	return h, nil
}

// URL 返回前端应连接的 ws:// 地址。
func (h *HarnessStreamServer) URL() string {
	return fmt.Sprintf("ws://127.0.0.1:%d%s", h.port, harnessWSPath)
}

// Token 返回握手用随机 token。
func (h *HarnessStreamServer) Token() string { return h.token }

// Close 停止监听并关闭所有活跃连接；可重复调用。
func (h *HarnessStreamServer) Close() error {
	var err error
	h.closeOnce.Do(func() {
		h.cancel()
		h.mu.Lock()
		conns := make([]*harnessWSConn, 0, len(h.conns))
		for c := range h.conns {
			conns = append(conns, c)
		}
		h.mu.Unlock()
		for _, c := range conns {
			c.cancel()
			_ = c.ws.CloseNow()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if shutdownErr := h.http.Shutdown(ctx); shutdownErr != nil {
			_ = h.http.Close()
			err = shutdownErr
		}
		_ = h.ln.Close()
		h.wg.Wait()
	})
	return err
}

func (h *HarnessStreamServer) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != harnessWSPath {
		http.NotFound(w, r)
		return
	}
	if !HostAllowed(r.Host, h.port) {
		http.Error(w, "host not allowed", http.StatusForbidden)
		return
	}
	if !harnessWSOriginAllowed(r, h.port) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	offers := parseSubprotocols(r.Header.Values("Sec-WebSocket-Protocol"))
	if !harnessWSAuthOK(offers, h.token) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !hasSubprotocol(offers, harnessWSProtocolVersion) {
		http.Error(w, "subprotocol required", http.StatusBadRequest)
		return
	}

	h.mu.Lock()
	full := len(h.conns) >= harnessWSMaxConnections
	h.mu.Unlock()
	if full {
		http.Error(w, "too many connections", http.StatusServiceUnavailable)
		return
	}

	// Origin/Host/token 已在上面校验，底层跳过它自己的 Origin 检查（WebView 页面
	// Origin 是 http://wails.localhost，而 WS 地址是 127.0.0.1:<port>）。
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{harnessWSProtocolVersion},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(harnessWSReadLimit)

	ctx, cancel := context.WithCancel(h.ctx)
	conn := &harnessWSConn{
		server: h, ws: ws, ctx: ctx, cancel: cancel,
		done:     make(chan struct{}),
		outbound: make(chan []byte, harnessWSOutboundQueue),
		subs:     map[string]*harnessWSSubscription{},
	}
	h.mu.Lock()
	h.conns[conn] = struct{}{}
	h.mu.Unlock()

	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		conn.serve()
	}()
}

func (c *harnessWSConn) serve() {
	go c.writeLoop()
	c.readLoop()
	c.shutdown()
	<-c.done
}

func (c *harnessWSConn) shutdown() {
	c.cancel()
	c.mu.Lock()
	subs := make([]*harnessWSSubscription, 0, len(c.subs))
	for _, sub := range c.subs {
		subs = append(subs, sub)
	}
	c.subs = map[string]*harnessWSSubscription{}
	c.mu.Unlock()
	for _, sub := range subs {
		sub.cancel()
	}
	c.server.mu.Lock()
	delete(c.server.conns, c)
	c.server.mu.Unlock()
}

func (c *harnessWSConn) writeLoop() {
	defer close(c.done)
	ticker := time.NewTicker(harnessWSPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			_ = c.ws.Close(websocket.StatusNormalClosure, "")
			return
		case payload := <-c.outbound:
			ctx, cancel := context.WithTimeout(c.ctx, harnessWSWriteTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, payload)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.ctx, harnessWSWriteTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *harnessWSConn) readLoop() {
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg harnessWSClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			c.sendError("", "消息格式不合法")
			continue
		}
		switch msg.Op {
		case "subscribe":
			c.handleSubscribe(msg)
		case "unsubscribe":
			c.handleUnsubscribe(strings.TrimSpace(msg.SessionID))
		default:
			c.sendError(msg.SessionID, "未知操作")
		}
	}
}

func (c *harnessWSConn) enqueue(frame []byte) bool {
	select {
	case <-c.ctx.Done():
		return false
	case c.outbound <- frame:
		return true
	default:
		// 慢消费者：断开连接，让客户端带 since 重连后从事件日志重放补齐。
		c.cancel()
		return false
	}
}

func (c *harnessWSConn) sendError(sessionID, message string) {
	raw, err := json.Marshal(harnessWSServerMessage{Type: "error", SessionID: sessionID, Message: message})
	if err != nil {
		return
	}
	c.enqueue(raw)
}

func (c *harnessWSConn) sendEvent(sessionID string, item event.Event) bool {
	raw, err := json.Marshal(harnessWSServerMessage{Type: "event", SessionID: sessionID, Event: &item})
	if err != nil {
		return true
	}
	return c.enqueue(raw)
}

func (c *harnessWSConn) handleSubscribe(msg harnessWSClientMessage) {
	sessionID := strings.TrimSpace(msg.SessionID)
	if sessionID == "" {
		c.sendError("", "sessionId 不能为空")
		return
	}
	if _, err := harness.Load(sessionID); err != nil {
		if errors.Is(err, harness.ErrNotFound) {
			c.sendError(sessionID, "会话不存在")
		} else {
			c.sendError(sessionID, "读取 Harness 会话失败")
		}
		return
	}

	if sub := c.cancelSubscription(sessionID); sub != nil {
		<-sub.done
	}
	ch, unsubscribe := c.server.svc.Agent.Subscribe(sessionID)
	subCtx, cancel := context.WithCancel(c.ctx)
	sub := &harnessWSSubscription{cancel: cancel, done: make(chan struct{})}
	c.mu.Lock()
	c.subs[sessionID] = sub
	c.mu.Unlock()

	go func() {
		defer close(sub.done)
		defer unsubscribe()
		defer cancel()
		lastSent := msg.Since
		events, err := c.server.svc.Agent.Store.Read(sessionID)
		if err != nil {
			c.sendError(sessionID, "读取事件失败")
			return
		}
		for _, item := range events {
			if item.Seq <= lastSent {
				continue
			}
			if !c.sendEvent(sessionID, item) {
				return
			}
			lastSent = item.Seq
		}
		for {
			select {
			case <-subCtx.Done():
				return
			case item, ok := <-ch:
				if !ok {
					return
				}
				if item.Seq <= lastSent {
					continue
				}
				if !c.sendEvent(sessionID, item) {
					return
				}
				lastSent = item.Seq
			}
		}
	}()
}

func (c *harnessWSConn) cancelSubscription(sessionID string) *harnessWSSubscription {
	c.mu.Lock()
	sub := c.subs[sessionID]
	delete(c.subs, sessionID)
	c.mu.Unlock()
	if sub != nil {
		sub.cancel()
	}
	return sub
}

func (c *harnessWSConn) handleUnsubscribe(sessionID string) {
	if sessionID == "" {
		return
	}
	c.cancelSubscription(sessionID)
}

func parseSubprotocols(headers []string) []string {
	var out []string
	for _, header := range headers {
		for _, part := range strings.Split(header, ",") {
			if value := strings.TrimSpace(part); value != "" {
				out = append(out, value)
			}
		}
	}
	return out
}

func hasSubprotocol(offers []string, name string) bool {
	for _, offer := range offers {
		if offer == name {
			return true
		}
	}
	return false
}

func harnessWSAuthOK(offers []string, token string) bool {
	if token == "" {
		return false
	}
	expected := harnessWSTokenPrefix + token
	matched := false
	for _, offer := range offers {
		if subtle.ConstantTimeCompare([]byte(offer), []byte(expected)) == 1 {
			matched = true
		}
	}
	return matched
}

// harnessWSOriginAllowed 校验浏览器 Origin：允许 Wails WebView 页面与同端口
// 的 127.0.0.1/localhost 页面；空 Origin 仅用于非浏览器客户端（仍需 token）。
func harnessWSOriginAllowed(r *http.Request, port int) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch u.Scheme {
	case "http", "https", "wails":
	default:
		return false
	}
	if host == "wails.localhost" {
		return true
	}
	if host == "127.0.0.1" || host == "localhost" {
		return u.Port() == strconv.Itoa(port)
	}
	return false
}

// handleHarnessStreamInfo 是桌面端同源 GET：返回本地 WS 地址与临时 token。
// 浏览器 serve 未注入 HarnessStreamInfo 时返回 404，不影响 SSE 路径。
func (s *Server) handleHarnessStreamInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, codes.Usage, "只支持 GET", nil)
		return
	}
	if s.Service == nil || s.Service.HarnessStreamInfo == nil {
		writeErrorStatus(w, http.StatusNotFound, codes.Usage, "本地事件流只在桌面端可用", nil)
		return
	}
	wsURL, token := s.Service.HarnessStreamInfo()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": wsURL, "token": token})
}
