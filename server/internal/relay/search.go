package relay

// 联网搜索代理：Tavily 与自定义搜索源的请求构造 / 响应解析都收在服务端。
// 前端只发「用哪家、查什么、Key 与自定义配置」，拿回统一的 {answer, items}。
// 自定义源的端点由用户填写，必须 https（Key 随请求发出），并且过与 relay 相同的
// SSRF 校验 —— 这两条在别处漏一个都等于把本机网络暴露给一个可配置的地址。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	tavilySearchEndpoint  = "https://api.tavily.com/search"
	tavilyMaxResultsLimit = 20
	customMaxResultsLimit = 100
	searchProxyTimeout    = 30 * time.Second
	searchErrorTextMax    = 300
)

var (
	queryPlaceholderRe = regexp.MustCompile(`\{\{?query\}?\}`)
	countPlaceholderRe = regexp.MustCompile(`\{\{?count\}?\}`)
	bizErrorCodeRe     = regexp.MustCompile(`^[45]\d\d$`)
)

type searchRequest struct {
	Provider     string `json:"provider"`
	Key          string `json:"key"`
	KeyRef       string `json:"keyRef"`
	Query        string `json:"query"`
	MaxResults   int    `json:"maxResults"`
	Depth        string `json:"depth"`
	Endpoint     string `json:"endpoint"`
	Auth         string `json:"auth"`
	AuthHeader   string `json:"authHeader"`
	BodyTemplate string `json:"bodyTemplate"`
	ResultsPath  string `json:"resultsPath"`
}

type searchItem struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
	Date    string `json:"date"`
}

// HandleProviderSearch 处理 POST /api/provider/search。
func (h *Handler) HandleProviderSearch(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	if !readProviderBody(w, r, searchRequestBodyMax, &req) {
		return
	}
	req.Query = strings.TrimSpace(req.Query)
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	if req.Query == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "缺少搜索关键词")
		return
	}
	if req.Key == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppKeyMissing, "缺少搜索服务的 API Key")
		return
	}
	endpoint := ""
	headers := map[string]string{"Content-Type": "application/json"}
	var body []byte
	switch req.Provider {
	case "tavily":
		maxResults := clampInt(req.MaxResults, 1, tavilyMaxResultsLimit)
		depth := "basic"
		if req.Depth == "advanced" {
			depth = "advanced"
		}
		endpoint = tavilySearchEndpoint
		headers["Authorization"] = "Bearer " + req.Key
		body = mustJSONBytes(map[string]any{
			"query":          req.Query,
			"search_depth":   depth,
			"max_results":    maxResults,
			"include_answer": true,
		})
	case "custom":
		endpoint = strings.TrimSpace(req.Endpoint)
		if endpoint == "" {
			writeProviderFailure(w, http.StatusBadRequest, 0, codeAppBadURL, "还没有填自定义搜索源的地址")
			return
		}
		if !strings.HasPrefix(strings.ToLower(endpoint), "https://") {
			writeProviderFailure(w, http.StatusBadRequest, 0, codeAppBadURL, "自定义搜索源的地址必须以 https:// 开头（Key 会随请求发出）")
			return
		}
		maxResults := clampInt(req.MaxResults, 1, customMaxResultsLimit)
		body = customSearchBody(req, maxResults)
		headerName := strings.TrimSpace(req.AuthHeader)
		if headerName == "" {
			headerName = "Authorization"
		}
		switch req.Auth {
		case "x-api-key":
			headers["x-api-key"] = req.Key
		case "none":
		case "raw":
			headers[headerName] = req.Key
		default:
			headers[headerName] = "Bearer " + req.Key
		}
	default:
		writeProviderFailure(w, http.StatusBadRequest, 0, codeUnsupportedFormat, "未知的搜索服务商")
		return
	}

	resp, written := h.fetchProvider(w, r, http.MethodPost, endpoint, headers, body, searchProxyTimeout, "Search")
	if written {
		return
	}
	payload, parsed := decodeJSONObject(resp.Body)
	outcome := searchOutcome{}
	if req.Provider == "tavily" {
		outcome = tavilySearchOutcome(payload, parsed)
	} else {
		outcome = looseSearchOutcome(payload, parsed, req.ResultsPath, resp.Body)
	}
	upstreamFailed := resp.Status < 200 || resp.Status >= 300
	if upstreamFailed || outcome.BizStatus != 0 {
		status := resp.Status
		message := outcome.Message
		if outcome.BizStatus != 0 {
			status = outcome.BizStatus
		}
		if message == "" {
			message = fmt.Sprintf("搜索服务返回 HTTP %d", status)
		}
		writeProviderJSON(w, http.StatusOK, map[string]any{
			"ok": false, "status": status, "message": clipRunes(message, searchErrorTextMax),
		})
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status, "answer": outcome.Answer, "items": outcome.Items,
	})
}

// customSearchBody 复刻前端：模板里只替换 {{query}} / {{count}}（不做表达式求值，
// 内容来自用户输入）；替换后解析不了就退回最常见的 {query, count} 形状。
func customSearchBody(req searchRequest, maxResults int) []byte {
	template := strings.TrimSpace(req.BodyTemplate)
	if template != "" {
		filled := queryPlaceholderRe.ReplaceAllString(template, jsonStringContent(req.Query))
		filled = countPlaceholderRe.ReplaceAllString(filled, strconv.Itoa(maxResults))
		if json.Valid([]byte(filled)) {
			return []byte(filled)
		}
	}
	return mustJSONBytes(map[string]any{"query": req.Query, "count": maxResults})
}

// jsonStringContent 取 JSON 字符串的字面量内容（去掉首尾引号），与 JSON.stringify(x).slice(1,-1) 同义。
func jsonStringContent(text string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(text); err != nil {
		return ""
	}
	out := strings.TrimSuffix(buf.String(), "\n")
	if len(out) >= 2 {
		return out[1 : len(out)-1]
	}
	return ""
}

type searchOutcome struct {
	Answer    string
	Items     []searchItem
	BizStatus int // 上游把 4xx/5xx 藏进 body 的 code 字段（HTTP 200 也是失败）
	Message   string
}

func tavilySearchOutcome(payload map[string]any, parsed bool) searchOutcome {
	if !parsed {
		return searchOutcome{}
	}
	items := []searchItem{}
	if results, ok := payload["results"].([]any); ok {
		for _, entry := range results {
			obj, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			// Tavily 没有日期字段，恒为空。
			items = append(items, searchItem{
				Title:   anyText(obj["title"]),
				URL:     anyText(obj["url"]),
				Content: anyText(obj["content"]),
				Date:    "",
			})
		}
	}
	return searchOutcome{
		Answer:  strings.TrimSpace(anyText(payload["answer"])),
		Items:   items,
		Message: providerErrorMessage(payload),
	}
}

func looseSearchOutcome(payload map[string]any, parsed bool, pathHint string, rawBody []byte) searchOutcome {
	if !parsed {
		return searchOutcome{Message: clipRunes(strings.TrimSpace(string(rawBody)), searchErrorTextMax)}
	}
	answer := strings.TrimSpace(anyText(payload["answer"]))
	if answer == "" {
		answer = strings.TrimSpace(anyText(nestedValue(payload, "data", "answer")))
	}
	items := looseSearchItems(findResultList(payload, pathHint))
	bizStatus := 0
	if code, ok := payload["code"].(string); ok && bizErrorCodeRe.MatchString(strings.TrimSpace(code)) {
		if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil {
			bizStatus = n
		}
	}
	return searchOutcome{
		Answer:    answer,
		Items:     items,
		BizStatus: bizStatus,
		Message:   providerErrorMessage(payload),
	}
}

var (
	looseTitleKeys   = []string{"title", "name", "headline", "subject"}
	looseURLKeys     = []string{"url", "link", "href", "uri", "sourceUrl"}
	looseContentKeys = []string{"content", "text", "snippet", "summary", "description", "body", "excerpt"}
	looseDateKeys    = []string{"date", "publishedDate", "datePublished", "published_date", "published_at"}
)

func pickLooseString(obj map[string]any, keys []string) string {
	for _, key := range keys {
		if text, ok := obj[key].(string); ok && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func looksLikeSearchResult(value any) bool {
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	return pickLooseString(obj, looseURLKeys) != "" || pickLooseString(obj, looseTitleKeys) != ""
}

// findResultList 按前端的顺序找结果数组：用户指定的路径 → 常见容器名 →
// 两层广度扫描（键名排序后遍历，保证同一响应每次选到同一个数组）。
func findResultList(payload map[string]any, pathHint string) []any {
	if pathHint != "" {
		if list, ok := readPathValue(payload, pathHint).([]any); ok {
			return list
		}
	}
	candidates := [][]string{
		{"results"}, {"items"}, {"data"}, {"hits"}, {"organic"}, {"documents"},
		{"data", "results"}, {"data", "items"}, {"data", "value"},
		{"data", "webPages", "value"}, {"webPages", "value"},
		{"response", "results"}, {"response", "docs"},
	}
	for _, path := range candidates {
		list, ok := nestedValue(payload, path...).([]any)
		if !ok {
			continue
		}
		for _, entry := range list {
			if looksLikeSearchResult(entry) {
				return list
			}
		}
	}
	if list := scanForResultList(payload, 0); list != nil {
		return list
	}
	return []any{}
}

func scanForResultList(node any, depth int) []any {
	if depth > 2 {
		return nil
	}
	obj, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := obj[key]
		if list, ok := value.([]any); ok {
			for _, entry := range list {
				if looksLikeSearchResult(entry) {
					return list
				}
			}
		}
		if nested, ok := value.(map[string]any); ok {
			if list := scanForResultList(nested, depth+1); list != nil {
				return list
			}
		}
	}
	return nil
}

func readPathValue(root any, path string) any {
	current := root
	for _, segment := range strings.Split(path, ".") {
		if segment == "" {
			continue
		}
		if current == nil {
			return nil
		}
		switch node := current.(type) {
		case map[string]any:
			current = node[segment]
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return nil
			}
			current = node[index]
		default:
			return nil
		}
	}
	return current
}

func looseSearchItems(list []any) []searchItem {
	items := make([]searchItem, 0, len(list))
	for _, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok || !looksLikeSearchResult(entry) {
			continue
		}
		items = append(items, searchItem{
			Title:   pickLooseString(obj, looseTitleKeys),
			URL:     pickLooseString(obj, looseURLKeys),
			Content: pickLooseString(obj, looseContentKeys),
			Date:    pickLooseString(obj, looseDateKeys),
		})
	}
	return items
}

func decodeJSONObject(raw []byte) (map[string]any, bool) {
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil || payload == nil {
		return map[string]any{}, false
	}
	return payload, true
}

func mustJSONBytes(value any) []byte {
	blob, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return blob
}
