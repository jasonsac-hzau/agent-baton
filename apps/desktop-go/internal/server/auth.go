package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
)

// NewToken 生成 32 字节 hex token（64 字符）。进程启动生成、退出即失效，
// 与 Node 版一致；`BATON_TOKEN` 可固定它，便于重启用同一地址刷新已打开的窗口。
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 token 失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// BearerOK 校验 `Authorization: Bearer <token>`。
//
// 用 subtle.ConstantTimeCompare 而不是 `==`：token 相同长度时普通比较会在
// 第一个不同字节处提前返回，把「前缀猜对了几个字节」泄露给本机其它进程。
func BearerOK(header, token string) bool {
	if token == "" {
		return false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := strings.TrimSpace(header[len(prefix):])
	if len(got) != len(token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// HostAllowed 防 DNS rebinding：只接受本机回环地址，且端口必须与监听端口一致。
//
// 校验 Host 而不是 Origin：浏览器发起跨站请求时会带上目标主机的 Host，
// 攻击者控制的域名解析到 127.0.0.1 后 Host 仍是那个域名，这样就被挡在门外。
func HostAllowed(hostHeader string, port int) bool {
	host, portText, err := net.SplitHostPort(hostHeader)
	if err != nil {
		// 没有端口的 Host（部分客户端会省略默认端口）
		host = hostHeader
		portText = fmt.Sprint(port)
	}
	if portText != fmt.Sprint(port) {
		return false
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	default:
		return false
	}
}
