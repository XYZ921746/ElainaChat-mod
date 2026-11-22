package relay

// 嵌入与重排序代理：与搜索/语音共用 /api/provider 信封。
// 页面只发 baseUrl / model / 凭据与输入；端点拼接、请求体与响应归一都在服务端，
// 页面拿到的已经是 {embeddings, dims} / {results:[{index, relevanceScore}]}。
// 与对话供应商的地址习惯一致：baseUrl 约定含版本段（…/v1），端点直接拼在后面。

import (
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	embedProxyTimeout    = 60 * time.Second
	embedRequestBodyMax  = 8 << 20
	rerankRequestBodyMax = 8 << 20
)

type embeddingsRequest struct {
	BaseURL string   `json:"baseUrl"`
	Model   string   `json:"model"`
	Key     string   `json:"key"`
	KeyRef  string   `json:"keyRef"`
	Input   []string `json:"input"`
}

type rerankRequest struct {
	BaseURL   string   `json:"baseUrl"`
	Model     string   `json:"model"`
	Key       string   `json:"key"`
	KeyRef    string   `json:"keyRef"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"topN"`
}

type rerankHit struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevanceScore"`
}

// HandleProviderEmbeddings 处理 POST /api/provider/embeddings。
func (h *Handler) HandleProviderEmbeddings(w http.ResponseWriter, r *http.Request) {
	var req embeddingsRequest
	if !readProviderBody(w, r, embedRequestBodyMax, &req) {
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	baseURL, model, ok := providerModelTarget(w, req.BaseURL, req.Model, req.Key)
	if !ok {
		return
	}
	input := make([]string, 0, len(req.Input))
	for _, text := range req.Input {
		input = append(input, text)
	}
	if len(input) == 0 {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "缺少嵌入输入文本")
		return
	}
	body := mustJSONBytes(map[string]any{"model": model, "input": input})
	headers := map[string]string{"Authorization": "Bearer " + strings.TrimSpace(req.Key), "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, baseURL+"/embeddings", headers, body, embedProxyTimeout, "Embeddings")
	if written {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "嵌入请求失败")
		return
	}
	embeddings := parseEmbeddings(payload)
	if len(embeddings) == 0 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "嵌入接口没有返回向量（data.embedding 为空）")
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status,
		"embeddings": embeddings, "model": model, "dims": len(embeddings[0]),
	})
}

// HandleProviderRerank 处理 POST /api/provider/rerank。
func (h *Handler) HandleProviderRerank(w http.ResponseWriter, r *http.Request) {
	var req rerankRequest
	if !readProviderBody(w, r, rerankRequestBodyMax, &req) {
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	baseURL, model, ok := providerModelTarget(w, req.BaseURL, req.Model, req.Key)
	if !ok {
		return
	}
	documents := make([]string, 0, len(req.Documents))
	for _, doc := range req.Documents {
		documents = append(documents, doc)
	}
	if len(documents) == 0 {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "缺少重排序的候选文档")
		return
	}
	bodyFields := map[string]any{"model": model, "query": req.Query, "documents": documents}
	// top_n 只在调用方明确要截断时发：没有该参数的服务商不该收到陌生字段。
	if req.TopN > 0 {
		bodyFields["top_n"] = req.TopN
	}
	body := mustJSONBytes(bodyFields)
	headers := map[string]string{"Authorization": "Bearer " + strings.TrimSpace(req.Key), "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, baseURL+"/rerank", headers, body, embedProxyTimeout, "Rerank")
	if written {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "重排序请求失败")
		return
	}
	results := parseRerankResults(payload, len(documents))
	if len(results) == 0 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "重排序接口没有返回结果（results 为空）")
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status, "results": results, "model": model,
	})
}

// providerModelTarget 校验 baseUrl / model / key 三件套（与前端早拦的文案保持一致）。
func providerModelTarget(w http.ResponseWriter, rawBaseURL, rawModel, rawKey string) (string, string, bool) {
	baseURL := strings.TrimRight(strings.TrimSpace(rawBaseURL), "/")
	model := strings.TrimSpace(rawModel)
	if strings.TrimSpace(rawKey) == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppKeyMissing, "缺少这家服务的 API Key")
		return "", "", false
	}
	if baseURL == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppBadURL, "还没填接口地址")
		return "", "", false
	}
	if model == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingConfig, "还没填模型名")
		return "", "", false
	}
	return baseURL, model, true
}

func parseEmbeddings(payload map[string]any) [][]float64 {
	data, _ := payload["data"].([]any)
	embeddings := make([][]float64, 0, len(data))
	for _, item := range data {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		raw, ok := obj["embedding"].([]any)
		if !ok || len(raw) == 0 {
			continue
		}
		vec := make([]float64, 0, len(raw))
		valid := true
		for _, value := range raw {
			number, ok := value.(float64)
			if !ok {
				valid = false
				break
			}
			vec = append(vec, number)
		}
		if valid {
			embeddings = append(embeddings, vec)
		}
	}
	return embeddings
}

func parseRerankResults(payload map[string]any, documentCount int) []rerankHit {
	raw, _ := payload["results"].([]any)
	hits := make([]rerankHit, 0, len(raw))
	for _, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		index, ok := obj["index"].(float64)
		if !ok || index != float64(int(index)) || index < 0 || int(index) >= documentCount {
			continue
		}
		score, ok := obj["relevance_score"].(float64)
		if !ok {
			score, ok = obj["score"].(float64)
		}
		if !ok {
			continue
		}
		hits = append(hits, rerankHit{Index: int(index), RelevanceScore: score})
	}
	// 与前端行为一致：按相关度降序；同分保持上游返回顺序（稳定排序）。
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].RelevanceScore > hits[j].RelevanceScore })
	return hits
}
