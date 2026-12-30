package relay

// 模型列表代理：端点规则仍由页面算（它必须与对话地址同源，规则只留一处），
// 服务端负责发请求、认证头降级、响应解析与错误文案。这样浏览器侧不再直连服务商，
// 也把「Anthropic 换 Bearer 重试」「HTML/空 data 的排错提示」收进了 go test。
//
// 认证降级：Anthropic 官方用 x-api-key + anthropic-version，第三方中转的 /v1/models
// 常只认 Bearer；401/403/404 时换下一条路，5xx 与网络错误不换（换了也一样失败）。

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	modelsProxyTimeout   = 20 * time.Second
	modelsRequestBodyMax = 64 << 10
	anthropicVersion     = "2023-06-01"
	modelListErrorMax    = 800
)

type modelsRequest struct {
	Endpoint  string `json:"endpoint"`
	APIFormat string `json:"apiFormat"`
	Key       string `json:"key"`
	KeyRef    string `json:"keyRef"`
}

type modelsAttempt struct {
	url     string
	headers map[string]string
}

// HandleProviderModels 处理 POST /api/provider/models。
func (h *Handler) HandleProviderModels(w http.ResponseWriter, r *http.Request) {
	var req modelsRequest
	if !readProviderBody(w, r, modelsRequestBodyMax, &req) {
		return
	}
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppBadURL, "缺少模型列表地址")
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	key := strings.TrimSpace(req.Key)
	anthropic := strings.EqualFold(strings.TrimSpace(req.APIFormat), "anthropic")
	attempts := modelsAttempts(endpoint, key, anthropic)

	first := modelsFailure{}
	for _, attempt := range attempts {
		resp, written := h.fetchProvider(w, r, http.MethodGet, attempt.url, attempt.headers, nil, modelsProxyTimeout, "Models")
		if written {
			return
		}
		payload, parsed := decodeJSONObject(resp.Body)
		models, modelNames := parseModelList(payload)
		if len(models) > 0 {
			writeProviderJSON(w, http.StatusOK, map[string]any{
				"ok": true, "status": resp.Status, "models": models, "modelNames": modelNames,
			})
			return
		}
		failure := modelsFailureOf(attempt.url, resp, payload, parsed, key == "")
		if first.Message == "" {
			first = failure
		}
		// 只有「这条路明显走不通」才换下一条：5xx / 超时换一条也一样失败。
		if resp.Status != http.StatusUnauthorized && resp.Status != http.StatusForbidden && resp.Status != http.StatusNotFound {
			break
		}
	}
	if first.Message == "" {
		first = modelsFailure{Message: "获取模型列表失败"}
	}
	payload := map[string]any{
		"ok": false, "status": first.Status, "message": clipRunes(first.Message, modelListErrorMax),
	}
	// 证据字段只在有值时下发：页面据此拼"试哪个地址 / 原文开头是什么"，不必从文案里反解析。
	if first.Code != "" {
		payload["code"] = first.Code
	}
	if first.URL != "" {
		payload["url"] = first.URL
	}
	if first.Snippet != "" {
		payload["snippet"] = first.Snippet
	}
	if first.Hinted != "" {
		payload["hintedUrl"] = first.Hinted
	}
	if first.Upstream != "" {
		payload["upstream"] = clipRunes(first.Upstream, modelListErrorMax)
	}
	writeProviderJSON(w, http.StatusOK, payload)
}

func modelsAttempts(endpoint, key string, anthropic bool) []modelsAttempt {
	// 空 Key 合法（本地 / 免鉴权网关）：不发空 Authorization，避免被当成无效凭据。
	key = strings.TrimSpace(key)
	if !anthropic {
		headers := map[string]string{}
		if key != "" {
			headers["Authorization"] = "Bearer " + key
		}
		return []modelsAttempt{{url: endpoint, headers: headers}}
	}
	firstHeaders := map[string]string{"anthropic-version": anthropicVersion}
	if key != "" {
		firstHeaders["x-api-key"] = key
	}
	secondHeaders := map[string]string{}
	if key != "" {
		secondHeaders["Authorization"] = "Bearer " + key
	}
	return []modelsAttempt{
		{url: anthropicModelsURLWithLimit(endpoint), headers: firstHeaders},
		{url: endpoint, headers: secondHeaders},
	}
}

// anthropicModelsURLWithLimit 只在 fragment 前追加 limit，保留调用方给出的
// 路径、query 顺序与转义；已有 limit 时沿用调用方的值，不重复追加。
func anthropicModelsURLWithLimit(endpoint string) string {
	base, fragment := endpoint, ""
	if index := strings.Index(base, "#"); index >= 0 {
		base, fragment = base[:index], base[index:]
	}
	queryIndex := strings.Index(base, "?")
	if queryIndex >= 0 {
		for _, pair := range strings.Split(base[queryIndex+1:], "&") {
			name := pair
			if index := strings.Index(name, "="); index >= 0 {
				name = name[:index]
			}
			if decoded, err := url.QueryUnescape(name); err == nil && decoded == "limit" {
				return endpoint
			}
		}
	}
	separator := "?"
	if queryIndex >= 0 {
		separator = "&"
		if strings.HasSuffix(base, "?") || strings.HasSuffix(base, "&") {
			separator = ""
		}
	}
	return base + separator + "limit=1000" + fragment
}

// display_name 只是上游给的展示名，调用方请求模型时必须仍用 id；
// 与 id 相同或空白的 display_name 不重复放进映射，省得页面分辨「真别名」还是回显。
func parseModelList(payload map[string]any) ([]string, map[string]string) {
	raw, _ := payload["data"].([]any)
	models := make([]string, 0, len(raw))
	names := make(map[string]string)
	for _, item := range raw {
		switch value := item.(type) {
		case string:
			if text := strings.TrimSpace(value); text != "" {
				models = append(models, text)
			}
		case map[string]any:
			if id, ok := value["id"].(string); ok && strings.TrimSpace(id) != "" {
				models = append(models, id)
				if display, ok := value["display_name"].(string); ok {
					if name := strings.TrimSpace(display); name != "" && name != id {
						names[id] = name
					}
				}
			}
		}
	}
	sort.Strings(models)
	return models, names
}

// 模型列表失败的原因码：服务端只判定「是哪一种失败」并给出证据（URL、原文开头、
// 建议的版本段地址），怎么措辞、给什么补救建议由页面决定（web/js/providers.js 的
// modelFetchFailureText）。文案写在 Go 里时，改一句话要发一次后端版本，且页面拿不到
// 「该试哪个地址」这类结构化信息，只能从字符串里再解析一遍。
const (
	modelsCodeKeyMissing     = "MODELS_KEY_MISSING"     // 空 Key 撞上 401/403
	modelsCodeHTML           = "MODELS_HTML_RESPONSE"   // 返回的是网页，多半少了版本段
	modelsCodeNotJSON        = "MODELS_NOT_JSON"        // 不是 JSON（网关错误页 / 反代拦截）
	modelsCodeEmptyList      = "MODELS_EMPTY_LIST"      // JSON 合法但没有 data
	modelsCodeUpstreamStatus = "MODELS_UPSTREAM_STATUS" // 上游非 2xx 且没有可读原因
)

// modelsFailure 是一次「拿不到模型列表」的完整描述：码 + 证据 + 上游原话。
type modelsFailure struct {
	Code     string
	Message  string
	URL      string
	Snippet  string
	Hinted   string
	Upstream string
	Status   int
}

// modelsFailureOf 判定失败属于哪一类，并带上页面拼文案需要的证据。
// 上游自己给了可读原因时原样透传（码留空）——后端不知道该怎么措辞就不编。
func modelsFailureOf(url string, resp *providerResponse, payload map[string]any, parsed bool, keyEmpty bool) modelsFailure {
	fromPayload := providerErrorMessage(payload)
	if !isSuccessStatus(resp.Status) {
		if (resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden) && keyEmpty {
			return modelsFailure{
				Code: modelsCodeKeyMissing, Status: resp.Status,
				Message: "没有填写 API Key：这家服务商要求鉴权。", Upstream: fromPayload,
			}
		}
		if fromPayload != "" {
			return modelsFailure{Message: fromPayload, Status: resp.Status, Upstream: fromPayload}
		}
		return modelsFailure{
			Code: modelsCodeUpstreamStatus, Status: resp.Status,
			Message: "HTTP " + strconv.Itoa(resp.Status),
		}
	}
	rawText := string(resp.Body)
	if looksHTMLLike(rawText) {
		return modelsFailure{
			Code: modelsCodeHTML, Status: resp.Status, Message: "接口返回的是网页（HTML），不是 API 响应",
			URL: url, Hinted: strings.TrimSuffix(url, "/models") + "/v1",
		}
	}
	if !parsed || payload == nil {
		head := strings.TrimSpace(rawText)
		if head == "" {
			head = "(空)"
		}
		if len([]rune(head)) > 120 {
			head = string([]rune(head)[:120])
		}
		return modelsFailure{
			Code: modelsCodeNotJSON, Status: resp.Status, Message: "接口返回的不是有效 JSON",
			URL: url, Snippet: head,
		}
	}
	return modelsFailure{
		Code: modelsCodeEmptyList, Status: resp.Status, Message: "接口返回的 JSON 里没有模型列表（data 为空）",
		URL: url,
	}
}

func looksHTMLLike(text string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(text))
	for _, prefix := range []string{"<!doctype", "<html", "<head", "<body"} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}
