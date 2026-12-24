package wsx

import (
	"bufio"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// Accept 与 Dial 完成握手：客户端帧带掩码、服务端帧不带掩码，两边都能读到对方的消息。
func TestServerAcceptRoundTrip(t *testing.T) {
	srv, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	defer srv.Close()

	serverConn := make(chan *Conn, 1)
	serverErr := make(chan error, 1)
	go func() {
		conn, err := srv.Accept(nil)
		if err != nil {
			serverErr <- err
			return
		}
		serverConn <- conn
	}()

	client, err := Dial("ws://"+srv.Addr().String()+"/ws?access_token=x", 2*time.Second)
	if err != nil {
		t.Fatalf("Dial 失败：%v", err)
	}
	defer client.Close()

	var server *Conn
	select {
	case server = <-serverConn:
	case err := <-serverErr:
		t.Fatalf("Accept 失败：%v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Accept 超时")
	}
	defer server.Close()

	got := make(chan string, 1)
	go server.ReadLoop(func(b []byte) { got <- string(b) })
	if err := client.Send("hello"); err != nil {
		t.Fatalf("客户端发送失败：%v", err)
	}
	select {
	case msg := <-got:
		if msg != "hello" {
			t.Fatalf("服务端收到 %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("服务端没收到客户端消息")
	}

	clientGot := make(chan string, 1)
	go client.ReadLoop(func(b []byte) { clientGot <- string(b) })
	if err := server.Send("world"); err != nil {
		t.Fatalf("服务端发送失败：%v", err)
	}
	select {
	case msg := <-clientGot:
		if msg != "world" {
			t.Fatalf("客户端收到 %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("客户端没收到服务端消息")
	}
}

// 服务端帧不带掩码（RFC 6455 只要求客户端掩码），客户端帧带掩码。
func TestServerFramesAreUnmasked(t *testing.T) {
	if frame := encodeFrame(opText, []byte("hi"), false); frame[1]&0x80 != 0 {
		t.Fatal("服务端帧不应带掩码位")
	}
	if frame := encodeFrame(opText, []byte("hi"), true); frame[1]&0x80 == 0 {
		t.Fatal("客户端帧应带掩码位")
	}
}

// check 拒绝的连接拿到 401，且 Accept 继续等待下一个连接。
func TestServerAcceptRejectsAndContinues(t *testing.T) {
	srv, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	defer srv.Close()

	accepted := make(chan *Conn, 1)
	go func() {
		n := 0
		conn, err := srv.Accept(func(hs *Handshake) error {
			n++
			if n == 1 {
				return errors.New("令牌不匹配")
			}
			return nil
		})
		if err != nil {
			return
		}
		accepted <- conn
	}()

	if _, err := Dial("ws://"+srv.Addr().String(), 2*time.Second); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误令牌应被 401 拒绝，实际 err=%v", err)
	}
	client, err := Dial("ws://"+srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("第二次连接应被接受：%v", err)
	}
	defer client.Close()
	select {
	case conn := <-accepted:
		_ = conn.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("Accept 没有继续接受后续连接")
	}
}

// 握手请求与首帧粘在一个 TCP 包里：服务端不能把首帧丢掉。
func TestServerAcceptKeepsBufferedFirstFrame(t *testing.T) {
	srv, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	defer srv.Close()

	acceptDone := make(chan *Conn, 1)
	go func() {
		conn, err := srv.Accept(nil)
		if err == nil {
			acceptDone <- conn
		}
	}()

	raw, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatalf("连到测试服务端失败：%v", err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(3 * time.Second))

	req := "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"
	frame := encodeFrame(opText, []byte("first"), true)
	if _, err := raw.Write(append([]byte(req), frame...)); err != nil {
		t.Fatalf("写入握手与首帧失败：%v", err)
	}

	br := bufio.NewReader(raw)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("应回 101，实际 status=%q err=%v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("读握手响应头失败：%v", err)
		}
		if strings.TrimSpace(line) == "" {
			break
		}
	}

	var server *Conn
	select {
	case server = <-acceptDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Accept 超时")
	}
	defer server.Close()

	got := make(chan string, 1)
	go server.ReadLoop(func(b []byte) { got <- string(b) })
	select {
	case msg := <-got:
		if msg != "first" {
			t.Fatalf("服务端收到 %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("握手同包的首帧被吞掉了")
	}
}
