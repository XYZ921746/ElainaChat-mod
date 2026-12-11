package relay

// 对话协议网关：三套协议（openai-compatible / anthropic / openai-responses）的请求构造、
// 参数兼容、响应解析都收在服务端。页面只发语义请求（messages + 参数 + 工具声明），
// 拿回统一结构（非流式 JSON）或统一 SSE 帧（流式）。
//
// 与 chat-providers.js 的既有行为逐条对齐：思考参数按地址/模型判厂商、严格网关 400 点名参数时
// 剥掉重试、工具声明按协议换形状、空回复单独报错交给页面（normalizeChatReply 仍在页面侧）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chatProxyDefaultTimeout = 120 * time.Second
	chatRequestBodyMax      = 32 << 20
	anthropicMinMaxTokens   = 4096
	anthropicVersionHeader  = "2023-06-01"
	chatDefaultOpenAIModel  = "deepseek-chat"
	chatDefaultAnthropic    = "claude-sonnet-4-20250514"
	chatDefaultResponses    = "gpt-4.1-mini"
)

type chatRequest struct {
	BaseURL        string           `json:"baseUrl"`
	APIFormat      string           `json:"apiFormat"`
	Key            string           `json:"key"`
	KeyRef         string           `json:"keyRef"`
	Model          string           `json:"model"`
	Messages       []map[string]any `json:"messages"`
	MaxTokens      int              `json:"maxTokens"`
	Temperature    *float64         `json:"temperature"`
	TopP           *float64         `json:"topP"`
	Thinking       bool             `json:"thinking"`
	ThinkingEffort string           `json:"thinkingEffort"`
	Tools          []map[string]any `json:"tools"`
	Stream         bool             `json:"stream"`
	// TimeoutMs 是页面对长尾请求显式要的超时（视觉转述明知要等更久）：
	// 缺省按「是否开思考」取档，显式给则钳在 [1s, 10min]。
	TimeoutMs float64 `json:"timeoutMs"`
}

type chatToolCall struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Args    map[string]any `json:"args"`
	BadArgs bool           `json:"badArgs"`
	Raw     string         `json:"raw"`
}

type chatResult struct {
	Text         string         `json:"text"`
	Reasoning    string         `json:"reasoning"`
	ToolCalls    []chatToolCall `json:"toolCalls"`
	FinishReason string         `json:"finishReason"`
	ToolsSkipped bool           `json:"toolsSkipped"`
}

// 严格网关对同一个字段的回答永远是同一个 400：记住后不再首发，省掉白付的往返。
// 进程级记忆（页面刷新不再重置），与前端原先「本次会话内」的语义一致。
var (
	chatRejectedMu       sync.Mutex
	chatRejectedThinking = map[string]bool{} // baseUrl|param
	chatRejectedTools    = map[string]bool{} // baseUrl|model
)

func chatThinkingRejected(baseURL, param string) bool {
	chatRejectedMu.Lock()
	defer chatRejectedMu.Unlock()
	return chatRejectedThinking[baseURL+"|"+param]
}

func noteChatThinkingRejected(baseURL, param string) {
	chatRejectedMu.Lock()
	defer chatRejectedMu.Unlock()
	chatRejectedThinking[baseURL+"|"+param] = true
}

func chatToolsRejected(baseURL, model string) bool {
	chatRejectedMu.Lock()
	defer chatRejectedMu.Unlock()
	return chatRejectedTools[baseURL+"|"+model]
}

func noteChatToolsRejected(baseURL, model string) {
	chatRejectedMu.Lock()
	defer chatRejectedMu.Unlock()
	chatRejectedTools[baseURL+"|"+model] = true
}

// ChatToolsAllowed 供页面查询「该地址+模型是否曾拒收 tools」：
// 拒收记忆现在在服务端，页面据此决定还要不要教标签写法（agent-tools.js 的 shouldTeachTags）。
func (h *Handler) ChatToolsAllowed(baseURL, model string) bool {
	return !chatToolsRejected(stripChatFunctionSuffix(baseURL), strings.TrimSpace(model))
}

// HandleProviderChat 处理 POST /api/provider/chat；stream=true 时回统一 SSE 帧。
func (h *Handler) HandleProviderChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if !readProviderBody(w, r, chatRequestBodyMax, &req) {
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	req.Key = strings.TrimSpace(req.Key)
	format := normalizeChatFormat(req.APIFormat)
	baseURL := stripChatFunctionSuffix(req.BaseURL)
	if baseURL == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppBadURL, "请先在设置中填写 API Base URL")
		return
	}
	// 空 Key 是合法配置（本地网关 / 免鉴权中转）；需要鉴权的服务商由上游回 401。
	if req.Stream {
		h.handleChatStream(w, r, req, format, baseURL)
		return
	}
	h.handleChatOnce(w, r, req, format, baseURL)
}

func normalizeChatFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "anthropic":
		return "anthropic"
	case "openai-responses":
		return "openai-responses"
	default:
		return "openai-compatible"
	}
}

func (h *Handler) handleChatOnce(w http.ResponseWriter, r *http.Request, req chatRequest, format, baseURL string) {
	endpoint, headers, body, err := buildChatRequest(req, format, baseURL, false)
	if err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, err.Error())
		return
	}
	resp := doChatRequest(h, w, r, endpoint, headers, body, req, format, baseURL)
	if resp == nil {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeChatUpstreamFailure(w, resp.Status, payload, resp.Body)
		return
	}
	// HTTP 200 但 body 里带业务错误码的上游（MiniMax 的 base_resp、网关自编的 code 字段）：
	// 不拦住的话会顺着 2xx 分支解析成空文本，用户只看到「空回复」，真实原因全丢。
	if bizStatus, bad := chatBusinessFailure(payload); bad {
		writeChatUpstreamFailure(w, bizStatus, payload, resp.Body)
		return
	}
	result := parseChatPayload(format, payload)
	// tools 因「该网关拒收过」而没发出去时要如实告诉页面：它会据此改教标签写法。
	result.ToolsSkipped = len(req.Tools) > 0 && chatToolsRejected(baseURL, chatRequestModel(req, format, baseURL))
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status,
		"text": result.Text, "reasoning": result.Reasoning,
		"toolCalls": result.ToolCalls, "finishReason": result.FinishReason,
		"toolsSkipped": result.ToolsSkipped,
	})
}

// doChatRequest 发请求并复刻「400 点名参数 → 剥掉重试」：只对 openai-compatible 生效
// （Anthropic / Responses 的字段集合固定，剥参数没有意义）。返回 nil 表示回包已写。
func doChatRequest(h *Handler, w http.ResponseWriter, r *http.Request, endpoint string, headers map[string]string, body map[string]any, req chatRequest, format, baseURL string) *providerResponse {
	// 超时与流式路径同口径按是否开思考分开给：开思考时首字可能等几分钟，
	// 固定 120s 会把"网关强制开思考 + 模型先想再答"的长请求掐断在半路。
	// 页面对已知的长尾请求（视觉转述）显式给 timeoutMs，缺省仍按思考档。
	timeout := chatTimeoutFor(req.Thinking)
	if req.TimeoutMs > 0 {
		timeout = clampTimeout(req.TimeoutMs)
	}
	model := chatRequestModel(req, format, baseURL)
	attempted := map[string]bool{}
	for attempt := 0; attempt < 4; attempt++ {
		blob := mustJSONBytes(body)
		resp, written := h.fetchProvider(w, r, http.MethodPost, endpoint, headers, blob, timeout, "Chat")
		if written {
			return nil
		}
		if resp.Status != http.StatusBadRequest || format != "openai-compatible" {
			return resp
		}
		payload, _ := decodeJSONObject(resp.Body)
		param := rejectedChatParam(payload, resp.Body)
		if param == "" || attempted[param] {
			return resp
		}
		attempted[param] = true
		removeChatParam(body, param, baseURL, model)
	}
	// 四轮都被 400 点名不同的新参数：剥无可剥。这里必须写出失败回包 —— 返回 nil 会被
	// handleChatOnce 当成"回包已写"，页面拿到 200 空 body 再 JSON.parse 失败。
	writeProviderFailure(w, http.StatusBadGateway, http.StatusBadRequest, codeUpstreamUnavailable,
		"上游连续拒绝了请求参数（已尝试剥掉 thinking / reasoning_effort / tools / temperature / top_p 重试），请检查网关的参数支持范围")
	return nil
}

func removeChatParam(body map[string]any, param, baseURL, model string) {
	switch param {
	case "tools":
		delete(body, "tools")
		noteChatToolsRejected(baseURL, model)
	case "temperature", "top_p":
		delete(body, param)
	case "thinking":
		// thinking 被点名时 reasoning_effort 是连带删掉的：记忆必须同步覆盖，
		// 否则下一个请求只省掉 thinking、reasoning_effort 仍首发，再吃一次同样的 400。
		delete(body, "thinking")
		delete(body, "reasoning_effort")
		noteChatThinkingRejected(baseURL, "thinking")
		noteChatThinkingRejected(baseURL, "reasoning_effort")
	case "reasoning_effort":
		delete(body, "reasoning_effort")
		noteChatThinkingRejected(baseURL, "reasoning_effort")
	}
}

func rejectedChatParam(payload map[string]any, rawText []byte) string {
	known := map[string]bool{"thinking": true, "reasoning_effort": true, "tools": true, "temperature": true, "top_p": true}
	for _, candidate := range []any{payload, nestedValue(payload, "detail")} {
		obj, ok := candidate.(map[string]any)
		if !ok {
			continue
		}
		if param, ok := nestedValue(obj, "error", "param").(string); ok && known[strings.TrimSpace(param)] {
			return strings.TrimSpace(param)
		}
	}
	text := chatErrorText(payload, rawText)
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "reasoning_effort") && regexp.MustCompile(`(?i)(not|un)supported|invalid|unknown|must be`).MatchString(text) {
		return "reasoning_effort"
	}
	if regexp.MustCompile(`(?i)"?thinking"? is (not supported|unknown)|unsupported_parameter.*thinking|unknown parameter: ?"?thinking`).MatchString(text) {
		return "thinking"
	}
	if regexp.MustCompile(`(?i)both ['"]?thinking['"]? and ['"]?reasoning_effort`).MatchString(text) {
		return "thinking"
	}
	if regexp.MustCompile(`(?i)\btools\b`).MatchString(text) &&
		regexp.MustCompile(`(?i)(unrecognized|unsupported|unknown|not permitted|not supported|invalid|extra inputs)`).MatchString(text) {
		return "tools"
	}
	if match := regexp.MustCompile(`(?i)\b(temperature|top_p)\b`).FindStringSubmatch(text); len(match) > 0 &&
		regexp.MustCompile(`(?i)(unrecognized|unsupported|unknown|not supported|unexpected|invalid|extra inputs)`).MatchString(text) {
		return strings.ToLower(match[1])
	}
	return ""
}

func chatErrorText(payload map[string]any, rawText []byte) string {
	parts := []string{
		anyText(payload["message"]),
		anyText(payload["error"]),
		anyText(nestedValue(payload, "error", "message")),
		anyText(nestedValue(payload, "error", "code")),
		anyText(payload["code"]),
		anyText(nestedValue(payload, "base_resp", "status_msg")),
		anyText(nestedValue(payload, "detail", "error", "message")),
		anyText(payload["detail"]),
		string(rawText),
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if text := strings.TrimSpace(anyText(part)); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, " ")
}

// chatBusinessFailure 识别「HTTP 200 但 body 携带业务错误码」的失败：MiniMax 全家把成败放在
// base_resp.status_code（0 成、非 0 败），部分自建网关放在顶层 code。HTTP 状态对这类上游没有
// 诊断价值，必须看 body 才知道为什么失败。
func chatBusinessFailure(payload map[string]any) (int, bool) {
	if code, ok := nestedValue(payload, "base_resp", "status_code").(float64); ok && code != 0 {
		return int(code), true
	}
	switch value := payload["code"].(type) {
	case string:
		if chatBizCodeRe.MatchString(strings.TrimSpace(value)) {
			if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				return n, true
			}
		}
	case float64:
		if value >= 400 && value < 600 {
			return int(value), true
		}
	}
	return 0, false
}

// chatBizCodeRe 与 search.go 的 bizErrorCodeRe 同口径：顶层 code 是 4xx/5xx 形态才算失败，
// "0" 这类成功占位不能误伤。
var chatBizCodeRe = regexp.MustCompile(`^[45]\d\d$`)

// writeChatUpstreamFailure 保留上游状态码与业务码：页面用 status/code/baseRespCode 做错误分类，
// 与直接请求服务商时的 inferApiErrorCode 输入一致。
func writeChatUpstreamFailure(w http.ResponseWriter, status int, payload map[string]any, rawBody []byte) {
	message := providerErrorMessage(payload)
	if message == "" {
		if text := strings.TrimSpace(string(rawBody)); text != "" && !json.Valid(rawBody) {
			message = clipRunes(text, 500)
		}
	}
	if message == "" {
		message = fmt.Sprintf("对话服务请求失败（HTTP %d）", status)
	}
	code := strings.TrimSpace(anyText(payload["code"]))
	baseResp := 0
	if value, ok := nestedValue(payload, "base_resp", "status_code").(float64); ok {
		baseResp = int(value)
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": false, "status": status, "message": message,
		"code": code, "baseRespCode": baseResp,
	})
}

// ——— 请求构造 ———

func buildChatRequest(req chatRequest, format, baseURL string, stream bool) (string, map[string]string, map[string]any, error) {
	switch format {
	case "anthropic":
		return buildAnthropicChat(req, baseURL, stream)
	case "openai-responses":
		return buildResponsesChat(req, baseURL, stream)
	default:
		return buildOpenAIChat(req, baseURL, stream)
	}
}

func chatRequestModel(req chatRequest, format, baseURL string) string {
	model := strings.TrimSpace(req.Model)
	switch format {
	case "anthropic":
		if model == "" {
			return chatDefaultAnthropic
		}
	case "openai-responses":
		if model == "" {
			return chatDefaultResponses
		}
	default:
		if model == "" {
			model = chatDefaultOpenAIModel
		}
		if isDeepSeekOfficial(baseURL) {
			switch strings.ToLower(model) {
			case "deepseek-chat", "deepseek-reasoner", "deepseek-coder":
				return "deepseek-flash"
			}
		}
	}
	return model
}

func isDeepSeekOfficial(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "deepseek.com" || strings.HasSuffix(host, ".deepseek.com")
}

func buildOpenAIChat(req chatRequest, baseURL string, stream bool) (string, map[string]string, map[string]any, error) {
	model := chatRequestModel(req, "openai-compatible", baseURL)
	body := map[string]any{"model": model, "messages": req.Messages}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		body["top_p"] = *req.TopP
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if len(req.Tools) > 0 && !chatToolsRejected(baseURL, model) {
		body["tools"] = req.Tools
	}
	for key, value := range buildThinkingParams(req.Thinking, req.ThinkingEffort, "openai-compatible", baseURL, model) {
		if chatThinkingRejected(baseURL, key) {
			continue
		}
		body[key] = value
	}
	if stream {
		body["stream"] = true
	}
	headers := map[string]string{"Content-Type": "application/json"}
	// 本地无鉴权网关：不要发空的 Bearer，部分实现会把它当成“无效凭据”而不是“没带凭据”。
	if key := strings.TrimSpace(req.Key); key != "" {
		headers["Authorization"] = "Bearer " + key
	}
	return baseURL + "/chat/completions", headers, body, nil
}

func buildAnthropicChat(req chatRequest, baseURL string, stream bool) (string, map[string]string, map[string]any, error) {
	model := chatRequestModel(req, "anthropic", baseURL)
	converted := convertToAnthropicMessages(req.Messages)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = anthropicMinMaxTokens
	}
	body := map[string]any{
		"model": model, "messages": converted.Messages, "max_tokens": maxTokens,
	}
	if converted.System != "" {
		body["system"] = converted.System
	}
	if len(req.Tools) > 0 {
		if tools := anthropicTools(req.Tools); len(tools) > 0 {
			body["tools"] = tools
		}
	}
	// 开思考不能带采样参数：Anthropic 只允许 temperature=1 且不能设 top_p。
	if req.Temperature != nil && !req.Thinking {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil && !req.Thinking {
		body["top_p"] = *req.TopP
	}
	for key, value := range buildThinkingParams(req.Thinking, req.ThinkingEffort, "anthropic", baseURL, model) {
		body[key] = value
	}
	if stream {
		body["stream"] = true
	}
	headers := map[string]string{
		"anthropic-version": anthropicVersionHeader, "Content-Type": "application/json",
	}
	if key := strings.TrimSpace(req.Key); key != "" {
		headers["x-api-key"] = key
	}
	endpoint := baseURL + "/messages"
	if !regexp.MustCompile(`(?i)/v\d+$`).MatchString(baseURL) {
		endpoint = baseURL + "/v1/messages"
	}
	return endpoint, headers, body, nil
}

func buildResponsesChat(req chatRequest, baseURL string, stream bool) (string, map[string]string, map[string]any, error) {
	model := chatRequestModel(req, "openai-responses", baseURL)
	converted := convertToResponsesInput(req.Messages)
	body := map[string]any{"model": model, "input": converted.Input}
	if converted.Instructions != "" {
		body["instructions"] = converted.Instructions
	}
	if len(req.Tools) > 0 {
		if tools := responsesTools(req.Tools); len(tools) > 0 {
			body["tools"] = tools
		}
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		body["top_p"] = *req.TopP
	}
	if req.MaxTokens > 0 {
		body["max_output_tokens"] = req.MaxTokens
	}
	for key, value := range buildThinkingParams(req.Thinking, req.ThinkingEffort, "openai-responses", baseURL, model) {
		body[key] = value
	}
	if stream {
		body["stream"] = true
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if key := strings.TrimSpace(req.Key); key != "" {
		headers["Authorization"] = "Bearer " + key
	}
	return baseURL + "/responses", headers, body, nil
}

// ——— 思考参数（与 core-chat.js 的 mapThinkingEffort / buildThinkingParams 同口径）———

func detectThinkingVendor(baseURL, model string) string {
	if isDeepSeekOfficial(baseURL) {
		return "deepseek"
	}
	lowerModel := strings.ToLower(model)
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		host := strings.ToLower(parsed.Hostname())
		if host == "anthropic.com" || strings.HasSuffix(host, ".anthropic.com") {
			return "anthropic"
		}
		if host == "openai.com" || strings.HasSuffix(host, ".openai.com") {
			return "openai"
		}
	}
	if strings.Contains(lowerModel, "claude") || strings.Contains(lowerModel, "anthropic") {
		return "anthropic"
	}
	if regexp.MustCompile(`gpt-5|gpt-4\.1|o1|o3|o4|codex`).MatchString(lowerModel) {
		return "openai"
	}
	if strings.Contains(lowerModel, "deepseek") || strings.Contains(lowerModel, "reasoner") {
		return "deepseek"
	}
	return "generic"
}

func mapThinkingEffort(effort, vendor string) string {
	level := strings.ToLower(strings.TrimSpace(effort))
	if level != "low" && level != "high" && level != "max" {
		return ""
	}
	if vendor == "openai" && level == "max" {
		return "high"
	}
	return level
}

func buildThinkingParams(enabled bool, effort, format, baseURL, model string) map[string]any {
	vendor := detectThinkingVendor(baseURL, model)
	level := mapThinkingEffort(effort, vendor)
	switch format {
	case "anthropic":
		eff := "none"
		if enabled {
			eff = level
			if eff == "" {
				eff = "high"
			}
		}
		out := map[string]any{"reasoning": map[string]any{"effort": eff}}
		if enabled && level != "" {
			out["output_config"] = map[string]any{"effort": level}
		}
		return out
	case "openai-responses":
		if !enabled {
			return map[string]any{}
		}
		eff := level
		if eff == "" {
			eff = "medium"
		}
		return map[string]any{"reasoning": map[string]any{"effort": eff}}
	default:
		out := map[string]any{"thinking": map[string]any{"type": map[bool]string{true: "enabled", false: "disabled"}[enabled]}}
		if enabled && level != "" {
			out["reasoning_effort"] = level
		}
		return out
	}
}

// ——— 消息转换 ———

type anthropicMessages struct {
	System   string
	Messages []any
}

func convertToAnthropicMessages(messages []map[string]any) anthropicMessages {
	systemParts := []string{}
	converted := []map[string]any{}
	for _, msg := range messages {
		role, _ := msg["role"].(string)
		switch role {
		case "system":
			if text := chatContentText(msg["content"]); text != "" {
				systemParts = append(systemParts, text)
			}
		case "user":
			converted = append(converted, map[string]any{"role": "user", "content": anthropicContentBlocks(msg["content"])})
		case "tool":
			callID := firstText(msg["tool_call_id"], msg["toolCallId"])
			converted = append(converted, map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type": "tool_result", "tool_use_id": callID, "content": chatContentText(msg["content"]),
				}},
			})
		case "assistant":
			blocks := []any{}
			if text := stripThinkTags(chatContentText(msg["content"])); text != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": text})
			}
			if calls, ok := msg["tool_calls"].([]any); ok {
				for _, raw := range calls {
					call, _ := raw.(map[string]any)
					fn, _ := call["function"].(map[string]any)
					name := anyText(fn["name"])
					if name == "" {
						continue
					}
					input := map[string]any{}
					_ = json.Unmarshal([]byte(anyText(fn["arguments"])), &input)
					blocks = append(blocks, map[string]any{
						"type": "tool_use", "id": anyText(call["id"]), "name": name, "input": input,
					})
				}
			}
			if len(blocks) == 0 {
				blocks = append(blocks, map[string]any{"type": "text", "text": " "})
			}
			converted = append(converted, map[string]any{"role": "assistant", "content": blocks})
		}
	}
	// 相邻同角色合并：Anthropic 不接受连续的 user 或 assistant。
	merged := []map[string]any{}
	for _, msg := range converted {
		last := len(merged) - 1
		if last >= 0 && merged[last]["role"] == msg["role"] {
			prev, _ := merged[last]["content"].([]any)
			next, _ := msg["content"].([]any)
			merged[last]["content"] = append(append([]any{}, prev...), next...)
			continue
		}
		merged = append(merged, msg)
	}
	system := []string{}
	for _, part := range systemParts {
		if strings.TrimSpace(part) != "" {
			system = append(system, part)
		}
	}
	out := make([]any, 0, len(merged))
	for _, msg := range merged {
		out = append(out, msg)
	}
	return anthropicMessages{System: strings.Join(system, "\n\n"), Messages: out}
}

func anthropicContentBlocks(content any) []any {
	switch value := content.(type) {
	case string:
		return []any{map[string]any{"type": "text", "text": textOrSpace(value)}}
	case []any:
		blocks := []any{}
		for _, raw := range value {
			part, _ := raw.(map[string]any)
			switch anyText(part["type"]) {
			case "text":
				blocks = append(blocks, map[string]any{"type": "text", "text": anyText(part["text"])})
			case "image_url":
				imageURL := ""
				if nested, ok := part["image_url"].(map[string]any); ok {
					imageURL = anyText(nested["url"])
				}
				if media, data, ok := splitDataURL(imageURL); ok {
					blocks = append(blocks, map[string]any{
						"type":   "image",
						"source": map[string]any{"type": "base64", "media_type": media, "data": data},
					})
				} else {
					blocks = append(blocks, map[string]any{"type": "text", "text": "[图片]"})
				}
			default:
				blocks = append(blocks, map[string]any{"type": "text", "text": "[附件]"})
			}
		}
		if len(blocks) == 0 {
			return []any{map[string]any{"type": "text", "text": " "}}
		}
		return blocks
	default:
		return []any{map[string]any{"type": "text", "text": " "}}
	}
}

type responsesInput struct {
	Instructions string
	Input        []any
}

func convertToResponsesInput(messages []map[string]any) responsesInput {
	instructions := []string{}
	input := []any{}
	for _, msg := range messages {
		role, _ := msg["role"].(string)
		if role == "system" {
			if text := chatContentText(msg["content"]); text != "" {
				instructions = append(instructions, text)
			}
			continue
		}
		if role == "tool" {
			callID := firstText(msg["tool_call_id"], msg["toolCallId"])
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": callID, "output": chatContentText(msg["content"]),
			})
			continue
		}
		isAssistant := role == "assistant"
		if isAssistant {
			if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
				for _, raw := range calls {
					call, _ := raw.(map[string]any)
					fn, _ := call["function"].(map[string]any)
					name := anyText(fn["name"])
					if name == "" {
						continue
					}
					input = append(input, map[string]any{
						"type": "function_call", "call_id": anyText(call["id"]), "name": name,
						"arguments": anyText(fn["arguments"]),
					})
				}
				if text := strings.TrimSpace(chatContentText(msg["content"])); text != "" {
					input = append(input, map[string]any{
						"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}},
					})
				}
				continue
			}
		}
		textType := "input_text"
		if isAssistant {
			textType = "output_text"
		}
		parts := []any{}
		switch value := msg["content"].(type) {
		case string:
			parts = append(parts, map[string]any{"type": textType, "text": textOrSpace(value)})
		case []any:
			for _, raw := range value {
				part, _ := raw.(map[string]any)
				switch anyText(part["type"]) {
				case "text":
					parts = append(parts, map[string]any{"type": textType, "text": anyText(part["text"])})
				case "image_url":
					imageURL := ""
					if nested, ok := part["image_url"].(map[string]any); ok {
						imageURL = anyText(nested["url"])
					}
					if regexp.MustCompile(`(?i)^(https?://|data:)`).MatchString(imageURL) {
						parts = append(parts, map[string]any{"type": "input_image", "image_url": imageURL})
					} else {
						parts = append(parts, map[string]any{"type": textType, "text": "[图片]"})
					}
				default:
					parts = append(parts, map[string]any{"type": textType, "text": "[附件]"})
				}
			}
		}
		if len(parts) == 0 {
			parts = append(parts, map[string]any{"type": textType, "text": " "})
		}
		inputRole := "user"
		if isAssistant {
			inputRole = "assistant"
		}
		input = append(input, map[string]any{"role": inputRole, "content": parts})
	}
	clean := []string{}
	for _, part := range instructions {
		if strings.TrimSpace(part) != "" {
			clean = append(clean, part)
		}
	}
	return responsesInput{Instructions: strings.Join(clean, "\n\n"), Input: input}
}

func anthropicTools(tools []map[string]any) []any {
	out := []any{}
	for _, raw := range tools {
		fn, _ := raw["function"].(map[string]any)
		name := anyText(fn["name"])
		if name == "" {
			continue
		}
		schema, _ := fn["parameters"].(map[string]any)
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{
			"name": name, "description": anyText(fn["description"]), "input_schema": schema,
		})
	}
	return out
}

func responsesTools(tools []map[string]any) []any {
	out := []any{}
	for _, raw := range tools {
		fn, _ := raw["function"].(map[string]any)
		name := anyText(fn["name"])
		if name == "" {
			continue
		}
		schema, _ := fn["parameters"].(map[string]any)
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{
			"type": "function", "name": name, "description": anyText(fn["description"]), "parameters": schema,
		})
	}
	return out
}

// ——— 响应解析（非流式） ———

func parseChatPayload(format string, payload map[string]any) chatResult {
	switch format {
	case "anthropic":
		content, _ := payload["content"].([]any)
		textParts, reasoningParts := []string{}, []string{}
		toolCalls := []chatToolCall{}
		for _, raw := range content {
			block, _ := raw.(map[string]any)
			switch anyText(block["type"]) {
			case "text":
				textParts = append(textParts, anyText(block["text"]))
			case "thinking":
				reasoningParts = append(reasoningParts, anyText(block["thinking"]))
			case "tool_use":
				toolCalls = append(toolCalls, makeToolCall(
					anyText(block["id"]), anyText(block["name"]), block["input"],
				))
			}
		}
		return chatResult{
			Text: strings.Join(textParts, ""), Reasoning: strings.Join(reasoningParts, ""),
			ToolCalls: toolCalls, FinishReason: anyText(payload["stop_reason"]),
		}
	case "openai-responses":
		items, hasOutput := payload["output"].([]any)
		topText := anyText(payload["output_text"])
		if !hasOutput && strings.TrimSpace(topText) != "" {
			return chatResult{Text: topText}
		}
		textParts, reasoningParts := []string{}, []string{}
		toolCalls := []chatToolCall{}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			switch anyText(item["type"]) {
			case "message":
				if strings.TrimSpace(topText) != "" {
					continue
				}
				content, _ := item["content"].([]any)
				for _, blockRaw := range content {
					block, _ := blockRaw.(map[string]any)
					if anyText(block["type"]) == "output_text" {
						textParts = append(textParts, anyText(block["text"]))
					}
				}
			case "reasoning":
				summary, _ := item["summary"].([]any)
				for _, partRaw := range summary {
					part, _ := partRaw.(map[string]any)
					reasoningParts = append(reasoningParts, anyText(part["text"]))
				}
			case "function_call":
				toolCalls = append(toolCalls, makeToolCall(
					firstText(item["call_id"], item["id"]), anyText(item["name"]), anyText(item["arguments"]),
				))
			}
		}
		text := strings.Join(textParts, "")
		if strings.TrimSpace(topText) != "" {
			text = topText
		}
		return chatResult{
			Text: text, Reasoning: strings.Join(reasoningParts, ""),
			ToolCalls: toolCalls, FinishReason: anyText(payload["status"]),
		}
	default:
		choices, _ := payload["choices"].([]any)
		if len(choices) == 0 {
			return chatResult{}
		}
		choice, _ := choices[0].(map[string]any)
		message, _ := choice["message"].(map[string]any)
		toolCalls := []chatToolCall{}
		if calls, ok := message["tool_calls"].([]any); ok {
			for _, raw := range calls {
				call, _ := raw.(map[string]any)
				fn, _ := call["function"].(map[string]any)
				name := anyText(fn["name"])
				if name == "" {
					continue
				}
				toolCalls = append(toolCalls, makeToolCall(anyText(call["id"]), name, anyText(fn["arguments"])))
			}
		}
		reasoning := anyText(message["reasoning_content"])
		if reasoning == "" {
			reasoning = anyText(message["reasoning"])
		}
		return chatResult{
			Text: chatContentText(message["content"]), Reasoning: reasoning,
			ToolCalls: toolCalls, FinishReason: anyText(choice["finish_reason"]),
		}
	}
}

func makeToolCall(id, name string, rawArgs any) chatToolCall {
	raw := ""
	switch value := rawArgs.(type) {
	case string:
		raw = value
	case nil:
		raw = "{}"
	default:
		blob, _ := json.Marshal(value)
		raw = string(blob)
	}
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	args := map[string]any{}
	badArgs := false
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		badArgs = true
	} else if obj, ok := parsed.(map[string]any); ok {
		args = obj
	} else {
		badArgs = true
	}
	return chatToolCall{ID: id, Name: name, Args: args, BadArgs: badArgs, Raw: raw}
}

// ——— 小工具 ———

func chatContentText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		parts := []string{}
		for _, raw := range value {
			part, _ := raw.(map[string]any)
			if anyText(part["type"]) == "text" {
				parts = append(parts, anyText(part["text"]))
			}
		}
		return strings.Join(parts, "")
	default:
		return anyText(content)
	}
}

// 与前端 stripThinkTags 同义：三种成对思考标签（<think>…</think>、[think]…[/think]、
// <thinking>…</thinking>）都剥掉，只剥有闭合标记的段（截断的保留原文，与前端一致）。
// DeepSeek 官方把思考内联进正文时用 "…<｜end▁of▁thinking｜>" 收尾，那种形态前端版本没有，
// 单独按既有逻辑剥。历史 assistant 消息里的思考块不剥掉会原样回灌上下文（污染上下文、
// 泄露思维链、多耗 token）。
var thinkTagRe = regexp.MustCompile(`(?s)<think>.*?</think>|\[think\].*?\[/think\]|<thinking>.*?</thinking>`)

func stripThinkTags(text string) string {
	text = thinkTagRe.ReplaceAllString(text, "")
	for {
		start := strings.Index(text, " thinking")
		if start < 0 {
			return text
		}
		// 只在确实找到 DeepSeek 结束标记时才剥：找不到就当普通正文保留 ——
		// 英文句子里 " thinking" 是常见词，按旧逻辑找不到标记会把后半句整段截掉。
		end := strings.Index(text[start:], "<｜end▁of▁thinking｜>")
		if end < 0 {
			return text
		}
		text = text[:start] + text[start+end+len("<｜end▁of▁thinking｜>"):]
	}
}

func splitDataURL(raw string) (string, string, bool) {
	lower := strings.ToLower(raw)
	for _, media := range []string{"image/png", "image/jpeg", "image/webp", "image/gif"} {
		prefix := "data:" + media + ";base64,"
		if strings.HasPrefix(lower, prefix) {
			return media, raw[len(prefix):], true
		}
	}
	return "", "", false
}

func textOrSpace(text string) string {
	if text == "" {
		return " "
	}
	return text
}

func firstText(values ...any) string {
	for _, value := range values {
		if text := anyText(value); text != "" {
			return text
		}
	}
	return ""
}

// 让流式实现共用同一份构建结果（在另一个文件里使用）。
var _ = context.Background
