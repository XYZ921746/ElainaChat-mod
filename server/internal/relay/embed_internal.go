package relay

// Embed 是给服务端内部调用的嵌入出口（记忆索引重建用）：与 /api/provider/embeddings 同一套
// 目标校验、认证头与响应解析，但不需要 http.ResponseWriter —— 调用方是后台任务，不是一次请求。
//
// 页面配置的嵌入 provider（baseUrl / model / keyRef）由调用方从 store 读出来传进来，
// 与代理端点共用 providerModelTarget 的校验与 keyRef 解析，避免两套行为分叉。

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"
)

const embedInternalTimeout = 60 * time.Second

// EmbedRequest 是一次嵌入调用所需的全部参数。
type EmbedRequest struct {
	BaseURL string
	Model   string
	Key     string
	KeyRef  string
	Input   []string
	// RemoteAddr 是触发这次调用的 HTTP 客户端来源（r.RemoteAddr）。
	// 嵌入的 baseUrl 可能来自请求体，公网来源不允许拿它打内网 —— 与代理端点同口径；
	// 留空（没有触发请求的后台任务）按本机处理，保持既有行为。
	RemoteAddr string
}

// EmbedResult 是归一化后的嵌入结果。
type EmbedResult struct {
	Embeddings [][]float64
	Dims       int
	Model      string
}

// Embed 调用 OpenAI 兼容的 /embeddings。失败返回错误（调用方决定降级或中止）。
func (h *Handler) Embed(ctx context.Context, req EmbedRequest) (EmbedResult, error) {
	key, keyOK := h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		return EmbedResult{}, errKeyUnresolved
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	model := strings.TrimSpace(req.Model)
	if key == "" {
		return EmbedResult{}, errMissingKey
	}
	if baseURL == "" {
		return EmbedResult{}, errMissingBaseURL
	}
	if model == "" {
		return EmbedResult{}, errMissingModel
	}
	if len(req.Input) == 0 {
		return EmbedResult{}, errMissingInput
	}
	remote := strings.TrimSpace(req.RemoteAddr)
	if remote == "" {
		remote = "127.0.0.1"
	}
	target, allowInternal, status, message := h.resolveTarget(ctx, baseURL+"/embeddings", remote)
	if status != 0 {
		return EmbedResult{}, &embedError{message: message}
	}
	body := mustJSONBytes(map[string]any{"model": model, "input": req.Input})
	headers := map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}
	reqCtx, cancel := context.WithTimeout(ctx, embedInternalTimeout)
	defer cancel()
	resp, _, err := h.do(reqCtx, target, http.MethodPost, headers, body, embedInternalTimeout, allowInternal, false)
	if err != nil {
		return EmbedResult{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, providerResultMax+1))
	if err != nil {
		return EmbedResult{}, err
	}
	if len(raw) > providerResultMax {
		return EmbedResult{}, &embedError{message: "嵌入响应过大"}
	}
	payload, _ := decodeJSONObject(raw)
	if !isSuccessStatus(resp.StatusCode) {
		message := providerErrorMessage(payload)
		if message == "" {
			message = "嵌入请求失败（HTTP " + itoa(resp.StatusCode) + "）"
		}
		return EmbedResult{}, &embedError{status: resp.StatusCode, message: message}
	}
	embeddings := parseEmbeddings(payload)
	if len(embeddings) == 0 {
		return EmbedResult{}, errEmptyEmbeddings
	}
	return EmbedResult{Embeddings: embeddings, Dims: len(embeddings[0]), Model: model}, nil
}

type embedError struct {
	status  int
	message string
}

func (e *embedError) Error() string { return e.message }

var (
	errKeyUnresolved   = &embedError{message: "API Key 还没同步到服务端"}
	errMissingKey      = &embedError{message: "缺少嵌入服务的 API Key"}
	errMissingBaseURL  = &embedError{message: "缺少嵌入服务的接口地址"}
	errMissingModel    = &embedError{message: "缺少嵌入服务的模型名"}
	errMissingInput    = &embedError{message: "缺少嵌入输入"}
	errEmptyEmbeddings = &embedError{message: "嵌入接口没有返回向量"}
)
