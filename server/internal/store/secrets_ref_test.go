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

func TestSetSecretRefsMergesAndDeletes(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{SecretsKey: `{"chatProviderKeys":"{\"prov_1\":\"sk-1\",\"prov_2\":\"sk-2\"}","searchApiKey_tavily":"tvly"}`})

	if err := s.SetSecretRefs(map[string]string{
		"provider:prov_1":             "sk-new",
		"provider:prov_3":             "sk-3",
		"setting:searchApiKey_tavily": "",
	}); err != nil {
		t.Fatalf("增量写入失败：%v", err)
	}
	// 未被提及的 prov_2 必须保留；搜索 Key 的空值表示删除。
	if got := s.SecretForRef("provider:prov_1"); got != "sk-new" {
		t.Fatalf("已存在 provider 应被覆盖：%q", got)
	}
	if got := s.SecretForRef("provider:prov_2"); got != "sk-2" {
		t.Fatalf("未提及的 provider 不能被连带删掉：%q", got)
	}
	if got := s.SecretForRef("provider:prov_3"); got != "sk-3" {
		t.Fatalf("新 provider 应写入：%q", got)
	}
	if got := s.SecretForRef("setting:searchApiKey_tavily"); got != "" {
		t.Fatalf("空值应删除 setting Key：%q", got)
	}
	// 落盘后重开仍可读：桌面端的持久化不能只停在缓存里。
	reopened := New(dir, nil)
	if got := reopened.SecretForRef("provider:prov_3"); got != "sk-3" {
		t.Fatalf("重开后新 Key 应仍在磁盘：%q", got)
	}
}

func TestSecretStatusFiltersByOverlay(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{
		SecretsKey: `{"chatProviderKeys":"{\"prov_1\":\"sk-1\",\"prov_2\":\"\"}","searchApiKey_tavily":"tvly"}`,
	})
	status := s.SecretStatus(nil)
	if !status["provider:prov_1"] || !status["setting:searchApiKey_tavily"] {
		t.Fatalf("磁盘里有值的 Key 应为已配置：%v", status)
	}
	if status["provider:prov_2"] {
		t.Fatalf("空值不算已配置：%v", status)
	}

	overlay := NewSecretOverlay()
	overlay.Set("provider:prov_9", "keystore-only")
	overlay.Tombstone("setting:searchApiKey_tavily")
	status = s.SecretStatus(overlay)
	if !status["provider:prov_9"] {
		t.Fatalf("覆盖层里的 Keystore Key 应算已配置：%v", status)
	}
	if status["setting:searchApiKey_tavily"] {
		t.Fatalf("显式清空的墓碑应盖过磁盘值：%v", status)
	}
	if !status["provider:prov_1"] {
		t.Fatalf("覆盖层没提的磁盘 Key 应保持已配置：%v", status)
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
