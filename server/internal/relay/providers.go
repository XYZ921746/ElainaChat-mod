package relay

// 本文件是 /api/provider/* 三个代理端点的公共管道：请求体读取、目标校验（与 /api/relay
// 共用同一套 SSRF 口径）、上游调用与错误回包。协议细节在 search.go / tts.go / asr.go。
//
// 为什么代理端点在服务端：浏览器直连服务商要过 CORS 预检，音频响应还拿不到二进制；
// 请求构造与响应解析搬到这里后只有一处实现，可被 go test 覆盖。Key 由页面随请求体传入，
// 服务端只用不存、不记日志 —— 密钥表与安卓 Keystore 的语义保持不变。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	searchRequestBodyMax = 256 << 10
	ttsRequestBodyMax    = 20 << 20
	asrRequestBodyMax    = 8 << 20
	// 上游响应上限：音频与搜索结果的正常体积远小于此，超过基本都是异常。
	providerResultMax = 32 << 20
	ttsProxyTimeout   = 120 * time.Second
	asrProxyTimeout   = 20 * time.Second
)

type providerResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

func writeProviderJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	blob, err := json.Marshal(payload)
	if err != nil {
		blob = []byte(`{"ok":false,"status":0,"message":"响应编码失败"}`)
	}
	_, _ = w.Write(blob)
}

// 代理端点的错误码：只写「为什么失败」这个事实，不写怎么措辞。
// 页面按它选文案与补救指引（web/js/core-chat.js 的 getClientErrorPresentation）——
// 判定留在服务端（这里知道确切原因），措辞留在页面（那里知道用户当前在哪一屏）。
// 上游原样透传的失败不编码（传空串），页面继续按文本兜底：后端不确定的事不假装确定。
const (
	codeAppKeyMissing       = "APP_KEY_MISSING"       // 缺 Key（用户没填 / 密钥表没同步）
	codeAppBadURL           = "APP_BAD_URL"           // 地址缺失、非 https、或解析不了
	codeMissingConfig       = "MISSING_CONFIG"        // 缺模型名 / 音色 / 参考音频这类必填配置
	codeMissingInput        = "MISSING_INPUT"         // 缺本次请求的正文（文本、录音、候选文档）
	codeUnsupportedFormat   = "UNSUPPORTED_FORMAT"    // 协议或模型形态不支持（实时流式模型等）
	codeUpstreamEmptyResult = "UPSTREAM_EMPTY_RESULT" // 上游成功但结果是空的（空音频 / 空向量）
	codeUpstreamUnavailable = "UPSTREAM_UNAVAILABLE"  // 连不上上游，或响应读不下来
	codeBadRequest          = "BAD_REQUEST"           // 请求体本身有问题（非 JSON / 过大）
)

// writeProviderFailure 的 httpStatus 是「代理端点自己的答复」，upstreamStatus 是上游回的码：
// 前端按后者做限流/Key 失效等分类，两者分开才能分清「上游 401」与「我们没连上」。
// code 是给页面看的语义（见上面常量）；上游原样透传时传空串。
func writeProviderFailure(w http.ResponseWriter, httpStatus, upstreamStatus int, code, message string) {
	payload := map[string]any{
		"ok": false, "status": upstreamStatus, "message": message,
	}
	if code != "" {
		payload["code"] = code
	}
	// 码同时注记到访问日志：4xx 在日志里本来只有一句 "request failed"，
	// 缺 Key 与请求体坏分不开 —— 排查要靠翻响应才知道是哪一种。
	// 空码（上游原样透传）不注记：留一个光秃秃的 "code=" 只会让日志多一行噪音。
	if code != "" {
		noteResponse(w, "code="+code)
	}
	writeProviderJSON(w, httpStatus, payload)
}

// logNoteWriter 由 httpapi 的请求包装层实现（server.go 的 logWriter）：
// 结构化断言跨包成立，因为方法名是导出的。
type logNoteWriter interface {
	SetLogNote(note string)
}

// noteResponse 把注记写进访问日志；空注记与不支持注记的包装层都安静跳过。
func noteResponse(w http.ResponseWriter, note string) {
	if note == "" {
		return
	}
	if nw, ok := w.(logNoteWriter); ok {
		nw.SetLogNote(note)
	}
}

func readProviderBody(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	if r.Method != http.MethodPost {
		writeProviderFailure(w, http.StatusMethodNotAllowed, 0, codeBadRequest, "只支持 POST")
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, "请求体读取失败")
		return false
	}
	if int64(len(raw)) > limit {
		writeProviderFailure(w, http.StatusRequestEntityTooLarge, 0, codeBadRequest, "请求体过大")
		return false
	}
	if err := json.Unmarshal(raw, target); err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, "请求体不是合法 JSON")
		return false
	}
	return true
}

// fetchProvider 校验目标并发一次上游请求。written=true 表示回包已经写完（校验失败、
// 连不上、响应过大），调用方直接返回即可。
func (h *Handler) fetchProvider(w http.ResponseWriter, r *http.Request, method, rawURL string, headers map[string]string, body []byte, timeout time.Duration, label string) (*providerResponse, bool) {
	target, allowInternal, status, message := h.resolveTarget(r.Context(), rawURL, r.RemoteAddr)
	if status != 0 {
		writeProviderFailure(w, status, 0, "", message)
		return nil, true
	}
	if method == "" {
		method = http.MethodPost
	}
	started := time.Now()
	reqText := string(body)
	ctx, cancel := context.WithTimeout(r.Context(), TimeoutMax)
	defer cancel()
	stopClientWatch := watchDisconnect(r, cancel)
	defer stopClientWatch()
	upstream, sent, err := h.do(ctx, target, method, headers, body, timeout, allowInternal, false)
	if err != nil && retryableTLS(err, sent) {
		upstream, _, err = h.do(ctx, target, method, headers, body, timeout, allowInternal, true)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return nil, true // 客户端自己走了，不用回话
		}
		detail := relayFailure(err, timeout)
		// 连不上也留请求侧追踪：排查"为什么发不出去"时能看到当时要发的是什么。
		h.traceRequest(method, target, reqText)
		h.log.Errorf(label, "上游请求失败 %s -> %s (%dms)", target.Redacted(), detail, time.Since(started).Milliseconds())
		writeProviderFailure(w, http.StatusBadGateway, 0, codeUpstreamUnavailable, "无法连接上游："+detail)
		return nil, true
	}
	defer upstream.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(upstream.Body, providerResultMax+1))
	if readErr != nil || len(raw) > providerResultMax {
		h.log.Errorf(label, "上游响应读取失败或过大 %s", target.Redacted())
		writeProviderFailure(w, http.StatusBadGateway, upstream.StatusCode, codeUpstreamUnavailable, "上游响应读取失败或过大")
		return nil, true
	}
	// trace 与 /api/relay 同一套：主日志一行往返摘要（chat 类另有提问/回复摘要），
	// 追踪日志完整请求/响应 —— 上游报错原因只有这里留得下原文。
	h.traceExchange(method, target, reqText, upstream.StatusCode, time.Since(started), string(raw))
	return &providerResponse{Status: upstream.StatusCode, Header: upstream.Header, Body: raw}, false
}

func writeProviderAudio(w http.ResponseWriter, data []byte, format string) {
	contentType := "audio/wav"
	if format == "mp3" {
		contentType = "audio/mpeg"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// anyText 复刻 JS 的 String(x || ”)：假值当空串，其余按字面量转换。
func anyText(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if !value {
			return ""
		}
		return "true"
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		blob, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return string(blob)
	}
}

// nestedValue 按点号路径取嵌套对象值；中途不是对象时返回 nil。
func nestedValue(root any, path ...string) any {
	current := root
	for _, key := range path {
		obj, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = obj[key]
	}
	return current
}

// providerErrorMessage 按前端 extractProviderErrorMessage 的优先级找上游错误文案；
// 只认字符串（对象型错误体交给调用方给兜底文案）。
func providerErrorMessage(payload map[string]any) string {
	candidates := []any{
		nestedValue(payload, "base_resp", "status_msg"),
		nestedValue(payload, "error", "message"),
		payload["error"],
		payload["message"],
		nestedValue(payload, "detail", "error", "message"),
		nestedValue(payload, "detail", "message"),
		payload["detail"],
		payload["msg"],
	}
	for _, item := range candidates {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func clipRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}
