package relay

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"elainachat/server/internal/logx"
)

func chatBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	return providerJSON(t, rec.Body.Bytes())
}

func TestChatOpenAIRequestShapeAndThinking(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"你好","reasoning_content":"想一想"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k",
		"model": "m1", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"maxTokens": 100, "temperature": 0.5, "thinking": true, "thinkingEffort": "high",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := chatBody(t, rec)
	if payload["ok"] != true || payload["text"] != "你好" || payload["reasoning"] != "想一想" {
		t.Fatalf("响应不对：%v", payload)
	}
	if gotPath != "/v1/chat/completions" || gotBody["max_tokens"] != float64(100) {
		t.Fatalf("请求形状不对：%s %v", gotPath, gotBody)
	}
	thinking, _ := gotBody["thinking"].(map[string]any)
	if thinking["type"] != "enabled" || gotBody["reasoning_effort"] != "high" {
		t.Fatalf("思考参数不对：%v", gotBody)
	}
}

func TestChatAnthropicConversionAndHeaders(t *testing.T) {
	var gotPath string
	var gotHeaders http.Header
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotHeaders = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"回答"},{"type":"thinking","thinking":"想过"}],"stop_reason":"end_turn"}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "apiFormat": "anthropic", "key": "ak", "model": "claude-x",
		"messages": []any{
			map[string]any{"role": "system", "content": "系统"},
			map[string]any{"role": "user", "content": "问题"},
		},
		"thinking": true, "thinkingEffort": "max", "temperature": 0.9,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := chatBody(t, rec)
	if payload["text"] != "回答" || payload["reasoning"] != "想过" {
		t.Fatalf("解析不对：%v", payload)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("Anthropic 应补 /v1/messages，实际 %s", gotPath)
	}
	if gotHeaders.Get("x-api-key") != "ak" || gotHeaders.Get("anthropic-version") != anthropicVersionHeader {
		t.Fatalf("认证头不对：%v", gotHeaders)
	}
	if gotBody["system"] != "系统" {
		t.Fatalf("system 未提到顶层：%v", gotBody)
	}
	if gotBody["max_tokens"] != float64(anthropicMinMaxTokens) {
		t.Fatalf("max_tokens 未取下限：%v", gotBody["max_tokens"])
	}
	if _, exists := gotBody["temperature"]; exists {
		t.Fatal("开思考时不应带 temperature")
	}
	reasoning, _ := gotBody["reasoning"].(map[string]any)
	if reasoning["effort"] != "max" {
		t.Fatalf("reasoning.effort 不对：%v", gotBody["reasoning"])
	}
}

func TestChatResponsesConversion(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"结果"}]}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-responses", "key": "ok", "model": "gpt-x",
		"messages": []any{
			map[string]any{"role": "system", "content": "指令"},
			map[string]any{"role": "user", "content": "问"},
		},
		"maxTokens": 50,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	if chatBody(t, rec)["text"] != "结果" {
		t.Fatalf("解析不对：%s", rec.Body.String())
	}
	if gotPath != "/v1/responses" || gotBody["instructions"] != "指令" || gotBody["max_output_tokens"] != float64(50) {
		t.Fatalf("Responses 请求形状不对：%s %v", gotPath, gotBody)
	}
	if _, exists := gotBody["messages"]; exists {
		t.Fatal("Responses 不应带 messages 字段")
	}
}

func TestChat400ParamStripping(t *testing.T) {
	var bodies []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := providerJSON(t, raw)
		bodies = append(bodies, body)
		if _, exists := body["tools"]; exists {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unsupported_parameter: tools"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	}))
	if rec.Code != http.StatusOK || chatBody(t, rec)["text"] != "ok" {
		t.Fatalf("剥参数后应成功：%d %s", rec.Code, rec.Body.String())
	}
	if len(bodies) != 2 {
		t.Fatalf("应发 2 次（带 tools → 剥掉），实际 %d", len(bodies))
	}
	if _, exists := bodies[1]["tools"]; exists {
		t.Fatal("第二次请求仍带 tools")
	}
	// 记住拒收：同一地址后续请求不再首发 tools。
	rec = httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools":    []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	}))
	if len(bodies) != 3 {
		t.Fatalf("记住后应只发 1 次，实际累计 %d", len(bodies))
	}
	if _, exists := bodies[2]["tools"]; exists {
		t.Fatal("记住拒收后仍首发 tools")
	}
}

func TestChatStreamFrames(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, chunk := range []string{
			`{"choices":[{"delta":{"reasoning_content":"想"}}]}`,
			`{"choices":[{"delta":{"content":"你"}}]}`,
			`{"choices":[{"delta":{"content":"好"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		} {
			_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
			flusher.Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type 不对：%s", ct)
	}
	frames := []map[string]any{}
	scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame); err == nil {
			frames = append(frames, frame)
		}
	}
	texts, reasoning := "", ""
	for _, frame := range frames {
		switch frame["type"] {
		case "text":
			texts += anyText(frame["text"])
		case "reasoning":
			reasoning += anyText(frame["text"])
		}
	}
	if texts != "你好" || reasoning != "想" {
		t.Fatalf("增量帧不对：text=%q reasoning=%q", texts, reasoning)
	}
	last := frames[len(frames)-1]
	final, _ := last["final"].(map[string]any)
	if last["type"] != "done" || final == nil || final["text"] != "你好" {
		t.Fatalf("末帧应带最终结果：%v", last)
	}
}

func TestChatNonStreamUpstreamFallback(t *testing.T) {
	// 网关忽略 stream 直接回 JSON：服务端应回一个带 final 的 done 帧。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"整段"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
	}))
	body := rec.Body.String()
	if !strings.Contains(body, `"type":"done"`) || !strings.Contains(body, `"text":"整段"`) {
		t.Fatalf("应回带 final 的 done 帧：%s", body)
	}
}

func TestChatUpstreamErrorEnvelope(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"},"code":"RATE"}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	payload := chatBody(t, rec)
	if payload["ok"] != false || payload["status"] != float64(429) || payload["code"] != "RATE" {
		t.Fatalf("错误信封不对：%v", payload)
	}
	if !strings.Contains(anyText(payload["message"]), "rate limited") {
		t.Fatalf("错误文案不对：%v", payload["message"])
	}
}

// 上游原样透传的失败不带 code：后端只知道"上游回了这个"，不知道该怎么措辞，
// 编一个码等于把猜测当结论。页面此时按文本兜底，与改动前一致。
func TestChatUpstreamFailureCarriesNoCode(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	if payload := chatBody(t, rec); payload["code"] != "" {
		t.Fatalf("上游透传不应自带 code，实际 %v", payload["code"])
	}
}

func TestChatToolCallParsing(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","tool_calls":[
			{"id":"c1","function":{"name":"f","arguments":"{\"a\":1}"}},
			{"id":"c2","function":{"name":"g","arguments":"not-json"}}
		]},"finish_reason":"tool_calls"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	payload := chatBody(t, rec)
	calls := payload["toolCalls"].([]any)
	if len(calls) != 2 {
		t.Fatalf("工具调用数量不对：%v", calls)
	}
	first := calls[0].(map[string]any)
	second := calls[1].(map[string]any)
	if first["name"] != "f" || first["badArgs"] != false {
		t.Fatalf("合法参数解析不对：%v", first)
	}
	if second["badArgs"] != true {
		t.Fatalf("非法参数应标 badArgs：%v", second)
	}
	if payload["finishReason"] != "tool_calls" {
		t.Fatalf("finishReason 不对：%v", payload["finishReason"])
	}
}

func TestIdleReaderClosesStalledBody(t *testing.T) {
	// 先给一块数据，之后阻塞直到 body 被关闭（模拟上游发完首块后卡死）。
	stub := &stalledBody{first: []byte("x"), closed: make(chan struct{})}
	reader, stop := newIdleReader(stub, 100*time.Millisecond)
	defer stop()
	buf := make([]byte, 8)
	if n, err := reader.Read(buf); err != nil || n != 1 {
		t.Fatalf("首块读取失败：n=%d err=%v", n, err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := reader.Read(buf)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("卡死的 body 应返回错误")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("空闲看门狗没有断开卡死的上游")
	}
}

// stalledBody 第一次 Read 返回一块数据，之后阻塞到 Close。
type stalledBody struct {
	first  []byte
	closed chan struct{}
	once   bool
}

func (b *stalledBody) Read(p []byte) (int, error) {
	if !b.once && len(b.first) > 0 {
		b.once = true
		n := copy(p, b.first)
		return n, nil
	}
	<-b.closed
	return 0, io.ErrClosedPipe
}

func (b *stalledBody) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}
	return nil
}

func TestChatToolsSkippedAfterRejection(t *testing.T) {
	// 网关拒收 tools 后，后续请求不发 tools，且 toolsSkipped=true 如实上报。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := providerJSON(t, raw)
		if _, exists := body["tools"]; exists {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unsupported_parameter: tools"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	base := upstream.URL + "/v1"
	tools := []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}}

	// 第一次：带 tools → 400 → 剥掉重试成功（这次仍算有 tools）。
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": base, "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "tools": tools,
	}))
	if chatBody(t, rec)["text"] != "ok" {
		t.Fatalf("首轮应成功：%s", rec.Body.String())
	}

	// 第二次：记忆生效，不再发 tools，且如实上报 toolsSkipped。
	rec = httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": base, "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "tools": tools,
	}))
	payload := chatBody(t, rec)
	if payload["toolsSkipped"] != true {
		t.Fatalf("tools 被剥掉时应上报 toolsSkipped：%v", payload)
	}
	if h.ChatToolsAllowed(base, "m") {
		t.Fatal("拒收记忆应生效")
	}
}

func TestChatStream400ParamStripping(t *testing.T) {
	// 页面默认 stream:true：严格网关 400 点名参数时，流式路径也要剥掉重试，
	// 否则每次对话都直接失败，且拒收记忆学不到（只有非流式路径会记）。
	var bodies []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := providerJSON(t, raw)
		bodies = append(bodies, body)
		if _, exists := body["tools"]; exists {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unsupported_parameter: tools"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"整段"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	}))
	body := rec.Body.String()
	if !strings.Contains(body, `"type":"done"`) || !strings.Contains(body, `"text":"整段"`) {
		t.Fatalf("剥参后应以 done 帧回最终结果：%s", body)
	}
	if len(bodies) != 2 {
		t.Fatalf("应发 2 次（带 tools → 剥掉），实际 %d", len(bodies))
	}
	if _, exists := bodies[1]["tools"]; exists {
		t.Fatal("第二次流式请求仍带 tools")
	}
	// 拒收记忆生效：同一地址后续流式请求不再首发 tools。
	rec = httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	}))
	if len(bodies) != 3 {
		t.Fatalf("记住后应只发 1 次，实际累计 %d", len(bodies))
	}
	if _, exists := bodies[2]["tools"]; exists {
		t.Fatal("记住拒收后仍首发 tools")
	}
}

func TestChatStreamRetryExhaustedReturnsFailure(t *testing.T) {
	// 四轮都被 400 点名不同的新参数：剥无可剥时必须回失败信封，
	// 不能既不回 SSE 也不回 JSON（旧实现这里会让页面拿到 200 空 body）。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := providerJSON(t, raw)
		for _, param := range []string{"temperature", "top_p", "thinking", "tools"} {
			if _, exists := body[param]; exists {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"param":"` + param + `","message":"` + param + ` is not supported"}}`))
				return
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"nothing left"}}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
		"temperature": 0.5, "topP": 0.9, "thinking": true,
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("重试耗尽应回 502 信封，实际 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != false {
		t.Fatalf("应回失败信封：%v", payload)
	}
}

func TestChatStreamDisconnectReportsErrorFrame(t *testing.T) {
	// 上游发了一半就断开：半截回复必须报 error 帧而不是包上 done 帧当完整回复发给页面。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"你"}}]}`+"\n\n")
		flusher.Flush()
		panic(http.ErrAbortHandler) // 模拟上游连接中途断开
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
	}))
	body := rec.Body.String()
	if !strings.Contains(body, `"type":"error"`) {
		t.Fatalf("断流应报 error 帧：%s", body)
	}
	if strings.Contains(body, `"type":"done"`) {
		t.Fatal("断流不应补 done 帧（半截回复不能伪装成正常完成）")
	}
}

func TestChatResponsesPayloadKeepsToolsWithTopText(t *testing.T) {
	payload := map[string]any{
		"output_text": "顶层正文",
		"status":      "completed",
		"output": []any{
			map[string]any{"type": "message", "content": []any{
				map[string]any{"type": "output_text", "text": "重复正文"},
			}},
			map[string]any{"type": "reasoning", "summary": []any{
				map[string]any{"type": "summary_text", "text": "推理"},
			}},
			map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "first", "arguments": `{"x":1}`},
			map[string]any{"type": "function_call", "id": "call_2", "name": "second", "arguments": "not-json"},
		},
	}
	result := parseChatPayload("openai-responses", payload)
	if result.Text != "顶层正文" || result.Reasoning != "推理" || result.FinishReason != "completed" {
		t.Fatalf("正文、思考或结束原因解析错误：%+v", result)
	}
	if len(result.ToolCalls) != 2 {
		t.Fatalf("工具调用应保留 2 条，实际 %+v", result.ToolCalls)
	}
	if call := result.ToolCalls[0]; call.ID != "call_1" || call.Name != "first" || call.BadArgs || call.Args["x"] != float64(1) {
		t.Fatalf("call_id 优先与合法参数解析错误：%+v", call)
	}
	if call := result.ToolCalls[1]; call.ID != "call_2" || !call.BadArgs || call.Raw != "not-json" {
		t.Fatalf("item id 回退与非法参数标记错误：%+v", call)
	}

	pure := parseChatPayload("openai-responses", map[string]any{"output_text": "只有顶层正文"})
	if pure.Text != "只有顶层正文" || pure.ToolCalls != nil || pure.FinishReason != "" {
		t.Fatalf("没有 output 数组时应保持纯文本返回结构：%+v", pure)
	}

	fallback := parseChatPayload("openai-responses", map[string]any{
		"output_text": " ",
		"output": []any{map[string]any{"type": "message", "content": []any{
			map[string]any{"type": "output_text", "text": "message 正文"},
		}}},
	})
	if fallback.Text != "message 正文" {
		t.Fatalf("空白顶层正文应回退到 message：%+v", fallback)
	}
}

func TestChatResponsesToolResultKeepsCallIDs(t *testing.T) {
	converted := convertToResponsesInput([]map[string]any{
		{"role": "assistant", "content": "", "tool_calls": []any{
			map[string]any{"id": "call_1", "function": map[string]any{"name": "lookup", "arguments": `{"q":"甲"}`}},
		}},
		{"role": "tool", "tool_call_id": "call_1", "content": "结果"},
	})
	var got []map[string]any
	blob := mustJSONBytes(converted.Input)
	if err := json.Unmarshal(blob, &got); err != nil || len(got) != 2 {
		t.Fatalf("Responses 输入结构无法解析：%s", blob)
	}
	if got[0]["type"] != "function_call" || got[0]["call_id"] != "call_1" || got[0]["name"] != "lookup" || got[0]["arguments"] != `{"q":"甲"}` {
		t.Fatalf("助手工具调用没有保留 call_id 与原参数：%v", got[0])
	}
	if got[1]["type"] != "function_call_output" || got[1]["call_id"] != "call_1" || got[1]["output"] != "结果" {
		t.Fatalf("工具结果没有与调用配对：%v", got[1])
	}
}

func chatFrames(t *testing.T, rec *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	frames := []map[string]any{}
	scanner := bufio.NewScanner(strings.NewReader(rec.Body.String()))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var frame map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame); err == nil {
			frames = append(frames, frame)
		}
	}
	return frames
}

func responsesStreamUpstream(t *testing.T, events []string) (*httptest.Server, *httptest.ResponseRecorder) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		for _, event := range events {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
			flusher.Flush()
		}
	}))
	t.Cleanup(upstream.Close)
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-responses", "key": "k", "model": "gpt-x",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}}, "stream": true,
	}))
	return upstream, rec
}

func TestChatResponsesStreamToolsAndTerminal(t *testing.T) {
	events := []string{
		`{"type":"response.output_text.delta","delta":"正文"}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"思考"}`,
		`{"type":"response.output_item.added","output_index":3,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"lookup","arguments":""}}`,
		`{"type":"response.output_item.added","output_index":7,"item":{"id":"fc_2","type":"function_call","call_id":"call_2","name":"clock","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"city\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":7,"delta":"not"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"city\":\"上海\"}"}`,
		`{"type":"response.function_call_arguments.done","output_index":7,"arguments":"not-json"}`,
		`{"type":"response.output_item.done","output_index":3,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"city\":\"上海\"}"}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
	}
	_, rec := responsesStreamUpstream(t, events)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	frames := chatFrames(t, rec)
	done, errors, texts, reasoning := 0, 0, "", ""
	var final map[string]any
	for _, frame := range frames {
		switch frame["type"] {
		case "done":
			done++
			final, _ = frame["final"].(map[string]any)
		case "error":
			errors++
		case "text":
			texts += anyText(frame["text"])
		case "reasoning":
			reasoning += anyText(frame["text"])
		}
	}
	if errors != 0 || done != 1 || final == nil {
		t.Fatalf("completed 应由唯一的成功结果收尾：errors=%d done=%d frames=%v", errors, done, frames)
	}
	if texts != "正文" || reasoning != "思考" {
		t.Fatalf("正文或思考增量错误：text=%q reasoning=%q", texts, reasoning)
	}
	if final["finishReason"] != "completed" {
		t.Fatalf("结束原因错误：%v", final)
	}
	calls, _ := final["toolCalls"].([]any)
	if len(calls) != 2 {
		t.Fatalf("应保留两个工具调用：%v", calls)
	}
	first := calls[0].(map[string]any)
	second := calls[1].(map[string]any)
	if first["id"] != "call_1" || first["name"] != "lookup" || first["raw"] != `{"city":"上海"}` || first["badArgs"] != false {
		t.Fatalf("item_id 关联或完整参数快照错误：%v", first)
	}
	if second["id"] != "call_2" || second["name"] != "clock" || second["raw"] != "not-json" || second["badArgs"] != true {
		t.Fatalf("output_index 关联或非法参数标记错误：%v", second)
	}
}

func TestChatResponsesStreamFailedAndIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  string
		code   string
		needle string
	}{
		{
			name:  "failed",
			event: `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"上游炸了"}}}`,
			code:  "server_error", needle: "上游炸了",
		},
		{
			name:   "incomplete",
			event:  `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`,
			needle: "max_output_tokens",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, rec := responsesStreamUpstream(t, []string{
				`{"type":"response.output_text.delta","delta":"半截"}`,
				tc.event,
				`{"type":"response.completed","response":{"status":"completed"}}`,
			})
			frames := chatFrames(t, rec)
			errors, done := 0, 0
			for _, frame := range frames {
				switch frame["type"] {
				case "error":
					errors++
					if tc.code != "" && frame["code"] != tc.code {
						t.Fatalf("错误码没有取上游值：%v", frame)
					}
					if !strings.Contains(anyText(frame["message"]), tc.needle) {
						t.Fatalf("错误文案没有带上游原因：%v", frame)
					}
					if anyText(frame["status"]) != "" && anyText(frame["status"]) != "0" {
						t.Fatalf("失败终态不得伪造上游 HTTP 状态：%v", frame)
					}
				case "done":
					done++
				}
			}
			if errors != 1 || done != 0 {
				t.Fatalf("%s 应只报一次失败且不得补成功 final：errors=%d done=%d frames=%v", tc.name, errors, done, frames)
			}
		})
	}
}

func TestStripThinkTagsForms(t *testing.T) {
	// 与前端 stripThinkTags 同义：三种成对标签都剥；DeepSeek 特殊格式按既有逻辑剥。
	cases := [][2]string{
		{"前<think>思考</think>后", "前后"},
		{"前[think]思考[/think]后", "前后"},
		{"前<thinking>思考</thinking>后", "前后"},
		{"前<think>一</think>中<think>二</think>后", "前中后"},
		{"前 thinking 想<｜end▁of▁thinking｜>后", "前后"},
		// 截断的（没有闭合标记）保留原文，与前端一致。
		{"前<think>思考", "前<think>思考"},
		// 英文正文里的 " thinking" 不是思考标记，找不到结束标记时不能截断后半句。
		{"I am thinking about it", "I am thinking about it"},
	}
	for _, tc := range cases {
		if got := stripThinkTags(tc[0]); got != tc[1] {
			t.Fatalf("stripThinkTags(%q) = %q，期望 %q", tc[0], got, tc[1])
		}
	}
}

func TestProviderChatTraceSummaries(t *testing.T) {
	// 主链路不走 /api/relay 后，trace 必须埋在 provider 管道与流式路径里——
	// 否则主日志永远没有「提问/回复」摘要，排查"上游为什么拒、回复为什么断"没有原料。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"回答正文"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	dir := t.TempDir()
	logger := logx.New(dir, true)
	h := New(logger)
	defer logger.Close()
	base := map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "k", "model": "m",
		"messages": []any{map[string]any{"role": "user", "content": "今天天气怎么样"}},
	}

	// 非流式：fetchProvider 管道里的 traceExchange。
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, base))
	if chatBody(t, rec)["text"] != "回答正文" {
		t.Fatalf("请求应成功：%s", rec.Body.String())
	}
	// 流式：handleChatStream 结束时的 traceExchange。
	rec = httptest.NewRecorder()
	streamBody := map[string]any{}
	for k, v := range base {
		streamBody[k] = v
	}
	streamBody["stream"] = true
	h.HandleProviderChat(rec, providerRequest(t, streamBody))
	if !strings.Contains(rec.Body.String(), `"type":"done"`) {
		t.Fatalf("流式应正常收尾：%s", rec.Body.String())
	}

	blob := readLogFiles(t, dir)
	if !strings.Contains(blob, "提问：") || !strings.Contains(blob, "今天天气怎么样") {
		t.Fatalf("主链路应留提问摘要：%s", blob)
	}
	if got := strings.Count(blob, "回复："); got < 2 {
		t.Fatalf("非流式与流式各应留一条回复摘要，实际 %d：%s", got, blob)
	}
	if !strings.Contains(blob, "回答正文") {
		t.Fatalf("回复摘要应含正文：%s", blob)
	}
}

func readLogFiles(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out.Write(data)
	}
	return out.String()
}

// HTTP 200 但 body 带业务错误码（MiniMax 的 base_resp、网关自编 code）：
// 必须回失败信封而不是顺着 2xx 解析成空文本，否则用户只看到「空回复」。
func TestChatBusinessFailureEnvelope(t *testing.T) {
	newH := New(logx.Discard())
	// base_resp 形状
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"base_resp":{"status_code":1002,"status_msg":"余额不足"}}`))
	}))
	defer upstream.Close()
	rec := httptest.NewRecorder()
	newH.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "key": "k", "model": "m1",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	payload := chatBody(t, rec)
	if payload["ok"] != false || payload["status"] != float64(1002) || payload["baseRespCode"] != float64(1002) || payload["message"] != "余额不足" {
		t.Fatalf("base_resp 业务失败应回失败信封：%v", payload)
	}

	// 顶层 code 字符串形态（4xx/5xx）
	upstreamCode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":"500","message":"网关炸了"}`))
	}))
	defer upstreamCode.Close()
	recCode := httptest.NewRecorder()
	newH.HandleProviderChat(recCode, providerRequest(t, map[string]any{
		"baseUrl": upstreamCode.URL + "/v1", "key": "k", "model": "m1",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	payloadCode := chatBody(t, recCode)
	if payloadCode["ok"] != false || payloadCode["status"] != float64(500) || payloadCode["code"] != "500" {
		t.Fatalf("code 业务失败应回失败信封：%v", payloadCode)
	}

	// code 为成功占位（"0"）不误伤
	upstreamZero := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":"0","choices":[{"message":{"content":"正常回复"},"finish_reason":"stop"}]}`))
	}))
	defer upstreamZero.Close()
	recZero := httptest.NewRecorder()
	newH.HandleProviderChat(recZero, providerRequest(t, map[string]any{
		"baseUrl": upstreamZero.URL + "/v1", "key": "k", "model": "m1",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	payloadZero := chatBody(t, recZero)
	if payloadZero["ok"] != true || payloadZero["text"] != "正常回复" {
		t.Fatalf("code=0 是成功占位，不能误伤：%v", payloadZero)
	}
}

// 流式路径对同一类业务失败同口径：SSE 头还没写，回 JSON 失败信封。
func TestChatStreamBusinessFailureEnvelope(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"base_resp":{"status_code":1002,"status_msg":"余额不足"}}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "key": "k", "model": "m1", "stream": true,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	if strings.Contains(strings.ToLower(rec.Header().Get("Content-Type")), "event-stream") {
		t.Fatalf("业务失败应回 JSON 信封而非 SSE：%v", rec.Header())
	}
	payload := chatBody(t, rec)
	if payload["ok"] != false || payload["status"] != float64(1002) || payload["baseRespCode"] != float64(1002) {
		t.Fatalf("流式业务失败信封：%v", payload)
	}
}

// thinking 被点名剥掉时 reasoning_effort 是连带删除：记忆必须同步覆盖，
// 否则下一个请求 reasoning_effort 仍首发，再吃一次同样的 400。
func TestChatThinkingRejectionMemoryCoversReasoningEffort(t *testing.T) {
	var secondBody map[string]any
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unknown parameter: thinking","param":"thinking"}}`))
			return
		}
		secondBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	reqPayload := map[string]any{
		"baseUrl": upstream.URL + "/v1", "key": "k", "model": "m1", "thinking": true, "thinkingEffort": "high",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, reqPayload))
	if chatBody(t, rec)["ok"] != true {
		t.Fatalf("剥参重试应成功：%s", rec.Body.String())
	}
	rec2 := httptest.NewRecorder()
	h.HandleProviderChat(rec2, providerRequest(t, reqPayload))
	if chatBody(t, rec2)["ok"] != true {
		t.Fatalf("第二次请求应成功：%s", rec2.Body.String())
	}
	if _, has := secondBody["thinking"]; has {
		t.Fatalf("记忆应挡住 thinking：%v", secondBody)
	}
	if _, has := secondBody["reasoning_effort"]; has {
		t.Fatalf("记忆应连带挡住 reasoning_effort：%v", secondBody)
	}
}

// 页面显式给的 timeoutMs 在流式路径与非流式同口径生效（钳制在 clampTimeout）。
func TestChatStreamHonorsTimeoutMs(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(4 * time.Second)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"late"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	started := time.Now()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "key": "k", "model": "m1", "stream": true, "timeoutMs": 1500,
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	elapsed := time.Since(started)
	if elapsed >= 3*time.Second {
		t.Fatalf("流式应在 timeoutMs（钳到 1.5s）附近掐断，实际 %v", elapsed)
	}
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("应为 502 超时信封：%d %s", rec.Code, rec.Body.String())
	}
}

// 空 Key 是合法配置（本地网关 / 免鉴权中转）：请求直接发，鉴权由上游判定。
func TestChatKeylessUpstreamAllowed(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"无鉴权"}}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderChat(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiFormat": "openai-compatible", "key": "",
		"model": "m", "messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}))
	if rec.Code != http.StatusOK || chatBody(t, rec)["text"] != "无鉴权" {
		t.Fatalf("空 Key 应放行：%d %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "" {
		t.Fatalf("空 Key 不应带 Authorization：%q", gotAuth)
	}
}
