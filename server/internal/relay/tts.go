package relay

// 文字转语音代理：四家协议（MiMo / OpenAI 兼容 / MiniMax / 阿里千问）的请求构造与
// 音频提取都在服务端完成，端点统一回二进制音频（audio/wav 或 audio/mpeg）。
// 页面只负责音色/语速等配置与播放；原先只有裸 fetch 能拿到的二进制响应，
// 现在同源一次请求就能拿到，CORS 预检也一并消失。

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

const (
	mimoDefaultBaseURL    = "https://api.xiaomimimo.com"
	openaiTTSDefaultURL   = "https://api.openai.com/v1"
	minimaxTTSEndpoint    = "https://api.minimaxi.com/v1/t2a_v2"
	dashscopeTTSEndpoint  = "https://dashscope.aliyuncs.com/api/v1/services/aigc/multimodal-generation/generation"
	mimoVoicedesignModel  = "mimo-v2.5-tts-voicedesign"
	mimoVoicecloneModel   = "mimo-v2.5-tts-voiceclone"
	defaultTTSTextMaxByte = 32 << 10
)

var (
	chatFunctionSuffixRe = regexp.MustCompile(`(?i)/(?:chat/completions|completions|responses|messages)$`)
	versionSuffixRe      = regexp.MustCompile(`(?i)/v\d+$`)
)

type ttsRequest struct {
	Format       string   `json:"format"`
	Key          string   `json:"key"`
	KeyRef       string   `json:"keyRef"`
	Text         string   `json:"text"`
	Model        string   `json:"model"`
	Voice        string   `json:"voice"`
	BaseURL      string   `json:"baseUrl"`
	Lang         string   `json:"lang"`
	Speed        *float64 `json:"speed"`
	Volume       *float64 `json:"volume"`
	DesignPrompt string   `json:"designPrompt"`
	CloneSample  string   `json:"cloneSample"`
}

// HandleProviderTTS 处理 POST /api/provider/tts，成功时回音频二进制。
func (h *Handler) HandleProviderTTS(w http.ResponseWriter, r *http.Request) {
	var req ttsRequest
	if !readProviderBody(w, r, ttsRequestBodyMax, &req) {
		return
	}
	var keyOK bool
	req.Key, keyOK = h.resolveKeyState(req.Key, req.KeyRef)
	if !keyOK {
		writeKeyUnresolved(w)
		return
	}
	if req.Key == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeAppKeyMissing, "缺少文字转语音服务的 API Key")
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "缺少要朗读的文本")
		return
	}
	if len(req.Text) > defaultTTSTextMaxByte {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingInput, "朗读文本过长")
		return
	}
	switch req.Format {
	case "mimo":
		h.handleMimoTTS(w, r, req)
	case "openai-tts":
		h.handleOpenAITTS(w, r, req)
	case "minimax":
		h.handleMinimaxTTS(w, r, req)
	case "dashscope":
		h.handleDashscopeTTS(w, r, req)
	default:
		writeProviderFailure(w, http.StatusBadRequest, 0, codeUnsupportedFormat, "未知的文字转语音协议")
	}
}

func (h *Handler) handleMimoTTS(w http.ResponseWriter, r *http.Request, req ttsRequest) {
	base := stripChatFunctionSuffix(req.BaseURL)
	if base == "" {
		base = mimoDefaultBaseURL
	}
	if !versionSuffixRe.MatchString(base) {
		base += "/v1"
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "mimo-v2.5-tts"
	}
	audio := map[string]any{"format": "wav"}
	assistant := map[string]any{"role": "assistant", "content": req.Text}
	var messages []any
	switch model {
	case mimoVoicedesignModel:
		// 音色设计：user 消息里的描述必填，且该模型不支持 voice 字段。
		prompt := strings.TrimSpace(req.DesignPrompt)
		if prompt == "" {
			writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingConfig, "请先填写音色描述（voicedesign 模型必填）")
			return
		}
		messages = []any{map[string]any{"role": "user", "content": prompt}, assistant}
	case mimoVoicecloneModel:
		// 音色复刻：参考音频样本（base64 data URL）必填，放在 audio.voice 里。
		sample := strings.TrimSpace(req.CloneSample)
		if sample == "" {
			writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingConfig, "请先上传音色复刻的参考音频样本")
			return
		}
		if !strings.HasPrefix(strings.ToLower(sample), "data:audio/") {
			sample = "data:audio/wav;base64," + sample
		}
		audio["voice"] = sample
		messages = []any{map[string]any{"role": "user", "content": ""}, assistant}
	default:
		voice := strings.TrimSpace(req.Voice)
		if voice == "" {
			voice = "mimo_default"
		}
		audio["voice"] = voice
		messages = []any{assistant}
	}
	body := mustJSONBytes(map[string]any{"model": model, "messages": messages, "audio": audio})
	headers := map[string]string{"api-key": req.Key, "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, base+"/chat/completions", headers, body, ttsProxyTimeout, "TTS")
	if written {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "小米 MiMo 语音生成失败")
		return
	}
	audioBase64 := ""
	if choices, ok := nestedValue(payload, "choices").([]any); ok && len(choices) > 0 {
		audioBase64 = strings.TrimSpace(anyText(nestedValue(choices[0], "message", "audio", "data")))
	}
	if audioBase64 == "" {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "小米 MiMo 语音返回了空音频")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(audioBase64)
	if err != nil || len(raw) == 0 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "小米 MiMo 语音返回的音频不是合法 base64")
		return
	}
	writeProviderAudio(w, raw, "wav")
}

func (h *Handler) handleOpenAITTS(w http.ResponseWriter, r *http.Request, req ttsRequest) {
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if base == "" {
		base = openaiTTSDefaultURL
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "tts-1"
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = "alloy"
	}
	body := mustJSONBytes(map[string]any{
		"model": model, "input": req.Text, "voice": voice, "response_format": "mp3",
	})
	headers := map[string]string{"Authorization": "Bearer " + req.Key, "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, base+"/audio/speech", headers, body, ttsProxyTimeout, "TTS")
	if written {
		return
	}
	if !isSuccessStatus(resp.Status) {
		payload, _ := decodeJSONObject(resp.Body)
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "通用 OpenAI TTS 失败")
		return
	}
	// 正常 mp3 远大于 200 字节；比这还小说明上游给了空壳。
	if len(resp.Body) < 200 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "通用 OpenAI TTS 返回了空音频")
		return
	}
	writeProviderAudio(w, resp.Body, "mp3")
}

func (h *Handler) handleMinimaxTTS(w http.ResponseWriter, r *http.Request, req ttsRequest) {
	voiceID := strings.TrimSpace(req.Voice)
	if voiceID == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingConfig, "请先填写 MiniMax 的克隆音色 ID")
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "speech-2.8-hd"
	}
	speed := 1.0
	if req.Speed != nil {
		speed = *req.Speed
	}
	volume := 1.0
	if req.Volume != nil {
		volume = *req.Volume
	}
	body := mustJSONBytes(map[string]any{
		"model":          model,
		"text":           req.Text,
		"stream":         false,
		"language_boost": "auto",
		"voice_setting": map[string]any{
			"voice_id": voiceID, "speed": speed, "vol": volume, "pitch": 0,
		},
		"audio_setting": map[string]any{
			"sample_rate": 24000, "bitrate": 128000, "format": "mp3", "channel": 1,
		},
	})
	headers := map[string]string{"Authorization": "Bearer " + req.Key, "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, minimaxTTSEndpoint, headers, body, ttsProxyTimeout, "TTS")
	if written {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "MiniMax 语音生成失败")
		return
	}
	if code, ok := nestedValue(payload, "base_resp", "status_code").(float64); ok && code != 0 {
		message := strings.TrimSpace(anyText(nestedValue(payload, "base_resp", "status_msg")))
		if message == "" {
			message = "MiniMax 语音生成失败"
		}
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, "", message)
		return
	}
	audioHex := strings.TrimSpace(anyText(nestedValue(payload, "data", "audio")))
	if audioHex == "" || len(audioHex)%2 != 0 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "MiniMax TTS 返回了空音频")
		return
	}
	raw, err := hex.DecodeString(audioHex)
	if err != nil || len(raw) == 0 {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "MiniMax TTS 返回的音频不是合法十六进制")
		return
	}
	writeProviderAudio(w, raw, "mp3")
}

func (h *Handler) handleDashscopeTTS(w http.ResponseWriter, r *http.Request, req ttsRequest) {
	voiceID := strings.TrimSpace(req.Voice)
	if voiceID == "" {
		writeProviderFailure(w, http.StatusBadRequest, 0, codeMissingConfig, "请先填写千问 TTS 的音色")
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "qwen3-tts-flash"
	}
	languageType := "Auto"
	switch req.Lang {
	case "chinese":
		languageType = "Chinese"
	case "japanese":
		languageType = "Japanese"
	case "english":
		languageType = "English"
	}
	body := mustJSONBytes(map[string]any{
		"model": model,
		"input": map[string]any{"text": req.Text, "voice": voiceID, "language_type": languageType},
	})
	headers := map[string]string{"Authorization": "Bearer " + req.Key, "Content-Type": "application/json"}
	resp, written := h.fetchProvider(w, r, http.MethodPost, dashscopeTTSEndpoint, headers, body, ttsProxyTimeout, "TTS")
	if written {
		return
	}
	payload, _ := decodeJSONObject(resp.Body)
	if !isSuccessStatus(resp.Status) {
		writeUpstreamFailure(w, resp.Status, payload, resp.Body, "阿里千问语音生成失败")
		return
	}
	audioURL := strings.TrimSpace(anyText(nestedValue(payload, "output", "audio", "url")))
	if audioURL == "" {
		writeProviderFailure(w, http.StatusBadGateway, resp.Status, codeUpstreamEmptyResult, "阿里千问语音返回了空音频地址")
		return
	}
	// 音频地址来自上游响应，仍要过同一套目标校验（公网来源不能借它打内网）。
	audioResp, audioWritten := h.fetchProvider(w, r, http.MethodGet, audioURL, nil, nil, ttsProxyTimeout, "TTS")
	if audioWritten {
		return
	}
	if !isSuccessStatus(audioResp.Status) {
		payload, _ := decodeJSONObject(audioResp.Body)
		writeUpstreamFailure(w, audioResp.Status, payload, audioResp.Body, "阿里千问音频下载失败")
		return
	}
	if len(audioResp.Body) == 0 {
		writeProviderFailure(w, http.StatusBadGateway, audioResp.Status, codeUpstreamEmptyResult, "阿里千问音频文件为空")
		return
	}
	format := "wav"
	if strings.Contains(strings.ToLower(audioResp.Header.Get("Content-Type")), "mp3") ||
		strings.Contains(strings.ToLower(audioResp.Header.Get("Content-Type")), "mpeg") {
		format = "mp3"
	}
	writeProviderAudio(w, audioResp.Body, format)
}

func isSuccessStatus(status int) bool {
	return status >= 200 && status < 300
}

// writeUpstreamFailure 把上游的非 2xx 统一回成 JSON 失败包：状态码原样带出，
// 前端据此走既有的 Key 失效 / 限流等分类，文案优先取上游自己的错误信息。
func writeUpstreamFailure(w http.ResponseWriter, status int, payload map[string]any, rawBody []byte, fallback string) {
	message := providerErrorMessage(payload)
	if message == "" {
		if text := strings.TrimSpace(string(rawBody)); text != "" && !json.Valid(rawBody) {
			message = clipRunes(text, searchErrorTextMax)
		}
	}
	if message == "" {
		message = fallback + "（HTTP " + strconv.Itoa(status) + "）"
	}
	writeProviderJSON(w, http.StatusOK, map[string]any{
		"ok": false, "status": status, "message": message,
	})
}

// stripChatFunctionSuffix 与前端同一条规则：去掉尾斜杠与整条端点后缀，
// 用户把 …/v1/chat/completions 整段粘进来时也不会拼成双份。
func stripChatFunctionSuffix(baseURL string) string {
	text := strings.TrimSpace(baseURL)
	text = strings.TrimRight(text, "/")
	return chatFunctionSuffixRe.ReplaceAllString(text, "")
}
