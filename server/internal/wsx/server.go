package wsx

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Handshake 是服务端收到握手请求时的可见信息，供调用方校验令牌或路由。
type Handshake struct {
	Path   string
	Query  url.Values
	Header http.Header
	Remote string
}

// Server 是监听中的 WebSocket 服务端：Accept 完成 HTTP Upgrade 后返回一条已握手的 Conn。
type Server struct {
	ln net.Listener
}

// Listen 在 addr（host:port）上开始监听。
func Listen(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Server{ln: ln}, nil
}

// Addr 返回实际监听地址（端口填 0 时由系统分配）。
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Close 停止监听；阻塞中的 Accept 会返回错误。
func (s *Server) Close() error { return s.ln.Close() }

// Accept 等待一个客户端完成握手。check 在回 101 之前调用，返回错误时回 401 并继续等待下一个连接。
// 单个连接握手失败不会中断监听。
func (s *Server) Accept(check func(*Handshake) error) (*Conn, error) {
	for {
		raw, err := s.ln.Accept()
		if err != nil {
			return nil, err
		}
		conn, err := acceptConn(raw, check)
		if err != nil {
			_ = raw.Close()
			continue
		}
		return conn, nil
	}
}

func acceptConn(raw net.Conn, check func(*Handshake) error) (*Conn, error) {
	// 握手要有超时：连上不发请求的客户端不能一直占着连接。
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(raw)
	req, err := http.ReadRequest(reader)
	if err != nil {
		return nil, err
	}
	if req.Body != nil {
		_ = req.Body.Close()
	}
	if !strings.Contains(strings.ToLower(req.Header.Get("Upgrade")), "websocket") {
		writeHTTPError(raw, http.StatusBadRequest, "需要 WebSocket Upgrade")
		return nil, errors.New("不是 WebSocket 握手")
	}
	key := strings.TrimSpace(req.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		writeHTTPError(raw, http.StatusBadRequest, "缺少 Sec-WebSocket-Key")
		return nil, errors.New("缺少 Sec-WebSocket-Key")
	}
	if check != nil {
		hs := &Handshake{
			Path:   req.URL.Path,
			Query:  req.URL.Query(),
			Header: req.Header,
			Remote: raw.RemoteAddr().String(),
		}
		if err := check(hs); err != nil {
			writeHTTPError(raw, http.StatusUnauthorized, err.Error())
			return nil, err
		}
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	response := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := io.WriteString(raw, response); err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return &Conn{conn: raw, reader: reader, server: true}, nil
}

func writeHTTPError(w io.Writer, status int, message string) {
	_, _ = io.WriteString(w, fmt.Sprintf(
		"HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(message), message))
}
