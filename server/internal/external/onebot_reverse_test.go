package external

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"elainachat/server/internal/wsx"
)

// testSecrets 是内存版 SecretStore。
type testSecrets map[string]string

func (s testSecrets) Get(ref string) string       { return s[ref] }
func (s testSecrets) Set(ref, value string) error { s[ref] = value; return nil }
func (s testSecrets) Clear(ref string) error      { delete(s, ref); return nil }

// startTestOneBot 启动一个监听 127.0.0.1:0 的 OneBot 引擎，返回实际监听地址。
func startTestOneBot(t *testing.T, model ModelFunc, secrets SecretStore) (*OneBotEngine, string) {
	t.Helper()
	e := newOneBotEngine(Logger{}, model, newHistoryStore(), secrets)
	cfg := Instance{ID: "ob-test", Platform: PlatformOneBotV11, Enabled: true, WSURL: "ws://127.0.0.1:0"}
	e.Start(cfg, DefaultConfig())
	t.Cleanup(e.Stop)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		srv := e.listener
		e.mu.Unlock()
		if srv != nil {
			return e, "ws://" + srv.Addr().String() + "/"
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("引擎没有开始监听")
	return nil, ""
}

// answerActions 模拟 OneBot 实现侧：读引擎发来的动作请求，按 echo 回一个成功回包。
func answerActions(conn *wsx.Conn, responses map[string]string) {
	conn.ReadLoop(func(raw []byte) {
		var req struct {
			Action string `json:"action"`
			Echo   string `json:"echo"`
		}
		if json.Unmarshal(raw, &req) != nil || req.Echo == "" {
			return
		}
		resp := responses[req.Action]
		if resp == "" {
			resp = `{"status":"ok","retcode":0,"data":{}}`
		}
		var body map[string]any
		if json.Unmarshal([]byte(resp), &body) != nil {
			return
		}
		body["echo"] = req.Echo
		blob, err := json.Marshal(body)
		if err != nil {
			return
		}
		_ = conn.Send(string(blob))
	})
}

// 反向 WS：OneBot 实现作为 WS 客户端连入后，事件走同一条连接进入消息处理。
func TestOneBotReverseAcceptsClientAndHandlesMessage(t *testing.T) {
	called := make(chan string, 1)
	_, wsURL := startTestOneBot(t, func(_ context.Context, _ PromptContext, _ []HistoryEntry, text string) (string, error) {
		called <- text
		return "", nil
	}, nil)

	conn, err := wsx.Dial(wsURL, 2*time.Second)
	if err != nil {
		t.Fatalf("连接反向 WS 失败：%v", err)
	}
	defer conn.Close()
	go answerActions(conn, nil)

	blob, _ := json.Marshal(map[string]any{
		"post_type": "message", "message_type": "private", "sub_type": "friend",
		"self_id": 10001, "user_id": 20001, "message_id": 1,
		"raw_message": "你好", "message": "你好",
	})
	if err := conn.Send(string(blob)); err != nil {
		t.Fatalf("发送事件失败：%v", err)
	}
	select {
	case text := <-called:
		if text != "你好" {
			t.Fatalf("模型收到的文本为 %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("反向连接上的事件没有触发回复")
	}
}

// 反向 WS：动作请求经连接发给实现侧，echo 回包能对上等待方，登录信息写回状态。
func TestOneBotReverseActionRoundTrip(t *testing.T) {
	e, wsURL := startTestOneBot(t, nil, nil)
	conn, err := wsx.Dial(wsURL, 2*time.Second)
	if err != nil {
		t.Fatalf("连接反向 WS 失败：%v", err)
	}
	defer conn.Close()
	go answerActions(conn, map[string]string{
		"get_login_info": `{"status":"ok","retcode":0,"data":{"user_id":10001,"nickname":"测试机器人"}}`,
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && e.Status().State != StateConnected {
		time.Sleep(5 * time.Millisecond)
	}
	if e.Status().State != StateConnected {
		t.Fatalf("状态应为已连接，实际 %+v", e.Status())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := e.callAction(ctx, "get_login_info", map[string]any{})
	if err != nil {
		t.Fatalf("callAction 失败：%v", err)
	}
	if resp.RetCode != 0 {
		t.Fatalf("retcode 应为 0，实际 %d", resp.RetCode)
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && e.Status().SelfID != "10001" {
		time.Sleep(5 * time.Millisecond)
	}
	if got := e.Status().SelfID; got != "10001" {
		t.Fatalf("连接后应自动读取 SelfID=10001，实际 %q", got)
	}
	if got := e.Status().Nickname; got != "测试机器人" {
		t.Fatalf("连接后应自动读取昵称，实际 %q", got)
	}
}

// 反向 WS：配置了访问令牌时，连接必须带匹配的 Bearer 或 access_token。
func TestOneBotReverseRejectsBadToken(t *testing.T) {
	secrets := testSecrets{"setting:externalSecrets": `{"ob-test":"s3cret"}`}
	_, wsURL := startTestOneBot(t, nil, secrets)

	if _, err := wsx.Dial(wsURL, 2*time.Second); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("没带令牌应被 401 拒绝，实际 err=%v", err)
	}
	if _, err := wsx.DialWithHeaders(wsURL, 2*time.Second, map[string]string{"Authorization": "Bearer wrong"}); err == nil {
		t.Fatal("错误令牌应被拒绝")
	}
	good, err := wsx.DialWithHeaders(wsURL, 2*time.Second, map[string]string{"Authorization": "Bearer s3cret"})
	if err != nil {
		t.Fatalf("Bearer 正确令牌应能连入：%v", err)
	}
	_ = good.Close()

	query, err := wsx.Dial(wsURL+"?access_token=s3cret", 2*time.Second)
	if err != nil {
		t.Fatalf("access_token 查询参数应能连入：%v", err)
	}
	_ = query.Close()
}

// oneBotListenAddr 把 ws 地址转成监听用的 host:port，缺端口补默认端口。
func TestOneBotListenAddr(t *testing.T) {
	cases := map[string]string{
		"ws://127.0.0.1:3001": "127.0.0.1:3001",
		"ws://127.0.0.1":      "127.0.0.1:3001",
		"ws://0.0.0.0:6700":   "0.0.0.0:6700",
	}
	for in, want := range cases {
		got, err := oneBotListenAddr(in)
		if err != nil || got != want {
			t.Errorf("%q -> %q (err=%v)，期望 %q", in, got, err, want)
		}
	}
	if _, err := oneBotListenAddr("wss://x.test:3001"); err == nil {
		t.Error("wss 监听地址应被拒绝")
	}
}
