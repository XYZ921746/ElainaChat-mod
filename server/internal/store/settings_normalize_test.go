package store

import (
	"encoding/json"
	"testing"
)

func normalizeForTest(t *testing.T, raw string) map[string]any {
	t.Helper()
	out, changed := NormalizeSettingsJSON(raw)
	if !changed {
		t.Fatalf("期望设置包发生变化：%s", raw)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("归一结果不是合法 JSON：%v\n%s", err, out)
	}
	return parsed
}

func TestNormalizeSettingsAliasesAndDefaults(t *testing.T) {
	// 老格式 id 必须先归一，再走合法性校验；否则用户地址会被重置成默认。
	got := normalizeForTest(t, `{"apiFormat":"ollama","baseUrl":"http://127.0.0.1:11434"}`)
	if got["apiFormat"] != "openai-compatible" {
		t.Fatalf("老格式 id 未归一：%v", got["apiFormat"])
	}
	if got["baseUrl"] != "http://127.0.0.1:11434/v1" {
		t.Fatalf("Ollama 原生地址未改写：%v", got["baseUrl"])
	}
	// 非法格式重置后，空地址/模型补默认值。
	got = normalizeForTest(t, `{"apiFormat":"garbage","baseUrl":"  ","model":""}`)
	if got["apiFormat"] != "openai-compatible" || got["baseUrl"] != settingsDefaultBaseURL || got["model"] != settingsDefaultModel {
		t.Fatalf("非法格式未回落默认：%v %v %v", got["apiFormat"], got["baseUrl"], got["model"])
	}
	// 已填的地址不跟随格式变化。
	got = normalizeForTest(t, `{"apiFormat":"anthropic","baseUrl":"https://my.gateway/v1","model":"claude-x"}`)
	if got["baseUrl"] != "https://my.gateway/v1" || got["model"] != "claude-x" {
		t.Fatalf("用户地址被改写：%v %v", got["baseUrl"], got["model"])
	}
	if got["apiProvider"] != "byok" {
		t.Fatalf("apiProvider 未固定为 byok：%v", got["apiProvider"])
	}
}

func TestNormalizeSettingsThinkingAndAccess(t *testing.T) {
	got := normalizeForTest(t, `{"thinkingMode":true,"thinkingEffort":"medium"}`)
	if got["thinkingMode"] != true || got["thinkingEffort"] != "high" {
		t.Fatalf("未知档位应收敛到 high：%v %v", got["thinkingMode"], got["thinkingEffort"])
	}
	got = normalizeForTest(t, `{"thinkingMode":false,"thinkingEffort":"max"}`)
	if got["thinkingMode"] != false || got["thinkingEffort"] != "off" {
		t.Fatalf("关闭态应派生 off：%v %v", got["thinkingMode"], got["thinkingEffort"])
	}
	got = normalizeForTest(t, `{"agentPermission":"computer"}`)
	if got["agentAccess"] != "full" {
		t.Fatalf("computer 权限应合成 full：%v", got["agentAccess"])
	}
	if _, exists := got["agentPermission"]; exists {
		t.Fatal("合成后旧权限字段应删除")
	}
	got = normalizeForTest(t, `{"agentApproval":"ask"}`)
	if got["agentAccess"] != "strict" {
		t.Fatalf("非 computer 旧权限应合成 strict：%v", got["agentAccess"])
	}
	// 合法档位不被旧字段覆盖。
	got = normalizeForTest(t, `{"agentAccess":"auto","agentPermission":"computer"}`)
	if got["agentAccess"] != "auto" {
		t.Fatalf("合法档位不应被旧字段覆盖：%v", got["agentAccess"])
	}
}

func TestNormalizeSettingsChatProviders(t *testing.T) {
	got := normalizeForTest(t, `{"chatProviders":[
		{"id":"p1","apiFormat":"anthropic","baseUrl":"https://x.compatible-mode/v1"},
		{"id":"p2","apiFormat":"anthropic","baseUrl":"https://api.anthropic.com"},
		{"id":"p3","apiFormat":"openai-compatible","baseUrl":"https://y/v1/responses"}
	]}`)
	list := got["chatProviders"].([]any)
	// 只纠正「地址明显是 OpenAI 风格却存成 anthropic」的那一条。
	if list[0].(map[string]any)["apiFormat"] != "openai-compatible" {
		t.Fatal("矛盾条目未纠正")
	}
	if list[1].(map[string]any)["apiFormat"] != "anthropic" {
		t.Fatal("正常 anthropic 条目被误改")
	}
	if list[2].(map[string]any)["apiFormat"] != "openai-compatible" {
		t.Fatal("非 anthropic 条目被改动")
	}
}

func TestNormalizeSettingsMCPServers(t *testing.T) {
	got := normalizeForTest(t, `{"mcpServers":[
		{"command":"npx","args":["-y","pkg",1],"env":{"K":"V"},"enabled":true},
		{"url":"  https://mcp.example/sse  ","headers":{"Authorization":5},"enabled":"true"},
		{"name":"空条目"},
		"bad"
	]}`)
	list := got["mcpServers"].([]any)
	if len(list) != 3 {
		t.Fatalf("坏条目未过滤：%d 条", len(list))
	}
	first := list[0].(map[string]any)
	if first["id"] != "mcp1" || first["enabled"] != true {
		t.Fatalf("缺 id 未按位置补：%v %v", first["id"], first["enabled"])
	}
	if first["args"].([]any)[2] != "1" {
		t.Fatalf("args 未转字符串：%v", first["args"])
	}
	second := list[1].(map[string]any)
	if second["url"] != "https://mcp.example/sse" {
		t.Fatalf("url 未 trim：%v", second["url"])
	}
	if second["enabled"] != false {
		t.Fatal("enabled 只认布尔 true")
	}
	if second["headers"].(map[string]any)["Authorization"] != "5" {
		t.Fatalf("header 值未转字符串：%v", second["headers"])
	}
	third := list[2].(map[string]any)
	if third["enabled"] != false {
		t.Fatal("无地址无命令的条目应标 disabled")
	}
	// 非数组一律收敛成空数组（页面按数组遍历）。
	got = normalizeForTest(t, `{"mcpServers":"oops"}`)
	if list, ok := got["mcpServers"].([]any); !ok || len(list) != 0 {
		t.Fatalf("非数组未收敛成空数组：%v", got["mcpServers"])
	}
}

func TestNormalizeSettingsSearch(t *testing.T) {
	got := normalizeForTest(t, `{
		"searchProvider":"removed-vendor",
		"searchCustomAuth":"digest",
		"searchCustomEndpoint":123,
		"searchApiKey_removed":"sk-stale",
		"searchApiKey_tavily":"tvly-live",
		"tavilyMaxResults":"250",
		"tavilySearchDepth":"deep",
		"tavilySearchEnabled":"true",
		"tavilyApiKey":"tvly-legacy"
	}`)
	if got["searchProvider"] != "tavily" {
		t.Fatalf("悬空服务商未回落：%v", got["searchProvider"])
	}
	if got["searchCustomAuth"] != "bearer" {
		t.Fatalf("鉴权档位未回落：%v", got["searchCustomAuth"])
	}
	if got["searchCustomEndpoint"] != "" {
		t.Fatalf("非字符串文本项未清空：%v", got["searchCustomEndpoint"])
	}
	if got["searchApiKey_removed"] != "" {
		t.Fatalf("已移除服务商的残留 Key 未清：%v", got["searchApiKey_removed"])
	}
	if got["searchApiKey_tavily"] != "tvly-live" {
		t.Fatalf("有效服务商的 Key 被误清：%v", got["searchApiKey_tavily"])
	}
	if got["tavilyMaxResults"] != float64(100) {
		t.Fatalf("条数未收敛到上限：%v", got["tavilyMaxResults"])
	}
	if got["tavilySearchDepth"] != "basic" || got["tavilySearchEnabled"] != false {
		t.Fatalf("搜索开关未收敛：%v %v", got["tavilySearchDepth"], got["tavilySearchEnabled"])
	}
	if _, exists := got["tavilyApiKey"]; exists {
		t.Fatal("老单键应在迁移后删除")
	}
	// 老单键只在目标为空时填空。
	got = normalizeForTest(t, `{"tavilyApiKey":"tvly-legacy","searchApiKey_tavily":""}`)
	if got["searchApiKey_tavily"] != "tvly-legacy" {
		t.Fatalf("老单键未迁进新键：%v", got["searchApiKey_tavily"])
	}
	// parseInt 语义：非法值回 5。
	got = normalizeForTest(t, `{"tavilyMaxResults":"abc"}`)
	if got["tavilyMaxResults"] != float64(5) {
		t.Fatalf("非法条数未回默认：%v", got["tavilyMaxResults"])
	}
}

func TestNormalizeSettingsProviderListsAndSwitches(t *testing.T) {
	got := normalizeForTest(t, `{
		"agentBackend":"sui",
		"ttsProvider":"openai",
		"ttsProviders":[{"id":" prov_tts_1 ","name":"  配音  ","apiFormat":"mimo","baseUrl":" https://a/v1 ","model":"m","extra":1},{"name":"无 id"}],
		"asrProviders":"oops",
		"embeddingProviders":[null,{"id":"e1"}],
		"visionProviderId":"prov_1",
		"visionModel":" gpt-4o ",
		"agentBrowserEnabled":1,
		"agentPhoneEnabled":"yes"
	}`)
	if got["agentBackend"] != "" {
		t.Fatalf("未知后端未清空：%v", got["agentBackend"])
	}
	if got["ttsProvider"] != "mimo" {
		t.Fatalf("未知 TTS 协议未回落：%v", got["ttsProvider"])
	}
	tts := got["ttsProviders"].([]any)
	if len(tts) != 1 {
		t.Fatalf("坏条目未过滤：%d 条", len(tts))
	}
	entry := tts[0].(map[string]any)
	if entry["id"] != "prov_tts_1" || entry["name"] != "配音" || entry["baseUrl"] != "https://a/v1" {
		t.Fatalf("列表字段未 trim：%v", entry)
	}
	if entry["extra"] != float64(1) {
		t.Fatal("列表条目的未知字段应保留")
	}
	if list, ok := got["asrProviders"].([]any); !ok || len(list) != 0 {
		t.Fatalf("非数组列表未收敛成空数组：%v", got["asrProviders"])
	}
	if got["visionEnabled"] != true {
		t.Fatalf("视觉目标齐备应派生开启：%v", got["visionEnabled"])
	}
	if got["agentBrowserEnabled"] != false {
		t.Fatal("非布尔 true 应关")
	}
	if got["agentPhoneEnabled"] != true {
		t.Fatal("非布尔应回默认 true")
	}
}

func TestNormalizeSettingsPreservesUnknownKeysAndIsIdempotent(t *testing.T) {
	got := normalizeForTest(t, `{"customKey":{"nested":[1,2,3]},"settingsVersion":3,"agentPhoneEnabled":false}`)
	if got["customKey"] == nil {
		t.Fatal("未知键被丢弃")
	}
	if got["settingsVersion"] != float64(3) || got["agentPhoneEnabled"] != false {
		t.Fatal("已合法字段被改写")
	}
	first, changed := NormalizeSettingsJSON(`{"customKey":{"nested":[1,2,3]},"settingsVersion":3,"agentPhoneEnabled":false}`)
	if !changed {
		t.Fatal("首轮应有变化（补默认值）")
	}
	second, changedAgain := NormalizeSettingsJSON(first)
	if changedAgain {
		t.Fatalf("归一必须幂等，第二轮仍有变化：%s", second)
	}
}

func TestNormalizeSettingsKeepsBrokenJSON(t *testing.T) {
	raw := `{"broken":`
	out, changed := NormalizeSettingsJSON(raw)
	if changed || out != raw {
		t.Fatal("坏 JSON 应原样返回，交给页面报错")
	}
}

func TestNormalizeSettingsInStoreMovesLegacyKeyAndKeepsUnknowns(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{
		SettingsKey: `{"tavilyApiKey":"tvly-legacy","customKey":"keep","apiFormat":"ollama"}`,
	})
	changed, err := s.NormalizeSettingsInStore()
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	out, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(out[SettingsKey]), &settings); err != nil {
		t.Fatalf("设置包不是合法 JSON：%v", err)
	}
	if settings["customKey"] != "keep" {
		t.Fatal("未知键被丢弃")
	}
	if _, exists := settings["tavilyApiKey"]; exists {
		t.Fatal("老单键应已删除")
	}
	if _, exists := settings["searchApiKey_tavily"]; exists {
		t.Fatal("Key 不应留在设置包里")
	}
	var secrets map[string]string
	if err := json.Unmarshal([]byte(out[SecretsKey]), &secrets); err != nil {
		t.Fatalf("密钥表不是合法 JSON：%v", err)
	}
	if secrets["searchApiKey_tavily"] != "tvly-legacy" {
		t.Fatalf("老单键未转进密钥表：%v", secrets["searchApiKey_tavily"])
	}
	// 再跑一次不应再写盘。
	changed, err = s.NormalizeSettingsInStore()
	if err != nil || changed {
		t.Fatalf("归一未收敛：changed=%v err=%v", changed, err)
	}
}
