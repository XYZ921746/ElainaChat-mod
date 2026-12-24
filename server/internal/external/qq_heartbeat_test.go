package external

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"elainachat/server/internal/wsx"
)

// 收到 Hello 后必须真的按间隔发 op1 心跳：停止标记若在启动时就被置位，
// 心跳 goroutine 首次 tick 便退出，网关会在约 60 秒后踢掉连接，日志呈每分钟断连重连。
func TestQQHeartbeatSendsAfterHello(t *testing.T) {
	wsURL, frames, stop := startFakeQQGateway(t, 20)
	defer stop()

	conn, err := wsx.Dial(wsURL, 2*time.Second)
	if err != nil {
		t.Fatalf("连接假网关失败：%v", err)
	}
	defer conn.Close()

	engine := newQQEngine(Logger{}, nil, newHistoryStore(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		engine.readLoop(ctx, conn, Instance{}, DefaultConfig(), "token")
		close(done)
	}()

	gotIdentify := false
	gotHeartbeat := false
	deadline := time.After(2 * time.Second)
	for !gotHeartbeat {
		select {
		case raw := <-frames:
			var p struct {
				Op int `json:"op"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				t.Fatalf("客户端帧不是 JSON：%s", raw)
			}
			switch p.Op {
			case 2:
				gotIdentify = true
			case 1:
				if !gotIdentify {
					t.Fatalf("心跳早于 Identify 到达")
				}
				gotHeartbeat = true
			}
		case <-deadline:
			t.Fatalf("2 秒内没收到 op1 心跳（Identify 收到=%v）", gotIdentify)
		}
	}

	_ = conn.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("关闭连接后 readLoop 没有退出")
	}
}

// startFakeQQGateway 起一个最小 WebSocket 服务端：握手响应与 Hello 帧粘在同一次写入里，
// 客户端发来的每一帧原样送进返回的通道。
func startFakeQQGateway(t *testing.T, heartbeatMS int) (string, <-chan []byte, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听本地端口失败：%v", err)
	}
	frames := make(chan []byte, 16)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		key := ""
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(trimmed), "sec-websocket-key:") {
				key = strings.TrimSpace(trimmed[len("sec-websocket-key:"):])
			}
		}
		if key == "" {
			return
		}
		sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		head := "HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
		hello, _ := json.Marshal(map[string]any{
			"op": 10,
			"d":  map[string]any{"heartbeat_interval": heartbeatMS},
		})
		if _, err := conn.Write(append([]byte(head), serverTextFrame(hello)...)); err != nil {
			return
		}
		for {
			payload, err := readMaskedClientFrame(br)
			if err != nil {
				return
			}
			select {
			case frames <- payload:
			default:
			}
		}
	}()
	return "ws://" + ln.Addr().String() + "/", frames, func() { _ = ln.Close() }
}

// serverTextFrame 编一个服务端→客户端的文本帧（不掩码）。
func serverTextFrame(payload []byte) []byte {
	length := len(payload)
	header := []byte{0x81}
	switch {
	case length < 126:
		header = append(header, byte(length))
	case length < 65536:
		header = append(header, 126, byte(length>>8), byte(length))
	default:
		header = append(header, 127)
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(length))
		header = append(header, buf[:]...)
	}
	return append(header, payload...)
}

// readMaskedClientFrame 读一个客户端帧，按掩码位还原载荷。
func readMaskedClientFrame(br *bufio.Reader) ([]byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(br, head); err != nil {
		return nil, err
	}
	length := uint64(head[1] & 0x7f)
	switch length {
	case 126:
		ext := make([]byte, 2)
		if _, err := io.ReadFull(br, ext); err != nil {
			return nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext))
	case 127:
		ext := make([]byte, 8)
		if _, err := io.ReadFull(br, ext); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint64(ext)
	}
	masked := head[1]&0x80 != 0
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return payload, nil
}
