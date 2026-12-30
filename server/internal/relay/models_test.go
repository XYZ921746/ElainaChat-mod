package relay

import (
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestAnthropicModelsURLLimitPreservesQuery(t *testing.T) {
	cases := []struct{ input, want string }{
		{"https://gw.example/v1/models", "https://gw.example/v1/models?limit=1000"},
		{"https://gw.example/v1/models?beta=true", "https://gw.example/v1/models?beta=true&limit=1000"},
		{"https://gw.example/models?a=hello%20world&b=x+y", "https://gw.example/models?a=hello%20world&b=x+y&limit=1000"},
		{"https://gw.example/models?a", "https://gw.example/models?a&limit=1000"},
		{"https://gw.example/models?a=1&a=2", "https://gw.example/models?a=1&a=2&limit=1000"},
		{"https://gw.example/models?limit=50", "https://gw.example/models?limit=50"},
		{"https://gw.example/models?foo=limit&limit=50", "https://gw.example/models?foo=limit&limit=50"},
		{"https://gw.example/models?%6cimit=50", "https://gw.example/models?%6cimit=50"},
		{"https://gw.example/models?LIMIT=50", "https://gw.example/models?LIMIT=50&limit=1000"},
		{"https://gw.example/models?beta=true#fragment", "https://gw.example/models?beta=true&limit=1000#fragment"},
		{"https://gw.example/models#fragment", "https://gw.example/models?limit=1000#fragment"},
		{"https://gw.example/models?", "https://gw.example/models?limit=1000"},
		{"https://gw.example/models?a=1&", "https://gw.example/models?a=1&limit=1000"},
	}
	for _, tc := range cases {
		if got := anthropicModelsURLWithLimit(tc.input); got != tc.want {
			t.Fatalf("anthropicModelsURLWithLimit(%q) = %q，期望 %q", tc.input, got, tc.want)
		}
	}
}

func TestProviderModelsAnthropicExistingQuery(t *testing.T) {
	var queries []string
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		queries = append(queries, r.URL.RawQuery)
		if n == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"authentication_error"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-x"}]}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/v1/models?api-version=2026-01&tag=a%20b#ignored", "apiFormat": "anthropic", "key": "sk-ant",
	}))
	if providerJSON(t, rec.Body.Bytes())["ok"] != true {
		t.Fatalf("带 query 的 Anthropic 模型请求失败：%s", rec.Body.String())
	}
	if *count != 2 || queries[0] != "api-version=2026-01&tag=a%20b&limit=1000" || queries[1] != "api-version=2026-01&tag=a%20b" {
		t.Fatalf("query 顺序、转义或第二次 Bearer 地址被改写：%v（请求 %d 次）", queries, *count)
	}
}

func TestProviderModelsAnthropicEmptyKeySendsNoAuth(t *testing.T) {
	var got http.Header
	upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-x"}]}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/v1/models", "apiFormat": "anthropic", "key": "",
	}))
	if providerJSON(t, rec.Body.Bytes())["ok"] != true {
		t.Fatalf("空 Key 的免鉴权 Anthropic 列表应放行：%s", rec.Body.String())
	}
	if *count != 1 || got.Get("x-api-key") != "" || got.Get("Authorization") != "" || got.Get("anthropic-version") != anthropicVersion {
		t.Fatalf("空 Key 不应发送认证头，且应只尝试一次：count=%d headers=%v", *count, got)
	}
}

func TestProviderModelsInlineKeyWinsOverKeyRef(t *testing.T) {
	var auth string
	upstream, _ := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	})
	h := New(logx.Discard())
	h.SetSecretResolver(func(ref string) string { return "from-store" })
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/models", "apiFormat": "openai-compatible",
		"key": "inline-key", "keyRef": "provider:p1",
	}))
	if auth != "Bearer inline-key" {
		t.Fatalf("显式 Key 应优先于 keyRef：%q", auth)
	}
}

func TestProviderModelsAnthropicRetryStatuses(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			upstream, count := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"denied"}}`))
			})
			h := New(logx.Discard())
			rec := httptest.NewRecorder()
			h.HandleProviderModels(rec, providerRequest(t, map[string]any{
				"endpoint": upstream.URL + "/v1/models", "apiFormat": "anthropic", "key": "k",
			}))
			want := int32(2)
			if status >= 500 {
				want = 1
			}
			if *count != want {
				t.Fatalf("HTTP %d 应请求 %d 次，实际 %d", status, want, *count)
			}
			if providerJSON(t, rec.Body.Bytes())["ok"] != false {
				t.Fatalf("HTTP %d 不应被当成功：%s", status, rec.Body.String())
			}
		})
	}
}

func TestProviderModelsReturnsDisplayNames(t *testing.T) {
	upstream, _ := modelsUpstream(t, func(w http.ResponseWriter, r *http.Request, n int) {
		_, _ = w.Write([]byte(`{"data":[{"id":"group/deepseek","display_name":"111"},{"id":"group/k3.2-flash","display_name":"222"},{"id":"plain"}]}`))
	})
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderModels(rec, providerRequest(t, map[string]any{
		"endpoint": upstream.URL + "/v1/models", "apiFormat": "openai-compatible",
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != true {
		t.Fatalf("获取模型列表失败：%s", rec.Body.String())
	}
	names, ok := payload["modelNames"].(map[string]any)
	if !ok || names["group/deepseek"] != "111" || names["group/k3.2-flash"] != "222" {
		t.Fatalf("modelNames 没带 display_name：%v", payload["modelNames"])
	}
	if _, exists := names["plain"]; exists {
		t.Fatalf("没有 display_name 的模型不应进 modelNames：%v", names)
	}
	models := payload["models"].([]any)
	if len(models) != 3 {
		t.Fatalf("models 仍应是 id 列表：%v", models)
	}
}

func TestParseModelList(t *testing.T) {
	cases := []struct {
		payload map[string]any
		want    []string
		names   map[string]string
	}{
		{map[string]any{"data": []any{
			map[string]any{"id": "claude-opus-5", "display_name": "Claude Opus 5"},
			map[string]any{"id": "claude-haiku-4-5"},
		}}, []string{"claude-haiku-4-5", "claude-opus-5"}, map[string]string{"claude-opus-5": "Claude Opus 5"}},
		{map[string]any{"data": []any{"b-model", map[string]any{"id": "a-model"}}}, []string{"a-model", "b-model"}, map[string]string{}},
		{map[string]any{"data": []any{map[string]any{"id": "ok"}, map[string]any{}, map[string]any{"id": ""}, nil}}, []string{"ok"}, map[string]string{}},
		{map[string]any{"data": []any{
			map[string]any{"id": "same", "display_name": " same "},
			map[string]any{"id": "empty", "display_name": "  "},
		}}, []string{"empty", "same"}, map[string]string{}},
		{map[string]any{}, []string{}, map[string]string{}},
	}
	for _, tc := range cases {
		got, names := parseModelList(tc.payload)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("parseModelList(%v) 模型=%v，期望 %v", tc.payload, got, tc.want)
		}
		if len(names) != len(tc.names) {
			t.Fatalf("parseModelList(%v) 显示名=%v，期望 %v", tc.payload, names, tc.names)
		}
		for k, want := range tc.names {
			if names[k] != want {
				t.Fatalf("parseModelList(%v) names[%s]=%q，期望 %q", tc.payload, k, names[k], want)
			}
		}
	}
}
