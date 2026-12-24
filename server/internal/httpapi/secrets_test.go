package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"elainachat/server/internal/store"
)

func postJSON(t *testing.T, s *Server, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	return doRequest(s, http.MethodPost, path, raw)
}

func secretsPresent(t *testing.T, s *Server) map[string]bool {
	t.Helper()
	rec := doRequest(s, http.MethodGet, "/api/secrets/status", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/secrets/status 返回 %d：%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK      bool            `json:"ok"`
		Present map[string]bool `json:"present"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.OK {
		t.Fatalf("状态响应不合法：%s", rec.Body.String())
	}
	return body.Present
}

func TestSecretsStatusAndSetNeverReturnPlaintext(t *testing.T) {
	s, _ := newTestServer(t)

	set := postJSON(t, s, "/api/secrets/set", map[string]any{
		"secrets": map[string]any{
			"searchApiKey_tavily": "tvly-secret",
			"chatProviderKeys":    map[string]any{"prov_1": "sk-secret"},
		},
	})
	if set.Code != http.StatusOK {
		t.Fatalf("POST /api/secrets/set 返回 %d：%s", set.Code, set.Body.String())
	}
	var setBody struct {
		OK      bool            `json:"ok"`
		Present map[string]bool `json:"present"`
	}
	if err := json.Unmarshal(set.Body.Bytes(), &setBody); err != nil || !setBody.OK {
		t.Fatalf("set 响应不合法：%s", set.Body.String())
	}
	if !setBody.Present["provider:prov_1"] || !setBody.Present["setting:searchApiKey_tavily"] {
		t.Fatalf("set 后存在表应包含两家：%v", setBody.Present)
	}

	// 关键断言：状态接口只有布尔，没有值。
	statusRaw := doRequest(s, http.MethodGet, "/api/secrets/status", nil).Body.String()
	if strings.Contains(statusRaw, "sk-secret") || strings.Contains(statusRaw, "tvly-secret") {
		t.Fatalf("状态接口泄露了 Key 明文：%s", statusRaw)
	}

	// /api/store 不再下发密钥表。
	rec := doRequest(s, http.MethodGet, "/api/store", nil)
	var got struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("/api/store 响应不合法：%s", rec.Body.String())
	}
	if _, exists := got.Data[store.SecretsKey]; exists {
		t.Fatalf("/api/store 不应返回密钥表：%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-secret") || strings.Contains(rec.Body.String(), "tvly-secret") {
		t.Fatalf("/api/store 泄露了 Key 明文：%s", rec.Body.String())
	}

	// 桌面端（非服务模式）必须把新 Key 落到磁盘密钥表。
	if v := s.store.SecretForRef("provider:prov_1"); v != "sk-secret" {
		t.Fatalf("新 provider Key 未落盘：%q", v)
	}
	if v := s.store.SecretForRef("setting:searchApiKey_tavily"); v != "tvly-secret" {
		t.Fatalf("平铺 Key 未落盘：%q", v)
	}

	// 空值 = 删除：覆盖层墓碑 + 磁盘清除，状态变 false。
	clear := postJSON(t, s, "/api/secrets/set", map[string]any{
		"secrets": map[string]any{
			"searchApiKey_tavily": "",
			"chatProviderKeys":    map[string]any{"prov_1": ""},
		},
	})
	if clear.Code != http.StatusOK {
		t.Fatalf("清空返回 %d：%s", clear.Code, clear.Body.String())
	}
	if present := secretsPresent(t, s); present["provider:prov_1"] || present["setting:searchApiKey_tavily"] {
		t.Fatalf("清空后不应再算已配置：%v", present)
	}
	if v := s.store.SecretForRef("provider:prov_1"); v != "" {
		t.Fatalf("清空后磁盘 Key 应删除：%q", v)
	}
}

// 服务模式下外部接口凭据只存在覆盖层，Keystore 的整份快照里可能还没有它。
// 全量替换不能把 externalSecrets 当成“页面删除了”，否则扫码后一次刷新就丢。
func TestApplySecretRefsKeepsExternalSecretsOnFullSnapshot(t *testing.T) {
	s, _ := newTestServer(t)
	s.serviceMode = true
	if err := s.applySecretRefs(map[string]string{"setting:externalSecrets": `{"i":"token"}`}, false); err != nil {
		t.Fatalf("写入外部凭据失败：%v", err)
	}
	if err := s.applySecretRefs(map[string]string{"setting:apiKey": "sk-other"}, true); err != nil {
		t.Fatalf("全量替换失败：%v", err)
	}
	if got := s.secrets.Get("setting:externalSecrets"); got != `{"i":"token"}` {
		t.Fatalf("全量替换误删了 externalSecrets：%q", got)
	}
}

func TestSecretsExportIsLocalOnly(t *testing.T) {
	s, _ := newTestServer(t)
	if err := s.store.SetSecretRefs(map[string]string{"provider:prov_export": "sk-export"}); err != nil {
		t.Fatalf("准备密钥失败：%v", err)
	}
	local := doRequest(s, http.MethodGet, "/api/secrets/export", nil)
	if local.Code != http.StatusOK || !strings.Contains(local.Body.String(), "sk-export") {
		t.Fatalf("本机应能读到整份密钥表：%d %s", local.Code, local.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/secrets/export", nil)
	req.RemoteAddr = "192.168.1.77:51000"
	req.Host = "127.0.0.1:4199"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("局域网导出应被拒绝：%d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-export") {
		t.Fatalf("拒绝响应不应带密钥：%s", rec.Body.String())
	}
}

func TestSecretsPromoteCopiesWithoutReturningValue(t *testing.T) {
	s, _ := newTestServer(t)
	if err := s.store.SetSecretRefs(map[string]string{"setting:apiKey": "sk-legacy"}); err != nil {
		t.Fatalf("准备旧 Key 失败：%v", err)
	}
	rec := postJSON(t, s, "/api/secrets/promote", map[string]any{
		"from": "setting:apiKey", "to": "provider:prov_legacy", "clearSource": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("promote 返回 %d：%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sk-legacy") {
		t.Fatalf("promote 响应不应带 Key 明文：%s", rec.Body.String())
	}
	if v := s.store.SecretForRef("provider:prov_legacy"); v != "sk-legacy" {
		t.Fatalf("旧 Key 未搬到 provider：%q", v)
	}
	if v := s.store.SecretForRef("setting:apiKey"); v != "" {
		t.Fatalf("clearSource 后旧 Key 应删除：%q", v)
	}
	if present := secretsPresent(t, s); !present["provider:prov_legacy"] || present["setting:apiKey"] {
		t.Fatalf("promote 后存在表不对：%v", present)
	}
}
