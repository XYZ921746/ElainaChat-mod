package external

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"elainachat/server/internal/wsx"
)

// fakeQQConn 是一段可由测试驱动的假网关连接。
type fakeQQConn struct {
	conn net.Conn
	br   *bufio.Reader
}

func (c *fakeQQConn) send(t *testing.T, frame map[string]any) {
	t.Helper()
	blob, _ := json.Marshal(frame)
	if _, err := c.conn.Write(serverTextFrame(blob)); err != nil {
		t.Fatalf("假网关写帧失败：%v", err)
	}
}

func (c *fakeQQConn) read(t *testing.T) map[string]any {
	t.Helper()
	payload, err := readMaskedClientFrame(c.br)
	if err != nil {
		t.Fatalf("假网关读帧失败：%v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(payload, &frame); err != nil {
		t.Fatalf("客户端帧不是 JSON：%s", payload)
	}
	return frame
}

// startScriptedQQGateway 起一个可接受多段连接的假网关；每连入一次交付一条 fakeQQConn，
// 由测试自行控制何时下发 Hello / 事件 / op7 / op9。
func startScriptedQQGateway(t *testing.T) (string, <-chan *fakeQQConn, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听本地端口失败：%v", err)
	}
	conns := make(chan *fakeQQConn, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			br := bufio.NewReader(conn)
			key := ""
			ok := true
			for {
				line, err := br.ReadString('\n')
				if err != nil {
					ok = false
					break
				}
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					break
				}
				if strings.HasPrefix(strings.ToLower(trimmed), "sec-websocket-key:") {
					key = strings.TrimSpace(trimmed[len("sec-websocket-key:"):])
				}
			}
			if !ok || key == "" {
				_ = conn.Close()
				continue
			}
			sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			accept := base64.StdEncoding.EncodeToString(sum[:])
			head := "HTTP/1.1 101 Switching Protocols\r\n" +
				"Upgrade: websocket\r\n" +
				"Connection: Upgrade\r\n" +
				"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
			if _, err := conn.Write([]byte(head)); err != nil {
				_ = conn.Close()
				continue
			}
			conns <- &fakeQQConn{conn: conn, br: br}
		}
	}()
	return "ws://" + ln.Addr().String() + "/", conns, func() { _ = ln.Close() }
}

func dialFakeQQ(t *testing.T, wsURL string, conns <-chan *fakeQQConn, engine *QQEngine, ctx context.Context) (*wsx.Conn, *fakeQQConn, chan qqReconnectReason) {
	t.Helper()
	conn, err := wsx.Dial(wsURL, 2*time.Second)
	if err != nil {
		t.Fatalf("连接假网关失败：%v", err)
	}
	gw := <-conns
	done := make(chan qqReconnectReason, 1)
	go func() {
		done <- engine.readLoop(ctx, conn, Instance{}, DefaultConfig(), "token")
	}()
	return conn, gw, done
}

// op7 是网关计划内迁移：重连后的首帧必须是 op6 Resume，带着 READY 给的 session_id 与最新序号；
// 心跳的 d 也必须带上最新事件序号。
func TestQQReconnectResumesSession(t *testing.T) {
	wsURL, conns, stop := startScriptedQQGateway(t)
	defer stop()

	engine := newQQEngine(Logger{}, nil, newHistoryStore(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, gw1, done1 := dialFakeQQ(t, wsURL, conns, engine, ctx)
	gw1.send(t, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 30}})
	identify := gw1.read(t)
	if op, _ := identify["op"].(float64); op != 2 {
		t.Fatalf("Hello 后应发 op2 Identify，实际：%v", identify)
	}
	gw1.send(t, map[string]any{
		"op": 0, "s": 1, "t": "READY",
		"d": map[string]any{"session_id": "sess-1"},
	})
	hb := gw1.read(t)
	if op, _ := hb["op"].(float64); op != 1 {
		t.Fatalf("期望心跳帧，实际：%v", hb)
	}
	if seq, ok := hb["d"].(float64); !ok || seq != 1 {
		t.Fatalf("心跳应带最新序号 1，实际：%v", hb["d"])
	}
	gw1.send(t, map[string]any{"op": 7})
	select {
	case reason := <-done1:
		if reason != qqReconnectRequested {
			t.Fatalf("op7 应返回立即重连原因，实际：%v", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("op7 后 readLoop 没有退出")
	}

	conn2, gw2, done2 := dialFakeQQ(t, wsURL, conns, engine, ctx)
	gw2.send(t, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}})
	resume := gw2.read(t)
	if op, _ := resume["op"].(float64); op != 6 {
		t.Fatalf("重连后应发 op6 Resume，实际：%v", resume)
	}
	d, _ := resume["d"].(map[string]any)
	if d["session_id"] != "sess-1" {
		t.Fatalf("Resume 应带原 session_id，实际：%v", d["session_id"])
	}
	if d["token"] != "QQBot token" {
		t.Fatalf("Resume 鉴权串不对：%v", d["token"])
	}
	if seq, _ := d["seq"].(float64); seq != 1 {
		t.Fatalf("Resume 应带最新序号 1，实际：%v", d["seq"])
	}
	_ = conn2.Close()
	<-done2
}

// op9 表示会话已失效：必须丢弃旧会话，重连后重新 Identify。
func TestQQInvalidSessionReidentifies(t *testing.T) {
	wsURL, conns, stop := startScriptedQQGateway(t)
	defer stop()

	engine := newQQEngine(Logger{}, nil, newHistoryStore(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, gw1, done1 := dialFakeQQ(t, wsURL, conns, engine, ctx)
	gw1.send(t, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}})
	gw1.read(t)
	gw1.send(t, map[string]any{
		"op": 0, "s": 1, "t": "READY",
		"d": map[string]any{"session_id": "sess-1"},
	})
	gw1.send(t, map[string]any{"op": 9, "d": false})
	select {
	case reason := <-done1:
		if reason != qqSessionInvalid {
			t.Fatalf("op9 应返回会话失效原因，实际：%v", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("op9 后 readLoop 没有退出")
	}

	conn2, gw2, done2 := dialFakeQQ(t, wsURL, conns, engine, ctx)
	gw2.send(t, map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 60000}})
	identify := gw2.read(t)
	if op, _ := identify["op"].(float64); op != 2 {
		t.Fatalf("会话失效后重连应重新 Identify（op2），实际：%v", identify)
	}
	_ = conn2.Close()
	<-done2
}
