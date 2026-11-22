package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"elainachat/server/internal/logx"
)

func TestProviderEmbeddingsBuildsRequestAndParsesVectors(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2]},{"embedding":[0.3,0.4]}],"model":"bge-m3"}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1/", "model": "bge-m3", "key": "sk",
		"input": []string{"第一段", "第二段"},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != true || payload["dims"] != float64(2) || payload["model"] != "bge-m3" {
		t.Fatalf("响应形状不对：%v", payload)
	}
	embeddings := payload["embeddings"].([]any)
	if len(embeddings) != 2 || len(embeddings[0].([]any)) != 2 {
		t.Fatalf("向量数量/维度不对：%v", embeddings)
	}
	if gotPath != "/v1/embeddings" || gotAuth != "Bearer sk" {
		t.Fatalf("端点/认证头不对：%s %s", gotPath, gotAuth)
	}
	if gotBody["model"] != "bge-m3" {
		t.Fatalf("请求体模型不对：%v", gotBody)
	}
	if input := gotBody["input"].([]any); len(input) != 2 || input[0] != "第一段" {
		t.Fatalf("请求体输入不对：%v", gotBody)
	}
}

func TestProviderEmbeddingsEmptyVectors(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "model": "m", "key": "k", "input": []string{"x"},
	}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("空向量应 502，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestProviderRerankSortsAndFilters(t *testing.T) {
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		// 上游故意乱序，并混入越界 index 与字符串分数
		_, _ = w.Write([]byte(`{"results":[
			{"index":2,"relevance_score":0.9},
			{"index":0,"score":0.4},
			{"index":9,"relevance_score":0.99},
			{"index":1,"relevance_score":"bad"}
		]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderRerank(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL + "/v1", "model": "jina", "key": "k",
		"query": "问题", "documents": []string{"甲", "乙", "丙"}, "topN": 2,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	results := payload["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("非法结果未过滤：%v", results)
	}
	first := results[0].(map[string]any)
	second := results[1].(map[string]any)
	if first["index"] != float64(2) || first["relevanceScore"] != 0.9 || second["index"] != float64(0) {
		t.Fatalf("排序/归一不对：%v", results)
	}
	if gotBody["top_n"] != float64(2) || gotBody["query"] != "问题" {
		t.Fatalf("请求体不对：%v", gotBody)
	}
}

func TestProviderRerankEmptyResults(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderRerank(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "model": "m", "key": "k",
		"query": "q", "documents": []string{"a"},
	}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("空结果应 502，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestProviderEmbeddingValidation(t *testing.T) {
	h := New(logx.Discard())
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{"缺 Key", map[string]any{"baseUrl": "https://x/v1", "model": "m", "input": []string{"x"}}},
		{"缺地址", map[string]any{"model": "m", "key": "k", "input": []string{"x"}}},
		{"缺模型", map[string]any{"baseUrl": "https://x/v1", "key": "k", "input": []string{"x"}}},
		{"缺输入", map[string]any{"baseUrl": "https://x/v1", "model": "m", "key": "k"}},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.HandleProviderEmbeddings(rec, providerRequest(t, tc.payload))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应 400，实际 %d：%s", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestProviderUpstreamErrorPassthrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "invalid api key"},
		})
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderRerank(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "model": "m", "key": "k",
		"query": "q", "documents": []string{"a"},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("上游错误应回 200 信封，实际 %d", rec.Code)
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != false || payload["status"] != float64(401) || payload["message"] != "invalid api key" {
		t.Fatalf("错误信封不对：%v", payload)
	}
}

func TestProviderKeyRefResolvesFromSecretStore(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1]}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string {
		if ref == "provider:prov_1" {
			return "from-store"
		}
		return ""
	})
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "model": "m", "keyRef": "provider:prov_1", "input": []string{"x"},
	}))
	if got := h.resolveKey("", "provider:prov_1"); got != "from-store" {
		t.Fatalf("resolveKey 直取失败：%q", got)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer from-store" {
		t.Fatalf("应从密钥表取 Key，实际认证头 %q", gotAuth)
	}
}

func TestProviderInlineKeyWinsOverKeyRef(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1]}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string { return "from-store" })
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": upstream.URL, "model": "m", "key": "inline", "keyRef": "provider:prov_1", "input": []string{"x"},
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer inline" {
		t.Fatalf("inline key 应优先，实际 %q", gotAuth)
	}
}

func TestProviderMissingKeyAndRef(t *testing.T) {
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": "https://x/v1", "model": "m", "input": []string{"x"},
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 Key/ref 应 400，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestProviderKeyUnresolvedMarker(t *testing.T) {
	// keyRef 给了但密钥表没有：回 409 + keyUnresolved，页面据此带 inline key 重试。
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string { return "" })
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": "https://x/v1", "model": "m", "keyRef": "provider:missing", "input": []string{"x"},
	}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("应回 409，实际 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["keyUnresolved"] != true || payload["ok"] != false {
		t.Fatalf("标记不对：%v", payload)
	}
}

func TestProviderNoKeyRefNoInlineIs400(t *testing.T) {
	// 既没 keyRef 也没 inline key：这是真的没配，回 400（不是 409，别让页面白重试）。
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string { return "" })
	rec := httptest.NewRecorder()
	h.HandleProviderEmbeddings(rec, providerRequest(t, map[string]any{
		"baseUrl": "https://x/v1", "model": "m", "input": []string{"x"},
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("应回 400，实际 %d：%s", rec.Code, rec.Body.String())
	}
}
