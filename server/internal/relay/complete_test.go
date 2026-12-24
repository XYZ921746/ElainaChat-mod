package relay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"elainachat/server/internal/logx"
)

// 服务端内部调用（外部接口的自动回复）没有真实 RemoteAddr，但用户完全可以把默认模型
// 指向本机 Ollama / LM Studio。这里守的是「内部调用按本机来源放行」，而不是公网来源判定。
func TestCompleteChatAllowsLocalProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"pong"}}]}`))
	}))
	defer server.Close()

	dir := t.TempDir()
	logger := logx.New(dir, true)
	defer logger.Close()
	h := New(logger)
	got, err := h.CompleteChat(context.Background(), CompleteRequest{
		BaseURL:   server.URL,
		APIFormat: "openai-compatible",
		Model:     "local-model",
		Messages:  []map[string]any{{"role": "user", "content": "ping"}},
	})
	if err != nil {
		t.Fatalf("CompleteChat 访问本机模型失败：%v", err)
	}
	if got != "pong" {
		t.Fatalf("回复内容不对：%q", got)
	}
	blob := readLogFiles(t, dir)
	if !strings.Contains(blob, "提问：ping") {
		t.Fatalf("内部对话入口应留提问摘要：%s", blob)
	}
	if !strings.Contains(blob, "回复：pong") {
		t.Fatalf("内部对话入口应留回复摘要：%s", blob)
	}
}
