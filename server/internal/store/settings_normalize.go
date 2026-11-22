package store

// 本文件把设置包的纯归一搬到加载侧：页面每次启动都要在浏览器重跑一遍的白名单 /
// 默认值 / 派生量，这里在服务端落盘一次，任何客户端读到的都是同一份形状。
// 四个带门控的结构性迁移（旧单模型 → chatProviders 等）仍留在页面侧，门控键由页面维护；
// 这里只做幂等变换，重复执行结果不变。前端 loadSettings 保留同一套逻辑作为第二道防线
// （服务未就绪时页面先读 Store 缓存），两侧必须保持同口径。

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	settingsDefaultAPIProvider    = "byok"
	settingsDefaultAPIFormat      = "openai-compatible"
	settingsDefaultBaseURL        = "https://api.deepseek.com/v1"
	settingsDefaultModel          = "deepseek-chat"
	settingsDefaultSearchProvider = "tavily"
)

// chatAPIFormats 与前端 CHAT_API_FORMATS 的默认地址 / 模型保持一致：改前端必须同步改这里。
var chatAPIFormats = map[string]struct{ baseURL, model string }{
	"openai-compatible": {settingsDefaultBaseURL, settingsDefaultModel},
	"openai-responses":  {"https://api.openai.com/v1", "gpt-4.1-mini"},
	"anthropic":         {"https://api.anthropic.com", "claude-sonnet-4-20250514"},
}

var legacyAPIFormatAliases = map[string]string{
	"openai":    "openai-compatible",
	"dashscope": "openai-compatible",
	"ollama":    "openai-compatible",
	"gemini":    "openai-compatible",
}

var legacyBaseURLRewrite = map[string]string{
	"https://generativelanguage.googleapis.com/v1beta": "https://generativelanguage.googleapis.com/v1beta/openai",
	"http://127.0.0.1:11434":                           "http://127.0.0.1:11434/v1",
}

var searchProviderIDs = map[string]struct{}{"tavily": {}, "custom": {}}

// 地址里带 OpenAI 风格的兼容段却存成 anthropic：早期自动识别抢判留下的矛盾，
// 只纠正这一种；用户手选的其它组合可能有正当理由，一律不动。
var anthropicContradictionRe = regexp.MustCompile(`compatible-mode|/chat/completions|/responses|v1beta/openai|openrouter`)

// NormalizeSettingsJSON 对设置包跑纯归一，返回归一后的 JSON 与是否发生变化。
// 解析失败时原样返回（坏 JSON 交给页面报错，不在服务端吞掉）。
func NormalizeSettingsJSON(raw string) (string, bool) {
	var settings map[string]any
	if json.Unmarshal([]byte(raw), &settings) != nil || settings == nil {
		return raw, false
	}
	before, errBefore := marshalCompact(settings)
	normalizeSettingsMap(settings)
	after, errAfter := marshalCompact(settings)
	if errBefore != nil || errAfter != nil {
		return raw, false
	}
	if string(before) == string(after) {
		return raw, false
	}
	return string(after), true
}

// NormalizeSettingsInStore 读 store.json 里的设置包，归一后落盘（有变化才写）。
// 顺带守住密钥边界：归一可能从老单键 tavilyApiKey 产出 searchApiKey_tavily，
// 这类字段立刻转进密钥表并从设置包删除，不把明文 Key 写回 elaina_open_settings。
func (s *Store) NormalizeSettingsInStore() (bool, error) {
	legacy, ok := s.readStoreFile()
	if !ok {
		return false, nil
	}
	raw := legacy[SettingsKey]
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	normalized, changed := NormalizeSettingsJSON(raw)
	if !changed {
		return false, nil
	}
	var settings map[string]any
	if json.Unmarshal([]byte(normalized), &settings) != nil || settings == nil {
		return false, fmt.Errorf("归一后的设置包不是合法 JSON")
	}
	secrets := map[string]string{}
	if rawSecrets := strings.TrimSpace(legacy[SecretsKey]); rawSecrets != "" {
		// 密钥表坏了当空表：设置包里若还有完整副本，这次转存正好用来恢复。
		if json.Unmarshal([]byte(rawSecrets), &secrets) != nil || secrets == nil {
			secrets = map[string]string{}
		}
	}
	secretsChanged := false
	for _, name := range legacySecretNames {
		text := secretTextOf(settings[name])
		if text == "" {
			continue
		}
		if strings.TrimSpace(secrets[name]) == "" {
			secrets[name] = text
			secretsChanged = true
		}
		delete(settings, name)
	}
	// 必须保留整份键表：此时分类键（会话/卡片/记忆）可能还没被 MigrateIfNeeded 搬走，
	// 过滤掉它们等于在迁移前把源数据删了。只替换设置包与密钥表两项。
	if secretsChanged {
		blob, err := marshalCompact(secrets)
		if err != nil {
			return false, err
		}
		legacy[SecretsKey] = string(blob)
	}
	blob, err := marshalCompact(settings)
	if err != nil {
		return false, err
	}
	legacy[SettingsKey] = string(blob)
	if err := s.writeJSONAtomic(s.storeFile, legacy); err != nil {
		return false, err
	}
	s.Invalidate()
	s.logf("info", "[store] 设置包已按当前契约归一")
	return true, nil
}

func normalizeSettingsMap(s map[string]any) {
	// 只支持 BYOK 一种形态，apiProvider 是恒定值。
	s["apiProvider"] = settingsDefaultAPIProvider
	// 格式别名归一必须排在合法性校验之前：老 id 直接重置会让用户丢掉自定义地址。
	if alias, ok := legacyAPIFormatAliases[jsText(s["apiFormat"])]; ok {
		s["apiFormat"] = alias
		if rewritten, ok := legacyBaseURLRewrite[jsText(s["baseUrl"])]; ok {
			s["baseUrl"] = rewritten
		}
	}
	delete(s, "providerMode")
	delete(s, "optTopK")
	delete(s, "thinkingPrefill")
	delete(s, "thinkingPrefillText")
	format := jsText(s["apiFormat"])
	preset, ok := chatAPIFormats[format]
	if !ok {
		format = settingsDefaultAPIFormat
		preset = chatAPIFormats[format]
		s["apiFormat"] = format
	}
	// baseUrl 只由用户输入决定，只在为空时补默认值，不跟随格式变化。
	if jsTrimString(s["baseUrl"]) == "" {
		s["baseUrl"] = preset.baseURL
	}
	if jsTrimString(s["model"]) == "" {
		s["model"] = preset.model
	}
	asr := jsText(s["asrProvider"])
	if asr != "aliyun" && asr != "mimo" {
		s["asrProvider"] = ""
	}
	// thinkingMode 是派生布尔量：off ⇒ false，其余 ⇒ true；未知档位收敛到 high。
	effort := strings.ToLower(jsTrimString(s["thinkingEffort"]))
	if !jsTruthy(s["thinkingMode"]) || effort == "off" {
		s["thinkingMode"] = false
		s["thinkingEffort"] = "off"
	} else if effort == "low" || effort == "high" || effort == "max" {
		s["thinkingMode"] = true
		s["thinkingEffort"] = effort
	} else {
		s["thinkingMode"] = true
		s["thinkingEffort"] = "high"
	}
	// agentPermission / agentApproval 合成 agentAccess；合成后删除旧字段，避免两个权威。
	legacyPermission, hasPermission := s["agentPermission"]
	_, hasApproval := s["agentApproval"]
	access := jsText(s["agentAccess"])
	if access != "off" && access != "strict" && access != "auto" && access != "full" {
		if (hasPermission || hasApproval) && jsText(legacyPermission) == "computer" {
			s["agentAccess"] = "full"
		} else {
			s["agentAccess"] = "strict"
		}
	}
	delete(s, "agentPermission")
	delete(s, "agentApproval")
	if _, exists := s["settingsVersion"]; !exists {
		s["settingsVersion"] = 2
	}
	if _, isBool := s["agentPhoneEnabled"].(bool); !isBool {
		s["agentPhoneEnabled"] = true
	}
	// 对话提供商协议纠正：只改「地址明显是 OpenAI 风格、却存成 anthropic」的条目。
	if list, ok := s["chatProviders"].([]any); ok {
		for _, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if jsText(entry["apiFormat"]) != "anthropic" {
				continue
			}
			if anthropicContradictionRe.MatchString(strings.ToLower(jsText(entry["baseUrl"]))) {
				entry["apiFormat"] = "openai-compatible"
			}
		}
	}
	s["mcpServers"] = normalizeMCPServers(s["mcpServers"])
	hasVisionTarget := (jsText(s["visionProviderId"]) != "" || jsTrimString(s["visionBaseUrl"]) != "") &&
		jsTrimString(s["visionModel"]) != ""
	if _, isBool := s["visionEnabled"].(bool); !isBool {
		s["visionEnabled"] = hasVisionTarget
	}
	if !jsIsTrue(s["agentBrowserEnabled"]) {
		s["agentBrowserEnabled"] = false
	}
	if !jsIsTrue(s["tavilySearchEnabled"]) {
		s["tavilySearchEnabled"] = false
	}
	if jsText(s["tavilySearchDepth"]) != "advanced" {
		s["tavilySearchDepth"] = "basic"
	}
	// 判据是「表里有这家」：服务商被移除后选择会悬空，执行器取不到 def 会抛。
	if _, ok := searchProviderIDs[jsText(s["searchProvider"])]; !ok {
		s["searchProvider"] = settingsDefaultSearchProvider
	}
	auth := jsText(s["searchCustomAuth"])
	if auth != "bearer" && auth != "raw" && auth != "x-api-key" && auth != "none" {
		s["searchCustomAuth"] = "bearer"
	}
	for _, key := range []string{"searchCustomEndpoint", "searchCustomAuthHeader", "searchCustomBody", "searchCustomResultsPath"} {
		if _, isString := s[key].(string); !isString {
			s[key] = ""
		}
	}
	// 已移除服务商的残留 Key 一并清掉（设置包不该住 Key，这里只防残留值被继续同步）。
	for key := range s {
		if !strings.HasPrefix(key, "searchApiKey_") {
			continue
		}
		if _, ok := searchProviderIDs[strings.TrimPrefix(key, "searchApiKey_")]; !ok {
			s[key] = ""
		}
	}
	if n, ok := parseJSInt(s["tavilyMaxResults"]); ok {
		s["tavilyMaxResults"] = maxInt(1, minInt(100, n))
	} else {
		s["tavilyMaxResults"] = 5
	}
	// 单键 tavilyApiKey 挪进 searchApiKey_tavily，免得用户重填；字段本身随后删除。
	if legacyKey := jsTrimString(s["tavilyApiKey"]); legacyKey != "" && jsTrimString(s["searchApiKey_tavily"]) == "" {
		s["searchApiKey_tavily"] = legacyKey
	}
	delete(s, "tavilyApiKey")
	backend := jsText(s["agentBackend"])
	if backend != "" && backend != "accessibility" && backend != "shizuku" && backend != "root" && backend != "module" {
		s["agentBackend"] = ""
	}
	tts := jsText(s["ttsProvider"])
	if tts != "mimo" && tts != "openai-tts" && tts != "minimax" && tts != "dashscope" {
		s["ttsProvider"] = "mimo"
	}
	// 四类动态提供商列表逐项归一：坏一项不能丢整张表；只保证形态，语义回落在读取侧。
	for _, key := range []string{"ttsProviders", "asrProviders", "embeddingProviders", "rerankProviders"} {
		s[key] = normalizeProviderList(s[key])
	}
}

func normalizeMCPServers(raw any) []any {
	list, _ := raw.([]any)
	out := make([]any, 0, len(list))
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		index := len(out) + 1
		idSource := entry["id"]
		if !jsTruthy(idSource) {
			idSource = "mcp" + strconv.Itoa(index)
		}
		nameSource := entry["name"]
		if !jsTruthy(nameSource) {
			nameSource = entry["id"]
		}
		if !jsTruthy(nameSource) {
			nameSource = "MCP 服务器 " + strconv.Itoa(index)
		}
		args := []any{}
		if rawArgs, ok := entry["args"].([]any); ok {
			args = make([]any, 0, len(rawArgs))
			for _, arg := range rawArgs {
				args = append(args, jsString(arg))
			}
		}
		env := map[string]any{}
		if rawEnv, ok := entry["env"].(map[string]any); ok {
			env = rawEnv
		}
		headers := map[string]any{}
		if rawHeaders, ok := entry["headers"].(map[string]any); ok {
			for k, v := range rawHeaders {
				headers[k] = jsString(v)
			}
		}
		url := jsTrimString(entry["url"])
		command := jsTrimString(entry["command"])
		normalized := map[string]any{
			"id":      truncateUTF16(strings.TrimSpace(jsString(idSource)), 64),
			"name":    truncateUTF16(strings.TrimSpace(jsString(nameSource)), 80),
			"url":     url,
			"command": command,
			"args":    args,
			"env":     env,
			"cwd":     jsTrimString(entry["cwd"]),
			"headers": headers,
			"enabled": jsIsTrue(entry["enabled"]),
		}
		// 无地址也无命令的条目不静默删除，只标 disabled（用户可能只是还没填完）。
		if url == "" && command == "" {
			normalized["enabled"] = false
		}
		out = append(out, normalized)
	}
	return out
}

func normalizeProviderList(raw any) []any {
	list, _ := raw.([]any)
	out := make([]any, 0, len(list))
	for _, item := range list {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for _, field := range []string{"id", "name", "apiFormat", "baseUrl", "model"} {
			entry[field] = strings.TrimSpace(jsText(entry[field]))
		}
		if entry["id"] == "" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// jsString 复刻 JS 的 String(x)：JSON 里能出现的类型分别按字面量转换。
func jsString(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return ""
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		blob, err := marshalCompact(value)
		if err != nil {
			return ""
		}
		return string(blob)
	}
}

// jsText 复刻 JS 的 String(x || ”)：假值（null / false / 0 / 空串）当空串。
func jsText(v any) string {
	if !jsTruthy(v) {
		return ""
	}
	return jsString(v)
}

func jsTrimString(v any) string {
	return strings.TrimSpace(jsText(v))
}

func jsTruthy(v any) bool {
	switch value := v.(type) {
	case nil:
		return false
	case bool:
		return value
	case float64:
		return value != 0 && !math.IsNaN(value)
	case string:
		return value != ""
	default:
		return true
	}
}

// jsIsTrue 对应前端一律用 `=== true` 判断的布尔开关：只有真布尔 true 才算开。
func jsIsTrue(v any) bool {
	value, ok := v.(bool)
	return ok && value
}

// parseJSInt 复刻 parseInt(x, 10)：数字截断取整，字符串取前导整数部分，其余算非法。
func parseJSInt(v any) (int, bool) {
	switch value := v.(type) {
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, false
		}
		return int(math.Trunc(value)), true
	case string:
		text := strings.TrimLeft(value, " \t\n\r\v\f")
		index := 0
		sign := 1
		if index < len(text) && (text[index] == '+' || text[index] == '-') {
			if text[index] == '-' {
				sign = -1
			}
			index++
		}
		start := index
		for index < len(text) && text[index] >= '0' && text[index] <= '9' {
			index++
		}
		if index == start {
			return 0, false
		}
		n, err := strconv.Atoi(text[start:index])
		if err != nil {
			return 0, false
		}
		return sign * n, true
	default:
		return 0, false
	}
}

// truncateUTF16 按 JS slice(0, max) 的语义截断：按 UTF-16 码元计数，
// 否则含 emoji 的名字在两侧截出不同结果。
func truncateUTF16(text string, max int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= max {
		return text
	}
	return string(utf16.Decode(units[:max]))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
