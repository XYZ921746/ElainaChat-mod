package relay

// 语音转文字代理：阿里百炼、小米 MiMo 与 OpenAI 兼容 /audio/transcriptions 的请求形状不同，
// 且阿里按模型家族分两种互不兼容的体（qwen3 与 qwen-audio/fun-asr），都收在服务端。
// 「音频里没有人声」在阿里 3.x 上回 HTTP 400 + NO_WORDS：这不是失败，归成空文本，
// 否则「测试」按钮的 0.5 秒静音会把有效 Key 误报成错误。

import (
	"bytes"
	"encoding/base64"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

const (
	aliyunASRDefaultURL   = "https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation"
	aliyunASRDefaultMod   = "qwen3-asr-flash"
	mimoASRDefaultBase    = "https://api.xiaomimimo.com"
	mimoASRDefaultModel   = "mimo-v2.5-asr"
	openaiASRDefaultBase  = "https://api.openai.com/v1"
	openaiASRDefaultModel = "whisper-1"
	asrSampleRate         = "16000"
)

type asrRequest struct {
	Format  string `json:"format"`
	Key     string `json:"key"`
	KeyRef  string `json:"keyRef"`
	Audio   string `json:"audio"` // WAV 的纯 base64（服务端拼成 data URL）
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
}

// HandleProviderASR 处理 POST /api/provider/asr，成功时回 {ok,status,text}。
func (h *Handler) HandleProviderASR(w http.ResponseWriter, r *http.Request) {
	var req asrRequest
	if !readProviderBody(w, r, asrRequestBodyMax, &req) {
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	if req.Key == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppKeyMissing, "缺少语音转文字服务的 API Key")
		return
	}
	if strings.TrimSpace(req.Audio) == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "缺少录音音频")
		return
	}
	switch req.Format {
	case "aliyun":
		h.handleAliyunASR(w, r, req)
	case "mimo":
		h.handleMimoASR(w, r, req)
	case "openai-asr":
		h.handleOpenAIASR(w, r, req)
	default:
		writeProviderFailure(w, http.StatusBadRequest, 0, codeUnsupportedFormat, "未知的语音转文字协议")
	}
}

func (h *Handler) handleAliyunASR(w http.ResponseWriter, r *http.Request, req asrRequest) {
	endpoint := strings.TrimSpace(req.BaseURL)
	if endpoint == "" {
		endpoint = aliyunASRDefaultURL
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = aliyunASRDefaultMod
	}
	// 流式（实时）模型走 WebSocket，本应用是「录完整段 → 一次 HTTP」，调不了它。
	if strings.Contains(strings.ToLower(model), "streaming") {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeUnsupportedFormat,
			"「"+model+"」是实时流式模型（走 WebSocket），本应用使用非流式识别，无法调用；"+
				"请改用同系列的非流式模型：qwen-audio-3.0-asr-flash 或 qwen3-asr-flash。")
		return
	}
	data := "data:audio/wav;base64," + req.Audio
	lowerModel := strings.ToLower(model)
	var body []byte
	if strings.HasPrefix(lowerModel, "qwen-audio-") || strings.HasPrefix(lowerModel, "fun-asr") {
		// qwen-audio-3.x-asr-flash / fun-asr-flash：input_audio 形状 + 必填 format。
		body = mustJSONBytes(map[string]any{
			"model": model,
			"input": map[string]any{
				"messages": []any{map[string]any{
					"role":    "user",
					"content": []any{map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": data}}},
				}},
			},
			"parameters": map[string]any{"format": "wav", "sample_rate": asrSampleRate},
		})
	} else {
		body = mustJSONBytes(map[string]any{
			"model": model,
			"input": map[string]any{
				"messages": []any{map[string]any{
					"role":    "user",
					"content": []any{map[string]any{"audio": data}},
				}},
			},
			"parameters": map[string]any{"asr_options": map[string]any{"language": "zh", "enable_itn": true}},
		})
	}
	headers := map[string]string{
		"Authorization":              "Bearer " + req.Key,
		"X-DashScope-DataInspection": "enable",
		"Content-Type":               "application/json",
	}
	resp, written := h.fetchProvider(w, r, http.MethodPost, endpoint, headers, body, asrProxyTimeout, "ASR")
	if written {
		return
	}
	payload, parsed := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		if parsed && isASRNoWords(payload, resp.Body) {
			writeProviderJSON(w, http.StatusOK, map[string]any{"ok": true, "status": resp.Status, "text": ""})
			return
		}
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "阿里百炼语音识别失败")
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status, "text": asrText(payload),
	})
}

func (h *Handler) handleMimoASR(w http.ResponseWriter, r *http.Request, req asrRequest) {
	base := stripChatFunctionSuffix(req.BaseURL)
	if base == "" {
		base = mimoASRDefaultBase
	}
	if !versionSuffixRe.MatchString(base) {
		base += "/v1"
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = mimoASRDefaultModel
	}
	body := mustJSONBytes(map[string]any{
		"model": model,
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{map[string]any{
				"type": "input_audio",
				"input_audio": map[string]any{
					"data":   "data:audio/wav;base64," + req.Audio,
					"format": "wav",
				},
			}},
		}},
		"asr_options": map[string]any{"language": "zh"},
		"stream":      false,
	})
	headers := map[string]string{"api-key": req.Key, "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, base+"/chat/completions", headers, body, asrProxyTimeout, "ASR")
	if written {
		return
	}
	payload, parsed := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		if parsed && isASRNoWords(payload, resp.Body) {
			writeProviderJSON(w, http.StatusOK, map[string]any{"ok": true, "status": resp.Status, "text": ""})
			return
		}
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "小米 MiMo 语音识别失败")
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status, "text": asrText(payload),
	})
}

func (h *Handler) handleOpenAIASR(w http.ResponseWriter, r *http.Request, req asrRequest) {
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if strings.HasSuffix(strings.ToLower(base), "/audio/transcriptions") {
		base = strings.TrimRight(base[:len(base)-len("/audio/transcriptions")], "/")
	}
	if base == "" {
		base = openaiASRDefaultBase
	}
	if !versionSuffixRe.MatchString(base) {
		base += "/v1"
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = openaiASRDefaultModel
	}
	audio, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.Audio))
	if err != nil || len(audio) == 0 {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "录音音频格式无效")
		return
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("model", model)
	_ = writer.WriteField("response_format", "json")
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename="audio.wav"`)
	header.Set("Content-Type", "audio/wav")
	part, err := writer.CreatePart(header)
	if err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, "语音请求构造失败")
		return
	}
	_, _ = part.Write(audio)
	if err := writer.Close(); err != nil {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeBadRequest, "语音请求构造失败")
		return
	}
	headers := map[string]string{
		"Authorization": "Bearer " + req.Key,
		"Content-Type":  writer.FormDataContentType(),
	}
	resp, written := h.fetchProvider(w, r, http.MethodPost, base+"/audio/transcriptions", headers, body.Bytes(), asrProxyTimeout, "ASR")
	if written {
		return
	}
	payload, parsed := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		if parsed && isASRNoWords(payload, resp.Body) {
			writeProviderJSON(w, http.StatusOK, map[string]any{"ok": true, "status": resp.Status, "text": ""})
			return
		}
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "语音识别失败")
		return
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": true, "status": resp.Status, "text": asrText(payload),
	})
}

// asrText 提取识别文本：choices[0].message.content（数组时取各段 text 拼接）、output.text 或顶层 text。
func asrText(payload map[string]any) string {
	var content any
	if choices, ok := nestedValue(payload, "choices").([]any); ok && len(choices) > 0 {
		content = nestedValue(choices[0], "message", "content")
	}
	if content == nil {
		content = payload["text"]
	}
	if content == nil {
		content = nestedValue(payload, "output", "text")
	}
	switch value := content.(type) {
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			parts = append(parts, anyText(nestedValue(item, "text")))
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	default:
		return strings.TrimSpace(anyText(content))
	}
}

// isASRNoWords 复刻前端的判定：错误体的 code/message/base_resp/error 里出现
// NO_WORDS 或 "no words" 就是「音频里没有人声」；字段名不固定时整体序列化再找一次。
func isASRNoWords(payload map[string]any, rawBody []byte) bool {
	probe := strings.ToLower(strings.Join([]string{
		anyText(payload["code"]),
		anyText(payload["message"]),
		anyText(nestedValue(payload, "base_resp", "status_msg")),
		anyText(nestedValue(payload, "error", "message")),
		anyText(payload["error"]),
	}, " "))
	if strings.Contains(probe, "no_words") || strings.Contains(probe, "no words") ||
		strings.Contains(probe, "no-words") {
		return true
	}
	return strings.Contains(strings.ToLower(string(rawBody)), "no_words")
}
