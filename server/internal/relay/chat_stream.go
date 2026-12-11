package relay

// 流式对话：服务端读上游 SSE、按协议解析增量，再以统一帧写回页面。
// 页面不再解析三套协议，只认 {type: delta|toolcall|done|error}。
// 上游不是 SSE（错误体、网关忽略 stream 直接回 JSON）时按非流式处理：先回 done 帧再补最终结果，
// 与前端原先「流式失败静默退回非流式」的效果一致，但判断只有这一处。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type chatStreamFrame struct {
	Type         string         `json:"type"`
	Kind         string         `json:"kind,omitempty"`
	Text         string         `json:"text,omitempty"`
	Part         map[string]any `json:"part,omitempty"`
	FinishReason string         `json:"finishReason,omitempty"`
	Status       int            `json:"status,omitempty"`
	Message      string         `json:"message,omitempty"`
	Code         string         `json:"code,omitempty"`
	BaseRespCode int            `json:"baseRespCode,omitempty"`
	// Final 只在「上游不支持流式」时出现：整段结果一次给出。
	Final *chatResult `json:"final,omitempty"`
}

func (h *Handler) handleChatStream(w http.ResponseWriter, r *http.Request, req chatRequest, format, baseURL string) {
	endpoint, headers, body, err := buildChatRequest(req, format, baseURL, true)
	if err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, err.Error())
		return
	}
	target, allowInternal, status, message := h.resolveTarget(r.Context(), endpoint, r.RemoteAddr)
	if status != 0 {
		writeProviderFailure(w, status, 0, "", message)
		return
	}
	// 超时与非流式 doChatRequest 同口径：开思考时首字可能等几分钟（与页面 CHAT_TIMEOUT_* 同量级），
	// 页面对长尾请求显式给的 timeoutMs 在两条路径上都要生效（钳制在 clampTimeout 里）。
	timeout := chatTimeoutFor(req.Thinking)
	if req.TimeoutMs > 0 {
		timeout = clampTimeout(req.TimeoutMs)
	}
	ctx, cancel := context.WithTimeout(r.Context(), TimeoutMax)
	defer cancel()
	stopWatch := watchDisconnect(r, cancel)
	defer stopWatch()

	// 400 点名参数 → 剥掉重试：页面默认走流式，严格网关下不剥的话每次对话都在这里失败，
	// 且拒收记忆（removeChatParam 里记）学不到，之后每轮都重付同样的 400。与非流式 doChatRequest 同口径。
	attempted := map[string]bool{}
	model := chatRequestModel(req, format, baseURL)
	started := time.Now()
	var upstream *http.Response
	var reqText string
	var requestSent bool
	streamReady := false
	for attempt := 0; attempt < 4; attempt++ {
		blob := mustJSONBytes(body)
		reqText = string(blob)
		upstream, requestSent, err = h.do(ctx, target, http.MethodPost, headers, blob, timeout, allowInternal, false)
		// TLS 握手失败回退：与非流式路径同口径。请求已发出时不重试（重发会产生第二条
		// 相同的 POST），只在确定没发出去时用 TLS 1.2 再试一次。
		if err != nil && retryableTLS(err, requestSent) {
			upstream, _, err = h.do(ctx, target, http.MethodPost, headers, blob, timeout, allowInternal, true)
			if err == nil {
				h.log.Infof("Chat", "TLS 握手失败，已用 TLS 1.2 重试成功 %s", target.Host)
			}
		}
		if err != nil {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				return
			}
			h.traceRequest(http.MethodPost, target, reqText)
			writeProviderFailure(w, http.StatusBadGateway, 0, codeUpstreamUnavailable, "无法连接上游："+relayFailure(err, timeout))
			return
		}
		contentType := strings.ToLower(upstream.Header.Get("Content-Type"))
		if isSuccessStatus(upstream.StatusCode) && strings.Contains(contentType, "text/event-stream") {
			defer upstream.Body.Close()
			streamReady = true
			break
		}
		// 非 SSE：把整段读完再判断 —— 成功时是「网关忽略 stream 直接回 JSON」，
		// 失败时可能是 400 点名参数（剥掉重试）或普通错误（原样透传）。
		raw, readErr := io.ReadAll(io.LimitReader(upstream.Body, providerResultMax+1))
		_ = upstream.Body.Close()
		if readErr != nil || len(raw) > providerResultMax {
			writeProviderFailure(w, http.StatusBadGateway, upstream.StatusCode, codeUpstreamUnavailable, "上游响应读取失败或过大")
			return
		}
		// 每次真实发出的上游往返都留 trace（含 400 点名了哪个参数——排严格网关问题全靠它）。
		h.traceExchange(http.MethodPost, target, reqText, upstream.StatusCode, time.Since(started), string(raw))
		payload, _ := decodeJSONObject(raw)
		if isSuccessStatus(upstream.StatusCode) {
			// HTTP 200 + 业务错误码（base_resp / code 字段）：与非流式路径同口径写成失败信封，
			// 不能顺着 2xx 解析成空文本的 done 帧 —— 半截错误对用户就是「空回复」。
			if bizStatus, bad := chatBusinessFailure(payload); bad {
				writeChatUpstreamFailure(w, bizStatus, payload, raw)
				return
			}
			result := parseChatPayload(format, payload)
			writeChatSSEHeaders(w)
			writeChatFrame(w, chatStreamFrame{Type: "done", FinishReason: result.FinishReason, Final: &result})
			flush(w)
			return
		}
		if upstream.StatusCode == http.StatusBadRequest && format == "openai-compatible" {
			param := rejectedChatParam(payload, raw)
			if param != "" && !attempted[param] {
				attempted[param] = true
				removeChatParam(body, param, baseURL, model)
				continue
			}
		}
		writeChatUpstreamFailure(w, upstream.StatusCode, payload, raw)
		return
	}
	if !streamReady {
		// 四轮都被 400 点名不同的新参数：剥无可剥。SSE 头还没写，此时回 JSON 失败信封是安全的；
		// 直接返回会留给页面一个 200 空 body。
		writeProviderFailure(w, http.StatusBadGateway, http.StatusBadRequest, codeUpstreamUnavailable,
			"上游连续拒绝了请求参数（已尝试剥掉 thinking / reasoning_effort / tools / temperature / top_p 重试），请检查网关的参数支持范围")
		return
	}

	writeChatSSEHeaders(w)
	flush(w)
	// 空闲超时贯穿读流阶段：上游两块数据之间卡死时必须断开，否则页面要等到 10 分钟硬顶。
	idleBody, stopIdle := newIdleReader(upstream.Body, timeout)
	defer stopIdle()
	acc := newChatAccumulator()
	var responses *responsesStream
	if format == "openai-responses" {
		responses = newResponsesStream(acc)
	}
	scanner := bufio.NewScanner(idleBody)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	// 流式响应没有"整段原文"可交给 trace：边读边攒一份截断副本，
	// 结束时用累积结果合成 upstream 形状的摘要（extractReplyText 认这个形状）。
	var traceBuf strings.Builder
	eventName := ""
	dataLines := []string{}
	emit := func(event, data string) bool {
		var frames []chatStreamFrame
		if responses != nil {
			frames = responses.frames(event, data)
		} else {
			frames = extractChatFrames(format, event, data)
		}
		for _, frame := range frames {
			if frame.Type == "text" || frame.Type == "reasoning" {
				acc.appendDelta(frame.Kind, frame.Text)
			} else if frame.Type == "toolcall" && responses == nil {
				acc.accumulate(frame.Part)
			} else if frame.Type == "done" && frame.FinishReason != "" {
				acc.finishReason = frame.FinishReason
			}
			writeChatFrame(w, frame)
		}
		flush(w)
		return true
	}
	for scanner.Scan() {
		line := scanner.Text()
		if traceBuf.Len() < TraceAccumMax {
			traceBuf.WriteString(line)
			traceBuf.WriteByte('\n')
		}
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			if len(dataLines) > 0 {
				emit(eventName, strings.Join(dataLines, "\n"))
			}
			eventName, dataLines = "", nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if len(dataLines) > 0 {
		emit(eventName, strings.Join(dataLines, "\n"))
	}
	if responses != nil && responses.terminal {
		h.traceExchange(http.MethodPost, target, reqText, http.StatusOK, time.Since(started), responses.traceText())
		if responses.failed {
			return
		}
		result := responses.result()
		result.ToolsSkipped = len(req.Tools) > 0 && chatToolsRejected(baseURL, chatRequestModel(req, format, baseURL))
		writeChatFrame(w, chatStreamFrame{Type: "done", FinishReason: result.FinishReason, Final: &result})
		flush(w)
		return
	}
	// 断流不是正常完成：空闲看门狗断开、网络中断、上游提前断开都会让 Scan 以错误退出。
	// 这时半截回复必须报 error 帧而不是包上 done 帧发给页面 —— 否则截断的回复会被当成
	// 完整回复渲染，用户无从得知内容缺了尾巴。
	if scanErr := scanner.Err(); scanErr != nil {
		if r.Context().Err() != nil {
			return // 页面自己断了连接，不用回话
		}
		message := "上游连接中断：" + relayFailure(scanErr, timeout)
		if idleBody.timedOut() {
			message = fmt.Sprintf("上游空闲超时：超过 %d 秒没有新数据，连接已断开", int(timeout.Seconds()))
		}
		h.traceExchange(http.MethodPost, target, reqText, http.StatusOK, time.Since(started), chatStreamTraceText(acc))
		h.log.Errorf("Chat", "流式中断（已收到 %d 字）：%s", traceBuf.Len(), message)
		writeChatFrame(w, chatStreamFrame{Type: "error", Status: http.StatusBadGateway, Message: message})
		flush(w)
		return
	}
	// 上游正常收尾也补一个 done：页面据此收尾，不必依赖 finish_reason 一定出现。
	result := acc.result()
	result.ToolsSkipped = len(req.Tools) > 0 && chatToolsRejected(baseURL, chatRequestModel(req, format, baseURL))
	h.traceExchange(http.MethodPost, target, reqText, http.StatusOK, time.Since(started), chatStreamTraceText(acc))
	writeChatFrame(w, chatStreamFrame{Type: "done", FinishReason: result.FinishReason, Final: &result})
	flush(w)
}

// chatStreamTraceText 把流式累积结果合成 upstream 形状的响应文本，交给 traceExchange
// 抽取「回复」摘要：trace 的解析器认 openai-chat 形状，统一帧不认。
// 思考与工具调用也一并入文 —— 排查"为什么只调工具不说话"需要看得到这两样。
func chatStreamTraceText(acc *chatAccumulator) string {
	return chatResultTraceText(acc.result())
}

func chatResultTraceText(result chatResult) string {
	content := ""
	if reasoning := result.Reasoning; reasoning != "" {
		content += "[思考] " + reasoning + "\n"
	}
	content += result.Text
	for _, call := range result.ToolCalls {
		if call.Name != "" {
			content += "\n[工具调用] " + call.Name + "(" + call.Raw + ")"
		}
	}
	return string(mustJSONBytes(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"content": content}}},
	}))
}

// idleReader 把「读到数据就续期」做进 Read 本身：上游两块之间卡死时关闭 body，
// 让 scanner 的 Scan 立即返回，不必等 10 分钟硬顶。
type idleReader struct {
	body io.ReadCloser
	idle time.Duration
	last atomic.Int64
	// fired 区分「看门狗主动断开」与「网络/上游自己断」：两者的报错文案不同，
	// 前者是"上游卡住了"，后者是"连接断了"，混在一起用户没法判断该重试还是该检查网络。
	fired atomic.Bool
}

func newIdleReader(body io.ReadCloser, idle time.Duration) (*idleReader, func()) {
	reader := &idleReader{body: body, idle: idle}
	reader.last.Store(time.Now().UnixNano())
	if idle <= 0 {
		return reader, func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if time.Since(time.Unix(0, reader.last.Load())) > idle {
					reader.fired.Store(true)
					_ = body.Close()
					return
				}
			}
		}
	}()
	return reader, func() {
		close(done)
		<-finished
	}
}

func (r *idleReader) timedOut() bool { return r.fired.Load() }

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.last.Store(time.Now().UnixNano())
	}
	return n, err
}

func writeChatSSEHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
}

func writeChatFrame(w http.ResponseWriter, frame chatStreamFrame) {
	blob, err := json.Marshal(frame)
	if err != nil {
		return
	}
	_, _ = io.WriteString(w, "data: "+string(blob)+"\n\n")
}

// extractChatFrames 把一条上游 SSE 事件翻成统一帧；与 chat-stream.js 的三个 extractor 同口径。
func extractChatFrames(format, event, data string) []chatStreamFrame {
	payload, ok := decodeJSONObject([]byte(strings.TrimSpace(data)))
	if !ok {
		return nil
	}
	switch format {
	case "anthropic":
		kind := anyText(payload["type"])
		if kind == "" {
			kind = event
		}
		switch kind {
		case "content_block_delta":
			delta, _ := payload["delta"].(map[string]any)
			switch anyText(delta["type"]) {
			case "thinking_delta":
				if text := anyText(delta["thinking"]); text != "" {
					return []chatStreamFrame{{Type: "reasoning", Kind: "reasoning", Text: text}}
				}
			case "text_delta":
				if text := anyText(delta["text"]); text != "" {
					return []chatStreamFrame{{Type: "text", Kind: "text", Text: text}}
				}
			case "input_json_delta":
				return []chatStreamFrame{{Type: "toolcall", Part: map[string]any{
					"index":    payload["index"],
					"function": map[string]any{"arguments": anyText(delta["partial_json"])},
				}}}
			}
		case "content_block_start":
			block, _ := payload["content_block"].(map[string]any)
			if anyText(block["type"]) == "tool_use" {
				return []chatStreamFrame{{Type: "toolcall", Part: map[string]any{
					"index": payload["index"], "id": anyText(block["id"]), "type": "function",
					"function": map[string]any{"name": anyText(block["name"]), "arguments": ""},
				}}}
			}
		case "message_delta":
			delta, _ := payload["delta"].(map[string]any)
			if reason := anyText(delta["stop_reason"]); reason != "" {
				return []chatStreamFrame{{Type: "done", FinishReason: reason}}
			}
		case "message_stop":
			return []chatStreamFrame{{Type: "done"}}
		}
	case "openai-responses":
		kind := anyText(payload["type"])
		if kind == "" {
			kind = event
		}
		switch kind {
		case "response.output_text.delta":
			if text := anyText(payload["delta"]); text != "" {
				return []chatStreamFrame{{Type: "text", Kind: "text", Text: text}}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if text := anyText(payload["delta"]); text != "" {
				return []chatStreamFrame{{Type: "reasoning", Kind: "reasoning", Text: text}}
			}
		}
	default:
		choices, _ := payload["choices"].([]any)
		if len(choices) == 0 {
			return nil
		}
		choice, _ := choices[0].(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		frames := []chatStreamFrame{}
		reasoning := anyText(delta["reasoning_content"])
		if reasoning == "" {
			reasoning = anyText(delta["reasoning"])
		}
		if reasoning != "" {
			frames = append(frames, chatStreamFrame{Type: "reasoning", Kind: "reasoning", Text: reasoning})
		}
		if text := anyText(delta["content"]); text != "" {
			frames = append(frames, chatStreamFrame{Type: "text", Kind: "text", Text: text})
		}
		if parts, ok := delta["tool_calls"].([]any); ok {
			for _, raw := range parts {
				part, _ := raw.(map[string]any)
				frames = append(frames, chatStreamFrame{Type: "toolcall", Part: part})
			}
		}
		if reason := anyText(choice["finish_reason"]); reason != "" {
			frames = append(frames, chatStreamFrame{Type: "done", FinishReason: reason})
		}
		return frames
	}
	return nil
}

// responsesStream 只服务 openai-responses：function item 的标识、参数与终态语义
// 都与另外两套协议不同，共用的增量累积器无法表达“完整快照覆盖增量”。
type responsesStream struct {
	acc      *chatAccumulator
	byIndex  map[int]*responsesStreamTool
	byItem   map[string]*responsesStreamTool
	order    []*responsesStreamTool
	terminal bool
	failed   bool
}

type responsesStreamTool struct {
	id        string
	name      string
	arguments string
	index     int
	announced bool
}

func newResponsesStream(acc *chatAccumulator) *responsesStream {
	return &responsesStream{
		acc:     acc,
		byIndex: map[int]*responsesStreamTool{},
		byItem:  map[string]*responsesStreamTool{},
	}
}

func responsesOutputIndex(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || number < 0 {
		return 0, false
	}
	return int(number), true
}

// toolFor 用 item_id 优先、output_index 兜底定位工具记录。
// 两个键都登记，后续事件缺其中一个时仍能落到同一条记录上。
func (s *responsesStream) toolFor(payload, item map[string]any) *responsesStreamTool {
	itemID := firstText(payload["item_id"], item["id"])
	index, hasIndex := responsesOutputIndex(payload["output_index"])
	var rec *responsesStreamTool
	if itemID != "" {
		rec = s.byItem[itemID]
	}
	if rec == nil && hasIndex {
		rec = s.byIndex[index]
	}
	if rec == nil {
		rec = &responsesStreamTool{index: len(s.order)}
		if hasIndex {
			rec.index = index
		}
		s.order = append(s.order, rec)
	}
	if itemID != "" {
		s.byItem[itemID] = rec
	}
	if id := anyText(item["id"]); id != "" {
		s.byItem[id] = rec
	}
	if hasIndex {
		s.byIndex[index] = rec
	}
	if callID := anyText(item["call_id"]); callID != "" {
		rec.id = callID
	} else if rec.id == "" {
		rec.id = anyText(item["id"])
	}
	if name := anyText(item["name"]); name != "" {
		rec.name = name
	}
	if args, exists := item["arguments"]; exists && args != nil {
		rec.arguments = anyText(args)
	}
	return rec
}

func (s *responsesStream) frames(event, data string) []chatStreamFrame {
	payload, ok := decodeJSONObject([]byte(strings.TrimSpace(data)))
	if !ok || s.terminal {
		return nil
	}
	kind := firstText(payload["type"], event)
	switch kind {
	case "response.output_text.delta":
		if text := anyText(payload["delta"]); text != "" {
			return []chatStreamFrame{{Type: "text", Kind: "text", Text: text}}
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if text := anyText(payload["delta"]); text != "" {
			return []chatStreamFrame{{Type: "reasoning", Kind: "reasoning", Text: text}}
		}
	case "response.output_item.added":
		item, _ := payload["item"].(map[string]any)
		if anyText(item["type"]) != "function_call" {
			return nil
		}
		rec := s.toolFor(payload, item)
		if rec.announced {
			return nil
		}
		rec.announced = true
		return []chatStreamFrame{{Type: "toolcall", Part: map[string]any{
			"index": rec.index, "id": rec.id, "type": "function",
			"function": map[string]any{"name": rec.name, "arguments": ""},
		}}}
	case "response.function_call_arguments.delta":
		rec := s.toolFor(payload, nil)
		rec.arguments += anyText(payload["delta"])
	case "response.function_call_arguments.done":
		rec := s.toolFor(payload, nil)
		if args, exists := payload["arguments"]; exists && args != nil {
			rec.arguments = anyText(args)
		}
	case "response.output_item.done":
		item, _ := payload["item"].(map[string]any)
		if anyText(item["type"]) == "function_call" {
			s.toolFor(payload, item)
		}
	case "response.completed":
		s.terminal = true
		s.acc.finishReason = "completed"
	case "response.failed", "response.incomplete":
		s.terminal = true
		s.failed = true
		response, _ := payload["response"].(map[string]any)
		if response == nil {
			response = payload
		}
		message := providerErrorMessage(response)
		if message == "" {
			message = providerErrorMessage(payload)
		}
		if kind == "response.incomplete" {
			reason := anyText(nestedValue(response, "incomplete_details", "reason"))
			if message == "" {
				message = "上游返回的响应不完整"
			}
			if reason != "" {
				message += "（原因：" + reason + "）"
			}
		} else if message == "" {
			message = "上游返回了失败终态"
		}
		code := firstText(nestedValue(response, "error", "code"), nestedValue(payload, "error", "code"))
		return []chatStreamFrame{{Type: "error", Message: message, Code: code}}
	}
	return nil
}

func (s *responsesStream) result() chatResult {
	result := s.acc.result()
	result.ToolCalls = []chatToolCall{}
	for _, rec := range s.order {
		if rec.name == "" {
			continue
		}
		result.ToolCalls = append(result.ToolCalls, makeToolCall(rec.id, rec.name, rec.arguments))
	}
	result.FinishReason = "completed"
	return result
}

func (s *responsesStream) traceText() string {
	return chatResultTraceText(s.result())
}

type chatAccumulator struct {
	text         strings.Builder
	reasoning    strings.Builder
	toolCalls    map[int]map[string]any
	order        []int
	finishReason string
}

func newChatAccumulator() *chatAccumulator {
	return &chatAccumulator{toolCalls: map[int]map[string]any{}}
}

func (a *chatAccumulator) appendDelta(kind, text string) {
	if kind == "reasoning" {
		a.reasoning.WriteString(text)
		return
	}
	a.text.WriteString(text)
}

func (a *chatAccumulator) accumulate(part map[string]any) {
	if part == nil {
		return
	}
	index := 0
	if value, ok := part["index"].(float64); ok {
		index = int(value)
	} else if len(a.order) > 0 {
		index = a.order[len(a.order)-1]
	}
	rec, exists := a.toolCalls[index]
	if !exists {
		rec = map[string]any{"id": "", "name": "", "arguments": ""}
		a.toolCalls[index] = rec
		a.order = append(a.order, index)
	}
	if id := anyText(part["id"]); id != "" {
		rec["id"] = id
	}
	fn, _ := part["function"].(map[string]any)
	if name := anyText(fn["name"]); name != "" {
		rec["name"] = anyText(rec["name"]) + name
	}
	if args := anyText(fn["arguments"]); args != "" {
		rec["arguments"] = anyText(rec["arguments"]) + args
	}
}

func (a *chatAccumulator) result() chatResult {
	calls := []chatToolCall{}
	for _, index := range a.order {
		rec := a.toolCalls[index]
		name := anyText(rec["name"])
		if name == "" {
			continue
		}
		calls = append(calls, makeToolCall(anyText(rec["id"]), name, anyText(rec["arguments"])))
	}
	return chatResult{
		Text:         a.text.String(),
		Reasoning:    a.reasoning.String(),
		ToolCalls:    calls,
		FinishReason: a.finishReason,
	}
}

// 供非流式路径复用的默认超时（与页面侧 CHAT_TIMEOUT_* 的量级一致）。
func chatTimeoutFor(thinking bool) time.Duration {
	if thinking {
		return 300 * time.Second
	}
	return chatProxyDefaultTimeout
}
