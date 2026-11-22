package store

import (
	"encoding/json"
	"testing"
)

func TestSecretForRef(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	secrets := map[string]string{
		"chatProviderKeys":    `{"prov_1":"sk-provider","prov_2":""}`,
		"searchApiKey_tavily": "tvly-key",
	}
	blob, _ := json.Marshal(secrets)
	writeStoreFile(t, s, map[string]string{SecretsKey: string(blob)})

	cases := map[string]string{
		"provider:prov_1":             "sk-provider",
		"provider:prov_2":             "",
		"provider:missing":            "",
		"provider:":                   "",
		"setting:searchApiKey_tavily": "tvly-key",
		"setting:searchApiKey_custom": "",
		"":                            "",
		"unknown:ref":                 "",
	}
	for ref, want := range cases {
		if got := s.SecretForRef(ref); got != want {
			t.Fatalf("%q => %q，期望 %q", ref, got, want)
		}
	}
}

func TestSecretForRefBrokenSecrets(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{SecretsKey: `{"chatProviderKeys":"not-json"}`})
	if got := s.SecretForRef("provider:p"); got != "" {
		t.Fatalf("坏 chatProviderKeys 应返回空，得到 %q", got)
	}
}

func TestSecretForRefLegacyObjectShape(t *testing.T) {
	// 更早版本把 chatProviderKeys 直接存成对象（不是 JSON 串）：解析必须两种都认。
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{
		SecretsKey: `{"chatProviderKeys":{"prov_legacy":"sk-legacy"},"searchApiKey_tavily":"tvly"}`,
	})
	if got := s.SecretForRef("provider:prov_legacy"); got != "sk-legacy" {
		t.Fatalf("对象形态未兼容：%q", got)
	}
	if got := s.SecretForRef("setting:searchApiKey_tavily"); got != "tvly" {
		t.Fatalf("平铺键未取到：%q", got)
	}
}

func TestClearSecretRefsRemovesFromDisk(t *testing.T) {
	// 显式清空必须落到磁盘：overlay 只活在内存，磁盘不清的话重启后
	// resolver 回落旧值、APK 回填把刚删的 Key 写回 Keystore，删除等于没发生。
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{SecretsKey: `{"chatProviderKeys":"{\"prov_1\":\"sk-1\",\"prov_2\":\"sk-2\"}","searchApiKey_tavily":"tvly"}`})

	if err := s.ClearSecretRefs([]string{"provider:prov_1", "setting:searchApiKey_tavily"}); err != nil {
		t.Fatalf("清除失败：%v", err)
	}
	if got := s.SecretForRef("provider:prov_1"); got != "" {
		t.Fatalf("provider Key 应已从磁盘删除：%q", got)
	}
	if got := s.SecretForRef("setting:searchApiKey_tavily"); got != "" {
		t.Fatalf("setting Key 应已从磁盘删除：%q", got)
	}
	// 其余条目必须原样保留。
	if got := s.SecretForRef("provider:prov_2"); got != "sk-2" {
		t.Fatalf("未提及的 Key 不能被连带删掉：%q", got)
	}
	// 对象形态同样能删。
	writeStoreFile(t, s, map[string]string{SecretsKey: `{"chatProviderKeys":{"prov_legacy":"sk-legacy"}}`})
	if err := s.ClearSecretRefs([]string{"provider:prov_legacy"}); err != nil {
		t.Fatalf("对象形态清除失败：%v", err)
	}
	if got := s.SecretForRef("provider:prov_legacy"); got != "" {
		t.Fatalf("对象形态的 Key 应已删除：%q", got)
	}
	// 没有可清条目时不报错、不动表。
	if err := s.ClearSecretRefs([]string{"setting:not_there"}); err != nil {
		t.Fatalf("清不存在的条目不应报错：%v", err)
	}
	if err := s.ClearSecretRefs(nil); err != nil {
		t.Fatalf("空列表不应报错：%v", err)
	}
}
