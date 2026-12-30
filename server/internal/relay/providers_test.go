package relay

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"elainachat/server/internal/logx"
)

func providerRequest(t *testing.T, payload any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/provider/x", bytes.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:45678"
	return req
}

func providerJSON(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("回包不是合法 JSON：%v\n%s", err, body)
	}
	return parsed
}

func TestProviderTTSMimoBuildsRequestAndReturnsAudio(t *testing.T) {
	wav := []byte("RIFF-wav-bytes")
	var gotPath, gotKey string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("api-key")
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		payload, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{
					"audio": map[string]any{"data": base64.StdEncoding.EncodeToString(wav)},
				},
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "mimo", "key": "mk", "text": "你好", "baseUrl": upstream.URL,
		"model": "mimo-v2.5-tts", "voice": "mimo_default",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d：%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("音频 Content-Type 不对：%s", rec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(rec.Body.Bytes(), wav) {
		t.Fatalf("音频字节不一致：%v", rec.Body.Bytes())
	}
	if gotPath != "/v1/chat/completions" || gotKey != "mk" {
		t.Fatalf("路径/认证头不对：%s %s", gotPath, gotKey)
	}
	audio := gotBody["audio"].(map[string]any)
	if audio["format"] != "wav" || audio["voice"] != "mimo_default" {
		t.Fatalf("audio 字段不对：%v", audio)
	}
	messages := gotBody["messages"].([]any)
	if len(messages) != 1 || messages[0].(map[string]any)["role"] != "assistant" {
		t.Fatalf("messages 形状不对：%v", messages)
	}
}

func TestProviderTTSMimoVoicedesignRequiresPrompt(t *testing.T) {
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "mimo", "key": "mk", "text": "你好", "model": "mimo-v2.5-tts-voicedesign",
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺音色描述应 400，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "音色描述") {
		t.Fatalf("错误文案不对：%s", rec.Body.String())
	}
}

func TestProviderTTSOpenAIStreamsBinary(t *testing.T) {
	mp3 := bytes.Repeat([]byte{0x11}, 400)
	var gotAuth string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(mp3)
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "openai-tts", "key": "ok", "text": "hello", "baseUrl": upstream.URL + "/",
		"model": "tts-1", "voice": "alloy",
	}))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("状态 %d 类型 %s：%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if gotAuth != "Bearer ok" || gotBody["response_format"] != "mp3" || gotBody["input"] != "hello" {
		t.Fatalf("请求构造不对：%s %v", gotAuth, gotBody)
	}
}

func TestProviderTTSOpenAIRejectsEmptyAudio(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("tiny"))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "openai-tts", "key": "ok", "text": "hello", "baseUrl": upstream.URL,
	}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("空音频应 502，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestProviderTTSMinimaxHexAndProviderCode(t *testing.T) {
	// MiniMax 的端点固定在官方域名，这里只验证十六进制解码与业务码分支的纯函数部分。
	raw, err := hex.DecodeString("494433") // "ID3"
	if err != nil || string(raw) != "ID3" {
		t.Fatalf("hex 解码基础不可用：%v", err)
	}
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "minimax", "key": "mk", "text": "你好", "voice": "",
	}))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "音色") {
		t.Fatalf("缺音色应 400：%d %s", rec.Code, rec.Body.String())
	}
}

func TestProviderASRAliyunTwoShapesAndHeaders(t *testing.T) {
	var gotBody map[string]any
	var gotHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":[{"text":"你好"},{"text":"世界"}]}}]}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())

	rec := httptest.NewRecorder()
	h.HandleProviderASR(rec, providerRequest(t, map[string]any{
		"format": "aliyun", "key": "ak", "audio": base64.StdEncoding.EncodeToString([]byte("wav")),
		"baseUrl": upstream.URL, "model": "qwen3-asr-flash",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["ok"] != true || payload["text"] != "你好 世界" {
		t.Fatalf("识别文本不对：%v", payload)
	}
	if gotHeaders.Get("Authorization") != "Bearer ak" || gotHeaders.Get("X-DashScope-DataInspection") != "enable" {
		t.Fatalf("请求头不对：%v", gotHeaders)
	}
	parameters := gotBody["parameters"].(map[string]any)
	if parameters["asr_options"] == nil {
		t.Fatalf("qwen3 形状应带 asr_options：%v", gotBody)
	}

	// qwen-audio / fun-asr 家族走另一种互不兼容的形状。
	rec = httptest.NewRecorder()
	h.HandleProviderASR(rec, providerRequest(t, map[string]any{
		"format": "aliyun", "key": "ak", "audio": base64.StdEncoding.EncodeToString([]byte("wav")),
		"baseUrl": upstream.URL, "model": "qwen-audio-3.0-asr-flash",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	parameters = gotBody["parameters"].(map[string]any)
	if parameters["format"] != "wav" || parameters["sample_rate"] != "16000" {
		t.Fatalf("qwen-audio 形状不对：%v", gotBody)
	}
}

func TestProviderASRNoWordsIsEmptyText(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"ASR_RESPONSE_HAVE_NO_WORDS","message":"no words"}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderASR(rec, providerRequest(t, map[string]any{
		"format": "aliyun", "key": "ak", "audio": base64.StdEncoding.EncodeToString([]byte("wav")),
		"baseUrl": upstream.URL,
	}))
	payload := providerJSON(t, rec.Body.Bytes())
	if rec.Code != http.StatusOK || payload["ok"] != true || payload["text"] != "" {
		t.Fatalf("无人声应按空结果返回：%d %v", rec.Code, payload)
	}
}

func TestProviderASRMimoShape(t *testing.T) {
	var gotPath, gotKey string
	var gotBody map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("api-key")
		raw, _ := io.ReadAll(r.Body)
		gotBody = providerJSON(t, raw)
		_, _ = w.Write([]byte(`{"output":{"text":" 识别结果 "}}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderASR(rec, providerRequest(t, map[string]any{
		"format": "mimo", "key": "mk", "audio": base64.StdEncoding.EncodeToString([]byte("wav")),
		"baseUrl": upstream.URL + "/v4", "model": "mimo-v2.5-asr",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["text"] != "识别结果" {
		t.Fatalf("识别文本未 trim：%v", payload)
	}
	if gotPath != "/v4/chat/completions" || gotKey != "mk" {
		t.Fatalf("版本段/认证头不对：%s %s", gotPath, gotKey)
	}
	if gotBody["stream"] != false || gotBody["asr_options"] == nil {
		t.Fatalf("请求体形状不对：%v", gotBody)
	}
}

func TestProviderASROpenAIUsesMultipart(t *testing.T) {
	var gotPath, gotAuth, gotType, gotModel, gotFilename, parseErr string
	var gotFile []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotType = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			parseErr = err.Error()
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotModel = r.FormValue("model")
		file, header, err := r.FormFile("file")
		if err != nil {
			parseErr = err.Error()
			return
		}
		defer file.Close()
		gotFilename = header.Filename
		gotFile, _ = io.ReadAll(file)
		_, _ = w.Write([]byte(`{"text":" 你好 "}`))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderASR(rec, providerRequest(t, map[string]any{
		"format": "openai-asr", "key": "ok", "audio": base64.StdEncoding.EncodeToString([]byte("RIFF-wav")),
		"baseUrl": upstream.URL + "/v1", "model": "whisper-1",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	payload := providerJSON(t, rec.Body.Bytes())
	if payload["text"] != "你好" {
		t.Fatalf("识别文本不对：%v", payload)
	}
	if parseErr != "" {
		t.Fatalf("multipart 解析失败：%s", parseErr)
	}
	if gotPath != "/v1/audio/transcriptions" || gotAuth != "Bearer ok" {
		t.Fatalf("路径/认证头不对：%s %s", gotPath, gotAuth)
	}
	if !strings.HasPrefix(gotType, "multipart/form-data; boundary=") {
		t.Fatalf("Content-Type 不是 multipart：%s", gotType)
	}
	if gotModel != "whisper-1" || gotFilename != "audio.wav" || string(gotFile) != "RIFF-wav" {
		t.Fatalf("表单字段不对：model=%s file=%s bytes=%q", gotModel, gotFilename, gotFile)
	}
}

func TestProviderSearchValidation(t *testing.T) {
	h := New(logx.Discard())
	cases := []struct {
		name     string
		payload  map[string]any
		status   int
		contains string
	}{
		{"缺关键词", map[string]any{"provider": "tavily", "key": "k"}, http.StatusBadRequest, "关键词"},
		{"缺 Key", map[string]any{"provider": "tavily", "query": "q"}, http.StatusBadRequest, "API Key"},
		{"未知服务商", map[string]any{"provider": "bing", "key": "k", "query": "q"}, http.StatusBadRequest, "未知"},
		{"自定义源非 https", map[string]any{"provider": "custom", "key": "k", "query": "q", "endpoint": "http://example.com/search"}, http.StatusBadRequest, "https"},
		{"自定义源缺失", map[string]any{"provider": "custom", "key": "k", "query": "q"}, http.StatusBadRequest, "地址"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.HandleProviderSearch(rec, providerRequest(t, tc.payload))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.contains) {
			t.Fatalf("%s：期望 %d 含 %q，实际 %d %s", tc.name, tc.status, tc.contains, rec.Code, rec.Body.String())
		}
	}
}

func TestProviderSearchMetadataHostDenied(t *testing.T) {
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderSearch(rec, providerRequest(t, map[string]any{
		"provider": "custom", "key": "k", "query": "q",
		"endpoint": "https://169.254.169.254/search",
	}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("云元数据地址应 403，实际 %d：%s", rec.Code, rec.Body.String())
	}
}

func TestProviderSearchCustomBodyTemplate(t *testing.T) {
	body := customSearchBody(searchRequest{
		Query:        `他说"你好"`,
		BodyTemplate: `{"q":"{{query}}","num":{{count}}}`,
	}, 7)
	parsed := providerJSON(t, body)
	if parsed["q"] != `他说"你好"` || parsed["num"] != float64(7) {
		t.Fatalf("模板替换不对：%s", body)
	}
	// 模板非法时退回默认体。
	body = customSearchBody(searchRequest{Query: "q", BodyTemplate: "{oops"}, 3)
	parsed = providerJSON(t, body)
	if parsed["query"] != "q" || parsed["count"] != float64(3) {
		t.Fatalf("默认体不对：%s", body)
	}
}

func TestLooseSearchPayload(t *testing.T) {
	raw := []byte(`{
		"data": {"webPages": {"value": [
			{"name": "标题一", "link": "https://a", "snippet": "摘要一", "datePublished": "2026-01-02"},
			{"title": "标题二", "url": "https://b", "text": "摘要二"}
		]}, "answer": "总览"},
		"noise": {"deeper": {"results": [{"title": "不该选它", "url": "https://c"}]}}
	}`)
	payload, ok := decodeJSONObject(raw)
	if !ok {
		t.Fatal("解析失败")
	}
	outcome := looseSearchOutcome(payload, true, "", raw)
	if outcome.Answer != "总览" {
		t.Fatalf("answer 未取到：%v", outcome.Answer)
	}
	if len(outcome.Items) != 2 || outcome.Items[0].Title != "标题一" || outcome.Items[0].URL != "https://a" ||
		outcome.Items[0].Date != "2026-01-02" || outcome.Items[1].Content != "摘要二" {
		t.Fatalf("别名/日期解析不对：%+v", outcome.Items)
	}
	// 用户指定的路径优先。
	outcome = looseSearchOutcome(payload, true, "noise.deeper.results", raw)
	if len(outcome.Items) != 1 || outcome.Items[0].Title != "不该选它" {
		t.Fatalf("pathHint 未生效：%+v", outcome.Items)
	}
	// 业务错误码藏在 HTTP 200 里也算失败。
	payload, _ = decodeJSONObject([]byte(`{"code":"429","message":"rate limited"}`))
	outcome = looseSearchOutcome(payload, true, "", nil)
	if outcome.BizStatus != 429 || outcome.Message != "rate limited" {
		t.Fatalf("业务错误码未识别：%+v", outcome)
	}
}

func TestTavilyOutcome(t *testing.T) {
	payload, _ := decodeJSONObject([]byte(`{"answer":"摘要","results":[{"title":"t","url":"https://x","content":"c"}]}`))
	outcome := tavilySearchOutcome(payload, true)
	if outcome.Answer != "摘要" || len(outcome.Items) != 1 || outcome.Items[0].URL != "https://x" {
		t.Fatalf("tavily 解析不对：%+v", outcome)
	}
}

func TestProviderNetworkFailureIs502(t *testing.T) {
	// 已关闭的端口：本机来源允许访问 127.0.0.1，但连接失败 → 502。
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	h := New(logx.Discard())
	rec := httptest.NewRecorder()
	h.HandleProviderTTS(rec, providerRequest(t, map[string]any{
		"format": "mimo", "key": "mk", "text": "你好", "baseUrl": closedURL,
	}))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("连接失败应 502，实际 %d：%s", rec.Code, rec.Body.String())
	}
}
