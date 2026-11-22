package store

import (
	"testing"
)

func TestSecretOverlayReplaceAndGet(t *testing.T) {
	o := NewSecretOverlay()
	if o.Get("provider:p1") != "" {
		t.Fatal("空覆盖层应返回空串")
	}
	if n := o.Replace(map[string]string{"provider:p1": "k1", "setting:searchApiKey_tavily": " tvly "}); n != 2 {
		t.Fatalf("应写入 2 条，实际 %d", n)
	}
	if o.Get("provider:p1") != "k1" || o.Get("setting:searchApiKey_tavily") != "tvly" {
		t.Fatalf("取值不对：%q %q", o.Get("provider:p1"), o.Get("setting:searchApiKey_tavily"))
	}
	// Replace 是整体替换：旧条目必须消失（页面每次发全量，避免残留已删的 Key）。
	o.Replace(map[string]string{"provider:p2": "k2"})
	if o.Get("provider:p1") != "" || o.Count() != 1 {
		t.Fatalf("整体替换后旧条目应消失：count=%d", o.Count())
	}
}

func TestSecretOverlayIgnoresEmpty(t *testing.T) {
	o := NewSecretOverlay()
	o.Set("provider:p1", "k1")
	o.Set("provider:p1", "   ")
	if o.Get("provider:p1") != "" {
		t.Fatal("空值应清除该条")
	}
	o.Set("", "x")
	o.Set("provider:p2", "")
	if o.Count() != 0 {
		t.Fatalf("空 ref / 空值不应写入：%d", o.Count())
	}
}

func TestParseSecretRefs(t *testing.T) {
	refs := ParseSecretRefs(map[string]any{
		"chatProviderKeys":      `{"prov_1":"k1","prov_2":""}`,
		"searchApiKey_tavily":   "tvly",
		"searchApiKey_custom":   "",
		"unrelatedNonStringKey": 42,
	})
	if refs["provider:prov_1"] != "k1" {
		t.Fatalf("provider ref 不对：%v", refs)
	}
	// 空值保留为显式清空条目：页面发的是全量快照，空值是"用户删了它"，
	// 丢掉它就等于把删除吞掉 —— resolver 会从磁盘旧值里把已删的 Key 复活。
	value, ok := refs["provider:prov_2"]
	if !ok || value != "" {
		t.Fatalf("空 Key 应保留为显式清空条目：%v", refs)
	}
	if refs["setting:searchApiKey_tavily"] != "tvly" {
		t.Fatalf("setting ref 不对：%v", refs)
	}
	if value, ok := refs["setting:searchApiKey_custom"]; !ok || value != "" {
		t.Fatalf("空值 setting ref 应保留：%v", refs)
	}
	if _, ok := refs["setting:unrelatedNonStringKey"]; ok {
		t.Fatal("非字符串值不应生成 ref")
	}

	// 对象形态的 chatProviderKeys 也要认（更早的落盘形状）。
	refs = ParseSecretRefs(map[string]any{
		"chatProviderKeys": map[string]any{"prov_x": "kx"},
	})
	if refs["provider:prov_x"] != "kx" {
		t.Fatalf("对象形态未兼容：%v", refs)
	}
}

func TestSecretOverlayTombstoneBlocksDiskFallback(t *testing.T) {
	// 页面全量快照里显式报空的 ref 是墓碑：resolver 必须停在它身上，
	// 不能回落磁盘 —— 否则已删除的 Key 在进程重启前后都会从磁盘旧值复活。
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{
		SecretsKey: `{"chatProviderKeys":"{\"p1\":\"disk\"}","searchApiKey_tavily":"disk-tvly"}`,
	})
	overlay := NewSecretOverlay()
	overlay.Replace(map[string]string{"provider:p1": ""})
	if _, synced := overlay.Lookup("provider:p1"); !synced {
		t.Fatal("显式空值应记为已同步的墓碑")
	}
	if overlay.Count() != 0 {
		t.Fatalf("墓碑不应计入条目数：%d", overlay.Count())
	}
	resolve := s.SecretResolver(overlay)
	if got := resolve("provider:p1"); got != "" {
		t.Fatalf("墓碑应挡住磁盘回落：%q", got)
	}
	// 未提及的 ref 仍回落磁盘（页面快照之外的条目不受影响）。
	if got := resolve("setting:searchApiKey_tavily"); got != "disk-tvly" {
		t.Fatalf("快照之外的条目应回落磁盘：%q", got)
	}
}

func TestSecretResolverPrefersOverlay(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	writeStoreFile(t, s, map[string]string{
		SecretsKey: `{"chatProviderKeys":"{\"p1\":\"disk\"}","searchApiKey_tavily":"disk-tvly"}`,
	})
	overlay := NewSecretOverlay()
	resolve := s.SecretResolver(overlay)

	// 无覆盖：走磁盘。
	if got := resolve("provider:p1"); got != "disk" {
		t.Fatalf("应读磁盘：%q", got)
	}
	// 有覆盖：覆盖优先（APK 同步来的最新值）。
	overlay.Set("provider:p1", "keystore")
	if got := resolve("provider:p1"); got != "keystore" {
		t.Fatalf("覆盖层应优先：%q", got)
	}
	// 覆盖层没有的条目仍走磁盘。
	if got := resolve("setting:searchApiKey_tavily"); got != "disk-tvly" {
		t.Fatalf("未覆盖条目应回退磁盘：%q", got)
	}
	// 覆盖层为空串时（已删 Key）也要能清掉：Set 空值删除后回退磁盘。
	overlay.Set("provider:p1", "")
	if got := resolve("provider:p1"); got != "disk" {
		t.Fatalf("清空覆盖后应回退磁盘：%q", got)
	}
}
