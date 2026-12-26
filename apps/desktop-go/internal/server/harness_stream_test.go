package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"baton/internal/agent/event"
	"baton/internal/agent/provider"
	"baton/internal/harness"
)

func startTestHarnessStream(t *testing.T, srv *Server) *HarnessStreamServer {
	t.Helper()
	h, err := StartHarnessStream(srv.Service)
	if err != nil {
		t.Fatalf("启动事件流服务失败: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func dialTestHarnessWS(t *testing.T, h *HarnessStreamServer, protocols []string, headers http.Header, host string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return websocket.Dial(ctx, h.URL(), &websocket.DialOptions{
		Subprotocols: protocols,
		HTTPHeader:   headers,
		Host:         host,
	})
}

func validHarnessWSProtocols(h *HarnessStreamServer) []string {
	return []string{"baton.v1", "baton.token." + h.Token()}
}

func sendTestWSMessage(t *testing.T, conn *websocket.Conn, msg harnessWSClientMessage) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("WS 发送失败: %v", err)
	}
}

func readTestWSMessage(conn *websocket.Conn, timeout time.Duration) (harnessWSServerMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return harnessWSServerMessage{}, err
	}
	var msg harnessWSServerMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return harnessWSServerMessage{}, err
	}
	return msg, nil
}

func TestHarnessStreamInfoEndpoint(t *testing.T) {
	srv, _ := setupAgentServer(t)
	h := startTestHarnessStream(t, srv)
	handler := NewAssetHandler(srv.Service, t.TempDir())

	req, _ := http.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/harness/stream-info", nil)
	rec := &statusRecorder{header: http.Header{}}
	handler.ServeHTTP(rec, req)
	if rec.status != http.StatusOK {
		t.Fatalf("stream-info 状态不符: %d %s", rec.status, rec.body.String())
	}
	var payload struct {
		OK    bool   `json:"ok"`
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &payload); err != nil {
		t.Fatalf("stream-info 解析失败: %v", err)
	}
	if !payload.OK || payload.URL != h.URL() || payload.Token != h.Token() {
		t.Fatalf("stream-info 内容不符: %#v (want %s)", payload, h.URL())
	}

	// 未注入回调（浏览器 serve / 非桌面）应 404。
	empty := NewAssetHandler(&Service{}, t.TempDir())
	rec2 := &statusRecorder{header: http.Header{}}
	empty.ServeHTTP(rec2, req.Clone(context.Background()))
	if rec2.status != http.StatusNotFound {
		t.Fatalf("未注入 stream-info 应 404，得到 %d %s", rec2.status, rec2.body.String())
	}
}

func TestHarnessStreamHandshakeAuth(t *testing.T) {
	srv, _ := setupAgentServer(t)
	h := startTestHarnessStream(t, srv)

	// 错误 token：握手返回 401。
	if conn, resp, err := dialTestHarnessWS(t, h, []string{"baton.v1", "baton.token.wrong"}, nil, ""); err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.Fatal("错误 token 不应握手成功")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误 token 应 401，得到 resp=%v err=%v", resp, err)
	}

	// 缺少版本子协议：400。
	if conn, resp, err := dialTestHarnessWS(t, h, []string{"baton.token." + h.Token()}, nil, ""); err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.Fatal("缺少 baton.v1 不应握手成功")
	} else if resp == nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("缺少版本子协议应 400，得到 resp=%v err=%v", resp, err)
	}

	// 非法 Origin：403。
	headers := http.Header{}
	headers.Set("Origin", "https://evil.example")
	if conn, resp, err := dialTestHarnessWS(t, h, validHarnessWSProtocols(h), headers, ""); err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.Fatal("非法 Origin 不应握手成功")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("非法 Origin 应 403，得到 resp=%v err=%v", resp, err)
	}

	// 非法 Host：403。
	badHost := fmt.Sprintf("evil.example:%d", h.port)
	if conn, resp, err := dialTestHarnessWS(t, h, validHarnessWSProtocols(h), nil, badHost); err == nil {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		t.Fatal("非法 Host 不应握手成功")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("非法 Host 应 403，得到 resp=%v err=%v", resp, err)
	}

	// 合法 Wails Origin + 子协议应握手成功并协商 baton.v1。
	okHeaders := http.Header{}
	okHeaders.Set("Origin", "http://wails.localhost")
	conn, _, err := dialTestHarnessWS(t, h, validHarnessWSProtocols(h), okHeaders, "")
	if err != nil {
		t.Fatalf("合法握手失败: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	if conn.Subprotocol() != "baton.v1" {
		t.Fatalf("协商子协议不符: %q", conn.Subprotocol())
	}
}

func TestHarnessStreamReplayLiveAndResubscribe(t *testing.T) {
	srv, ws := setupAgentServer(t,
		provider.ScriptStep{Delay: 20 * time.Millisecond, Response: provider.Response{Content: "实时回复"}},
		provider.ScriptStep{Response: provider.Response{Content: "第二轮回复"}},
	)
	h := startTestHarnessStream(t, srv)
	conn, _, err := dialTestHarnessWS(t, h, validHarnessWSProtocols(h), nil, "")
	if err != nil {
		t.Fatalf("WS 连接失败: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	session, err := harness.Create(ws)
	if err != nil {
		t.Fatal(err)
	}
	// 预置 3 条事件，验证 subscribe since=1 只重放 seq>1。
	for index := 0; index < 3; index++ {
		if _, err := srv.Agent.Store.Append(session.ID, "turn-seed", event.UserMessage, map[string]any{"text": fmt.Sprintf("seed-%d", index+1)}); err != nil {
			t.Fatal(err)
		}
	}

	// subscribe since=1 重放 2、3。
	sendTestWSMessage(t, conn, harnessWSClientMessage{Op: "subscribe", SessionID: session.ID, Since: 1})
	for want := int64(2); want <= 3; want++ {
		msg, err := readTestWSMessage(conn, 2*time.Second)
		if err != nil {
			t.Fatalf("读取重放事件失败: %v", err)
		}
		if msg.Type != "event" || msg.SessionID != session.ID || msg.Event == nil || msg.Event.Seq != want {
			t.Fatalf("重放事件不符: %#v", msg)
		}
	}

	// 在订阅生效后启动真实运行：实时事件应按序到达且不重复。
	if _, err := srv.StartHarnessRun(ws, session.ID, "新问题", "", "", ""); err != nil {
		t.Fatalf("启动运行失败: %v", err)
	}
	lastSeq := int64(3)
	sawDelta, sawResponse, sawCompleted := false, false, false
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && !sawCompleted {
		msg, err := readTestWSMessage(conn, 3*time.Second)
		if err != nil {
			t.Fatalf("读取实时事件失败（已到 seq=%d）: %v", lastSeq, err)
		}
		if msg.Type != "event" || msg.Event == nil || msg.SessionID != session.ID {
			t.Fatalf("实时消息不符: %#v", msg)
		}
		if msg.Event.Seq != lastSeq+1 {
			t.Fatalf("实时 seq 不连续: got %d want %d", msg.Event.Seq, lastSeq+1)
		}
		lastSeq = msg.Event.Seq
		switch msg.Event.Type {
		case event.ModelDelta:
			sawDelta = true
		case event.ModelResponse:
			sawResponse = true
			if event.String(msg.Event.Data, "text") != "实时回复" {
				t.Fatalf("model.response 文本不符: %#v", msg.Event.Data)
			}
		case event.TurnCompleted:
			sawCompleted = true
		}
	}
	if !sawCompleted || (!sawDelta && !sawResponse) {
		t.Fatalf("实时事件不完整: delta=%v response=%v completed=%v seq=%d", sawDelta, sawResponse, sawCompleted, lastSeq)
	}
	if err := srv.Agent.Wait(session.ID); err != nil {
		t.Fatal(err)
	}

	// 重订阅 from seq-1：应只重放最后一条（since 之后的 seq）。
	sendTestWSMessage(t, conn, harnessWSClientMessage{Op: "subscribe", SessionID: session.ID, Since: lastSeq - 1})
	msg, err := readTestWSMessage(conn, 2*time.Second)
	if err != nil {
		t.Fatalf("重订阅重放失败: %v", err)
	}
	if msg.Type != "event" || msg.Event == nil || msg.Event.Seq != lastSeq {
		t.Fatalf("重订阅重放不符: %#v", msg)
	}

	// unsubscribe 后不再收到新事件。
	sendTestWSMessage(t, conn, harnessWSClientMessage{Op: "unsubscribe", SessionID: session.ID})
	if _, err := srv.StartHarnessRun(ws, session.ID, "第二轮", "", "", ""); err != nil {
		t.Fatalf("第二轮启动失败: %v", err)
	}
	if _, err := readTestWSMessage(conn, 300*time.Millisecond); err == nil {
		t.Fatal("unsubscribe 后不应再收到事件")
	}
	if err := srv.Agent.Wait(session.ID); err != nil {
		t.Fatal(err)
	}
}

func TestHarnessStreamErrorsAndClose(t *testing.T) {
	srv, _ := setupAgentServer(t)
	h := startTestHarnessStream(t, srv)
	conn, _, err := dialTestHarnessWS(t, h, validHarnessWSProtocols(h), nil, "")
	if err != nil {
		t.Fatalf("WS 连接失败: %v", err)
	}

	// 不存在的会话返回 error 帧。
	sendTestWSMessage(t, conn, harnessWSClientMessage{Op: "subscribe", SessionID: "missing-session", Since: 0})
	msg, err := readTestWSMessage(conn, 2*time.Second)
	if err != nil {
		t.Fatalf("读取错误帧失败: %v", err)
	}
	if msg.Type != "error" || msg.SessionID != "missing-session" || !strings.Contains(msg.Message, "不存在") {
		t.Fatalf("错误帧不符: %#v", msg)
	}

	// Close 应关闭活跃连接并释放端口。
	addr := fmt.Sprintf("127.0.0.1:%d", h.port)
	done := make(chan error, 1)
	go func() { done <- h.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("关闭事件流服务失败: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("关闭事件流服务超时")
	}
	if _, err := readTestWSMessage(conn, 500*time.Millisecond); err == nil {
		t.Fatal("服务关闭后连接不应继续可读")
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	if c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatal("服务关闭后端口仍可连接")
	}
	if err := h.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等: %v", err)
	}
}
