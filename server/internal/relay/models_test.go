package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"elainachat/server/internal/logx"
)

func modelsUpstream(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, n int)) (*httptest.Server, *int32) {
	t.Helper()
	var count int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&count, 1))
		handler(w, r, n)
	}))
	t.Cleanup(srv.Close)
	return srv, &count
}

func TestProviderModelsAnthropicHeadersAndRetry(t *testing.T) {
	var headers []http.Header
	var urls []string
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		headers = append(headers, r.Header.Clone())
		urls = append(urls, r.URL.String())
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"authentication_error"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4-5"}]}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/v1/models", "apiFormat": "anthropic", "key": "sk-ant",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	models := payload["models"].([]any)
	if len(models) != 1 || models[0] != "claude-sonnet-4-5" {
		t.Fatalf("模型列表不对：%v", payload)
	}
	if len(headers) != 2 {
		t.Fatalf("401 后应换 Bearer 重试，实际请求 %d 次", len(headers))
	}
	if headers[0].Get("x-api-key") != "sk-ant" || headers[0].Get("anthropic-version") != anthropicVersion {
		t.Fatalf("第一次的认证头不对：%v", headers[0])
	}
	if headers[0].Get("Authorization") != "" {
		t.Fatal("Anthropic 第一条路不应混进 Authorization")
	}
	if !strings.Contains(urls[0], "limit=1000") {
		t.Fatalf("Anthropic 应带 limit=1000：%s", urls[0])
	}
	if headers[1].Get("Authorization") != "Bearer sk-ant" || headers[1].Get("x-api-key") != "" {
		t.Fatalf("第二条路应换成 Bearer：%v", headers[1])
	}
	if *count != 2 {
		t.Fatalf("总请求数应为 2，实际 %d", *count)
	}
}

func TestProviderModelsOpenAINoRetryOn5xx(t *testing.T) {
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream busy"}}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/models", "apiFormat": "openai-compatible", "key": "k",
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != false || !strings.Contains(anyText(payload["message"]), "upstream busy") {
		t.Fatalf("错误文案不对：%v", payload)
	}
	if *count != 1 {
		t.Fatalf("5xx 不该重试，实际 %d 次", *count)
	}
}

func TestProviderModelsEmptyKey401Explains(t *testing.T) {
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"You didn't provide an API key."}}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/models", "apiFormat": "openai-compatible", "key": "",
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["code"] != "MODELS_KEY_MISSING" {
		t.Fatalf("空 Key 401 的 code 应为 MODELS_KEY_MISSING，实际 %v", payload["code"])
	}
	if !strings.Contains(anyText(payload["message"]), "没有填写 API Key") {
		t.Fatalf("空 Key 提示不对：%v", payload["message"])
	}
	// 上游原话单独下发，页面拼进「服务商原话：」那一行。
	if !strings.Contains(anyText(payload["upstream"]), "You didn't provide an API key.") {
		t.Fatalf("空 Key 的上游原话没带出来：%v", payload["upstream"])
	}
	if *count != 1 {
		t.Fatalf("OpenAI 系 401 只该发 1 次，实际 %d", *count)
	}
}

func TestProviderModelsHTMLAndBadJSON(t *testing.T) {
	h := New(logx.Discard())
	htmlUpstream, _ := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		_, _ = w.Write([]byte("<!doctype html>\n<html><head><title>New API</title></head></html>"))
	})
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": htmlUpstream.URL + "/models", "apiFormat": "openai-compatible", "key": "k",
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["code"] != "MODELS_HTML_RESPONSE" {
		t.Fatalf("HTML 响应的 code 应为 MODELS_HTML_RESPONSE，实际 %v", payload["code"])
	}
	// 页面要拿「试哪个地址」直接显示，不该从文案里反解析。
	if !strings.HasSuffix(anyText(payload["hintedUrl"]), "/v1") {
		t.Fatalf("HTML 响应没给出建议的版本段地址：%v", payload["hintedUrl"])
	}
	if !strings.Contains(anyText(payload["url"]), "/models") {
		t.Fatalf("HTML 响应没带实际请求地址：%v", payload["url"])
	}

	badUpstream, _ := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		_, _ = w.Write([]byte("not json at all"))
	})
	rec = httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": badUpstream.URL + "/models", "apiFormat": "openai-compatible", "key": "k",
	}))
	payload = providerJSON(t, rec.Body.Bytes())
	if payload["code"] != "MODELS_NOT_JSON" {
		t.Fatalf("非 JSON 的 code 应为 MODELS_NOT_JSON，实际 %v", payload["code"])
	}
	if !strings.Contains(anyText(payload["snippet"]), "not json at all") {
		t.Fatalf("非 JSON 没带原文开头：%v", payload["snippet"])
	}
}

func TestProviderModelsEmptyData(t *testing.T) {
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/v1/models", "apiFormat": "anthropic", "key": "k",
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["code"] != "MODELS_EMPTY_LIST" {
		t.Fatalf("空列表的 code 应为 MODELS_EMPTY_LIST，实际 %v", payload["code"])
	}
	if !strings.Contains(anyText(payload["url"]), "/v1/models") {
		t.Fatalf("空列表没带实际请求地址：%v", payload["url"])
	}
	if *count != 1 {
		t.Fatalf("200 + 空列表不该重试，实际 %d", *count)
	}
}

func TestProviderModelsKeyRefAndKeyUnresolved(t *testing.T) {
	upstream, _ := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if r.Header.Get("Authorization") != "Bearer from-store" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	})
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string {
		if ref == "provider:p1" {
			return "from-store"
		}
		return ""
	})
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/models", "apiFormat": "openai-compatible", "keyRef": "provider:p1",
	}))
	if providerJSON(t, rec.Body.Bytes())["ok"] != true {
		t.Fatalf("keyRef 未解析：%s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/models", "apiFormat": "openai-compatible", "keyRef": "provider:missing",
	}))
	if rec.Code != http.StatusConflict || providerJSON(t, rec.Body.Bytes())["keyUnresolved"] != true {
		t.Fatalf("缺失 keyRef 应回 409：%d %s", rec.Code, rec.Body.String())
	}
}

func TestParseModelList(t *testing.T) {
	cases := []struct {
		payload map[string]any
		want    []string
	}{
		{map[string]any{"data": []any{
			map[string]any{"id": "claude-opus-5", "display_name": "Claude Opus 5"},
			map[string]any{"id": "claude-haiku-4-5"},
		}}, []string{"claude-haiku-4-5", "claude-opus-5"}},
		{map[string]any{"data": []any{"b-model", map[string]any{"id": "a-model"}}}, []string{"a-model", "b-model"}},
		{map[string]any{"data": []any{map[string]any{"id": "ok"}, map[string]any{}, map[string]any{"id": ""}, nil}}, []string{"ok"}},
		{map[string]any{}, []string{}},
	}
	for _, tc := range cases {
		got := parseModelList(tc.payload)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("parseModelList(%v)=%v，期望 %v", tc.payload, got, tc.want)
		}
	}
}
