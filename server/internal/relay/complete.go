package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// CompleteChat 是给服务端内部调用方（如外部接口的自动回复）用的非流式对话入口。
//
// 为什么不让调用方自己拼 HTTP：三协议（openai-compatible / anthropic / responses）
// 的请求构造、参数剥离重试、错误文案归一都在本包里，绕开它们去发请求等于把同一套
// 规则复制一份，两边迟早分叉。这里只把「发一次、拿文本」压成一个函数。
//
// 与 HandleProviderChat 的区别：那个是 HTTP 处理器，错误直接写成响应；这里是函数，
// 错误作为返回值交给调用方决定怎么呈现（外部接口的错误要回到日志与状态，不是 HTTP）。
//
// 放行口径：调用来自服务端自身，用回环来源标识，因此可以访问本机 / 局域网上的模型
// （Ollama / LM Studio / 局域网网关这类）。
func (h *Handler) CompleteChat(ctx context.Context, req CompleteRequest) (string, error) {
	baseURL := stripChatFunctionSuffix(req.BaseURL)
	if baseURL == "" {
		return "", errors.New("没有配置对话模型的 API 地址")
	}
	format := normalizeChatFormat(req.APIFormat)

	key := strings.TrimSpace(req.Key)
	if key == "" && req.KeyRef != "" {
		key = h.resolveKey("", req.KeyRef)
	}

	chatReq := chatRequest{
		BaseURL:   baseURL,
		APIFormat: format,
		Key:       key,
		Model:     strings.TrimSpace(req.Model),
		Messages:  req.Messages,
		MaxTokens: req.MaxTokens,
		Thinking:  req.Thinking,
		Stream:    false,
	}

	endpoint, headers, body, err := buildChatRequest(chatReq, format, baseURL, false)
	if err != nil {
		return "", err
	}

	// 这里不是 HTTP handler，没有真实 RemoteAddr。传一个回环地址让 resolveTarget
	// 按「本机来源」放行本机 / 局域网模型（Ollama / LM Studio / 局域网网关）；
	// 传空串会走公网来源判定，回环地址会被直接拒绝。
	target, allowInternal, status, message := h.resolveTarget(ctx, endpoint, "127.0.0.1:0")
	if status != 0 {
		return "", fmt.Errorf("%s", message)
	}
	timeout := chatTimeoutFor(req.Thinking)
	blob := mustJSONBytes(body)
	started := time.Now()
	// 服务端内部调用没有「客户端断开」的概念，用调用方自己的 ctx 控制生命周期。
	upstream, sent, err := h.do(ctx, target, http.MethodPost, headers, blob, timeout, allowInternal, false)
	if err != nil && retryableTLS(err, sent) {
		upstream, _, err = h.do(ctx, target, http.MethodPost, headers, blob, timeout, allowInternal, true)
	}
	if err != nil {
		// 没拿到响应也要留下「提问」：外部接口的自动回复排障时，用户发了什么比失败原因更先要知道。
		h.traceRequest(http.MethodPost, target, string(blob))
		return "", fmt.Errorf("无法连接对话服务：%s", relayFailure(err, timeout))
	}
	defer upstream.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(upstream.Body, providerResultMax+1))
	if readErr != nil {
		h.traceRequest(http.MethodPost, target, string(blob))
		return "", fmt.Errorf("对话服务响应读取失败：%v", readErr)
	}
	h.traceExchange(http.MethodPost, target, string(blob), upstream.StatusCode, time.Since(started), string(raw))
	payload, _ := decodeJSONObject(raw)
	if !isSuccessStatus(upstream.StatusCode) {
		msg := providerErrorMessage(payload)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", upstream.StatusCode)
		}
		return "", fmt.Errorf("对话服务返回失败：%s", msg)
	}
	if bizStatus, bad := chatBusinessFailure(payload); bad {
		msg := providerErrorMessage(payload)
		if msg == "" {
			msg = fmt.Sprintf("业务状态 %d", bizStatus)
		}
		return "", fmt.Errorf("对话服务返回失败：%s", msg)
	}
	result := parseChatPayload(format, payload)
	text := strings.TrimSpace(result.Text)
	if text == "" {
		return "", errors.New("对话服务返回了空回复")
	}
	return text, nil
}

// CompleteRequest 是 CompleteChat 的入参。
type CompleteRequest struct {
	BaseURL   string
	APIFormat string
	// Key 是显式凭据；为空时按 KeyRef 从密钥表取。
	Key       string
	KeyRef    string
	Model     string
	Messages  []map[string]any
	MaxTokens int
	Thinking  bool
}
