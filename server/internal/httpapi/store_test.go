package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"elainachat/server/internal/agent"
	"elainachat/server/internal/auth"
	"elainachat/server/internal/config"
	"elainachat/server/internal/logx"
	"elainachat/server/internal/plugin"
	"elainachat/server/internal/store"
)

func newTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{
		AppRoot:   root,
		WebRoot:   filepath.Join(root, "web"),
		DataDir:   filepath.Join(root, "data"),
		ModsDir:   filepath.Join(root, "mods"),
		SkillsDir: filepath.Join(root, "skills"),
		Host:      "127.0.0.1",
		Port:      4199,
	}
	log := logx.Discard()
	authStore := auth.NewStore(cfg.DataDir, filepath.Join(cfg.WebRoot, ".local-auth.json"), log)
	if _, err := authStore.Ensure(); err != nil {
		t.Fatalf("初始化鉴权失败：%v", err)
	}
	dataStore := store.New(cfg.DataDir, log)
	return New(cfg, log, authStore, auth.NewGuard(), nil, dataStore, plugin.New(cfg.ModsDir, log), nil, agent.New(cfg.AppRoot, cfg.DataDir, dataStore, log)), root
}

func doRequest(s *Server, method, path string, body []byte) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.RemoteAddr = "127.0.0.1:45678"
	req.Host = "127.0.0.1:4199"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.serviceMode {
		req.Header.Set("Origin", serviceOrigin)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestStoreHTTPRoundTrip(t *testing.T) {
	s, root := newTestServer(t)

	post := map[string]any{"data": map[string]any{"elaina_demo": "hello"}}
	raw, _ := json.Marshal(post)
	rec := doRequest(s, http.MethodPost, "/api/store", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/store 返回 %d：%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(s, http.MethodGet, "/api/store", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/store 返回 %d", rec.Code)
	}
	var got struct {
		OK   bool              `json:"ok"`
		Data map[string]string `json:"data"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("响应不是合法 JSON：%s", rec.Body.String())
	}
	if got.Data["elaina_demo"] != "hello" {
		t.Fatalf("数据未保存：%v", got.Data)
	}
	if _, err := os.Stat(filepath.Join(root, "data", "main", "store.json")); err != nil {
		t.Fatalf("数据未落盘：%v", err)
	}

	// null 是删除标记。
	del := map[string]any{"data": map[string]any{"elaina_demo": nil}}
	raw, _ = json.Marshal(del)
	if rec := doRequest(s, http.MethodPost, "/api/store", raw); rec.Code != http.StatusOK {
		t.Fatalf("删除请求返回 %d", rec.Code)
	}
	rec = doRequest(s, http.MethodGet, "/api/store", nil)
	got = struct {
		OK   bool              `json:"ok"`
		Data map[string]string `json:"data"`
	}{}
	if json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatal("响应非法")
	}
	if _, exists := got.Data["elaina_demo"]; exists {
		t.Fatal("null 删除标记没有生效")
	}
}

func TestStoreHTTPRejectsOversizedKey(t *testing.T) {
	s, _ := newTestServer(t)
	huge := strings.Repeat("x", storeKeyMaxChars+1)
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"elaina_open_conversations": huge}})
	rec := doRequest(s, http.MethodPost, "/api/store", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限键应返回 413，实际 %d：%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "KEY_TOO_LARGE") {
		t.Fatalf("响应缺少 KEY_TOO_LARGE：%s", rec.Body.String())
	}
}

func TestStoreOversizedBatchDoesNotApplySecrets(t *testing.T) {
	for _, serviceMode := range []bool{false, true} {
		t.Run(map[bool]string{false: "disk", true: "service_overlay"}[serviceMode], func(t *testing.T) {
			s, root := newTestServer(t)
			s.serviceMode = serviceMode
			if err := s.applySecretRefs(map[string]string{"setting:keep": "before"}, false); err != nil {
				t.Fatal(err)
			}
			s.secrets.Set("setting:overlay", "unchanged")
			beforeValues, err := s.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			beforeSecrets := s.store.SecretValues(s.secrets)
			sub := s.storeHub.add("")
			defer s.storeHub.remove(sub)

			cases := []struct {
				name    string
				secrets map[string]any
			}{
				{name: "insert", secrets: map[string]any{"added": "must-not-save", "keep": "before"}},
				{name: "replace", secrets: map[string]any{"keep": "must-not-replace"}},
				{name: "clear", secrets: map[string]any{"keep": ""}},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					body, _ := json.Marshal(map[string]any{"data": map[string]any{
						store.SecretsKey:  tc.secrets,
						store.SettingsKey: `{"uiTheme":"must-not-save"}`,
						"elaina_huge":     strings.Repeat("界", storeKeyMaxChars+1),
					}})
					rec := doRequest(s, http.MethodPost, "/api/store", body)
					if rec.Code != http.StatusRequestEntityTooLarge {
						t.Fatalf("超限混合批应返回 413，实际 %d：%s", rec.Code, rec.Body.String())
					}
					var response struct {
						OK   bool   `json:"ok"`
						Code string `json:"code"`
						Keys []struct {
							Key string `json:"key"`
						} `json:"keys"`
					}
					if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
					if response.OK || response.Code != "KEY_TOO_LARGE" || len(response.Keys) != 1 || response.Keys[0].Key != "elaina_huge" {
						t.Fatalf("413 响应应保持原结构：%v", response)
					}
					if got := s.store.SecretResolver(s.secrets)("setting:keep"); got != "before" {
						t.Fatalf("413 不得替换或清除已有密钥：%q", got)
					}
					if got := s.store.SecretResolver(s.secrets)("setting:added"); got != "" {
						t.Fatalf("413 不得新增密钥：%q", got)
					}
					gotValues, err := s.store.Load()
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(gotValues, beforeValues) || !reflect.DeepEqual(s.store.SecretValues(s.secrets), beforeSecrets) {
						t.Fatalf("413 不得改变内存或落盘状态：\nstore=%v\nsecrets=%v", gotValues, s.store.SecretValues(s.secrets))
					}
					if value, ok := s.secrets.Lookup("setting:overlay"); !ok || value != "unchanged" {
						t.Fatalf("服务模式 overlay 不应被 413 改动：%q %v", value, ok)
					}
					select {
					case event := <-sub.ch:
						t.Fatalf("413 不应广播任何变更：%q", event)
					default:
					}
				})
			}

			reopened := store.New(filepath.Join(root, "data"), logx.Discard())
			gotValues, err := reopened.Load()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotValues, beforeValues) || !reflect.DeepEqual(reopened.SecretValues(s.secrets), beforeSecrets) {
				t.Fatal("重新打开磁盘后状态必须与请求前一致")
			}

			validSecrets := `{"keep":"after","added":"accepted"}`
			valid, _ := json.Marshal(map[string]any{"data": map[string]any{
				store.SecretsKey:  validSecrets,
				store.SettingsKey: `{"uiTheme":"saved"}`,
			}})
			if rec := doRequest(s, http.MethodPost, "/api/store", valid); rec.Code != http.StatusOK {
				t.Fatalf("合法旧密钥补丁应照常保存：%d %s", rec.Code, rec.Body.String())
			}
			if got := s.store.SecretResolver(s.secrets)("setting:keep"); got != "after" {
				t.Fatalf("合法密钥替换失败：%q", got)
			}
			if got := s.store.SecretResolver(s.secrets)("setting:added"); got != "accepted" {
				t.Fatalf("合法密钥新增失败：%q", got)
			}
			gotValues, err = s.store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(gotValues[store.SettingsKey], "saved") {
				t.Fatal("合法普通设置应照常保存")
			}
			select {
			case event := <-sub.ch:
				if strings.Contains(string(event), "accepted") || !strings.Contains(string(event), "saved") {
					t.Fatalf("合法请求只应广播普通设置：%q", event)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("合法请求应广播普通设置")
			}
		})
	}
}

func benchmarkConversationMerged(count int) string {
	entries := make([]map[string]any, 0, count)
	for i := 0; i < count; i++ {
		entries = append(entries, map[string]any{
			"id":        fmt.Sprintf("conv_%03d", i),
			"title":     strings.Repeat("题", 80),
			"updatedAt": "2026-12-04T12:00:00Z",
		})
	}
	raw, _ := json.Marshal(entries)
	return string(raw)
}

func benchmarkAppliedIDs(count int) []string {
	ids := make([]string, 0, count)
	for i := 0; i < count; i++ {
		ids = append(ids, fmt.Sprintf("conv_%03d", i))
	}
	return ids
}

func BenchmarkConversationSSEItemExtraction(b *testing.B) {
	merged := benchmarkConversationMerged(300)
	applied := benchmarkAppliedIDs(100)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, id := range applied {
			if _, ok := conversationEntryByID(merged, id); !ok {
				b.Fatalf("条目缺失：%s", id)
			}
		}
	}
}

func TestConversationItemsByIDsMatchesEntryLookup(t *testing.T) {
	merged := `[ {"id":"a","x":1}, {"id":"b","nested":{"ok":true}}, {"id":"a","x":2}, {"id":""}, {"id":7}, {"noId":true}, null, [], {"id":"c","text":"原样"} ]`
	ids := []string{"a", "b", "c", "", "missing"}
	indexed := conversationItemsByIDs(merged, ids)
	for _, id := range ids {
		want, wantOK := conversationEntryByID(merged, id)
		got, gotOK := indexed[id]
		if gotOK != wantOK || got != want {
			t.Fatalf("id=%q：索引=(%q,%v)，逐条=(%q,%v)", id, got, gotOK, want, wantOK)
		}
	}
	if len(indexed) != 4 {
		t.Fatalf("首次出现优先且非法条目跳过，索引大小应为 4：%v", indexed)
	}
	if subset := conversationItemsByIDs(merged, []string{"b"}); len(subset) != 1 || subset["b"] == "" {
		t.Fatalf("只应收集请求的 id：%v", subset)
	}
	for _, invalid := range []string{"", "null", "{", "not-json"} {
		if got := conversationItemsByIDs(invalid, ids); len(got) != 0 {
			t.Fatalf("非法 merged 应返回空结果：%q -> %v", invalid, got)
		}
	}
	if got := conversationItemsByIDs(merged, nil); len(got) != 0 {
		t.Fatalf("没有目标 id 时不应解析：%v", got)
	}
	if got, ok := conversationEntryByID(merged, "a"); !ok || got != `{"id":"a","x":1}` {
		t.Fatalf("首次命中优先应保持原条目文本：%q %v", got, ok)
	}
}

func TestConversationsHTTPResponseAndSSE(t *testing.T) {
	s, _ := newTestServer(t)
	add := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		return doRequest(s, http.MethodPost, "/api/conversations", raw)
	}
	seed := map[string]any{"upserts": []any{map[string]any{
		"id": "conv_a", "title": "旧标题", "updatedAt": "2026-12-04T10:00:00Z",
		"pinned": true, "messages": []any{map[string]any{"id": "m1", "role": "user", "content": "你好"}},
	}}}
	if rec := add(seed); rec.Code != http.StatusOK {
		t.Fatalf("写入初始会话失败：%d %s", rec.Code, rec.Body.String())
	}

	sub := s.storeHub.add("")
	defer s.storeHub.remove(sub)
	update := map[string]any{
		"upserts": []any{
			map[string]any{
				"id": "conv_a", "title": "新标题", "updatedAt": "2026-12-04T12:00:00Z",
				"pinned": false, "folder": "工作", "messages": []any{
					map[string]any{"id": "m1", "role": "user", "content": "你好"},
					map[string]any{"id": "m2", "role": "assistant", "content": "在", "model": "m"},
				},
			},
			map[string]any{"id": "conv_b", "title": "乙", "updatedAt": "2026-12-04T11:00:00Z", "messages": []any{}},
		},
		"deletes": []any{"conv_missing"},
		"order":   []any{"conv_b", "conv_a"},
	}
	rec := add(update)
	if rec.Code != http.StatusOK {
		t.Fatalf("增量写入失败：%d %s", rec.Code, rec.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["ok"] != true {
		t.Fatalf("响应缺少成功标记：%v", response)
	}
	if got := response["applied"].([]any); len(got) != 2 || got[0] != "conv_a" || got[1] != "conv_b" {
		t.Fatalf("applied 不正确：%v", got)
	}
	if got := response["order"].([]any); len(got) != 2 || got[0] != "conv_b" || got[1] != "conv_a" {
		t.Fatalf("order 不正确：%v", got)
	}
	if _, ok := response["deleted"].([]any); !ok {
		t.Fatalf("deleted 应为数组：%v", response["deleted"])
	}
	if _, ok := response["rejected"].([]any); !ok {
		t.Fatalf("rejected 应为数组：%v", response["rejected"])
	}
	var merged []map[string]any
	if err := json.Unmarshal([]byte(response["merged"].(string)), &merged); err != nil || len(merged) != 2 {
		t.Fatalf("merged 不是完整 canonical 数组：%v %v", err, response["merged"])
	}
	if merged[0]["id"] != "conv_b" || merged[1]["id"] != "conv_a" || merged[1]["title"] != "新标题" || merged[1]["folder"] != "工作" {
		t.Fatalf("canonical 合并结果丢字段：%v", merged)
	}

	var event map[string]any
	select {
	case frame := <-sub.ch:
		line := strings.TrimSpace(string(frame))
		line = strings.TrimPrefix(line, "data:")
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &event); err != nil {
			t.Fatalf("SSE 不是合法 JSON：%s (%v)", frame, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("应收到 conversation-change 广播")
	}
	if event["type"] != "conversation-change" {
		t.Fatalf("SSE 类型错误：%v", event)
	}
	items, _ := event["items"].(map[string]any)
	if len(items) != 2 {
		t.Fatalf("SSE 应只带 applied 条目：%v", items)
	}
	var itemA map[string]any
	if err := json.Unmarshal([]byte(items["conv_a"].(string)), &itemA); err != nil {
		t.Fatalf("SSE conv_a 不是条目原文：%v", items["conv_a"])
	}
	messages, _ := itemA["messages"].([]any)
	if itemA["title"] != "新标题" || itemA["folder"] != "工作" || len(messages) != 2 {
		t.Fatalf("SSE 条目缺字段：%v", itemA)
	}
	for _, id := range []string{"conv_a", "conv_b"} {
		want, ok := conversationEntryByID(response["merged"].(string), id)
		if !ok || items[id] != want {
			t.Fatalf("SSE %s 应与 canonical 条目原文一致：got=%v want=%q", id, items[id], want)
		}
	}
}

func TestConversationsHTTPOrderOnlyBroadcastEmptyItems(t *testing.T) {
	s, _ := newTestServer(t)
	add := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		return doRequest(s, http.MethodPost, "/api/conversations", raw)
	}
	for _, id := range []string{"conv_a", "conv_b"} {
		if rec := add(map[string]any{"upserts": []any{map[string]any{"id": id, "title": id}}}); rec.Code != http.StatusOK {
			t.Fatalf("写入 %s 失败：%s", id, rec.Body.String())
		}
	}
	sub := s.storeHub.add("")
	defer s.storeHub.remove(sub)
	rec := add(map[string]any{"order": []any{"conv_b", "conv_a"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("纯排序失败：%s", rec.Body.String())
	}
	select {
	case frame := <-sub.ch:
		payload := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(frame)), "data:"))
		var event map[string]any
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatal(err)
		}
		items, ok := event["items"].(map[string]any)
		if !ok || len(items) != 0 {
			t.Fatalf("纯排序没有 applied 条目，items 应为空对象：%v", event["items"])
		}
		if got := event["order"].([]any); got[0] != "conv_b" || got[1] != "conv_a" {
			t.Fatalf("排序广播错误：%v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("纯排序也应广播 order")
	}
}

func BenchmarkConversationSSEItemExtractionIndexed(b *testing.B) {
	merged := benchmarkConversationMerged(300)
	applied := benchmarkAppliedIDs(100)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		items := conversationItemsByIDs(merged, applied)
		for _, id := range applied {
			if _, ok := items[id]; !ok {
				b.Fatalf("条目缺失：%s", id)
			}
		}
	}
}

func BenchmarkConversationSSEItemExtractionSingle(b *testing.B) {
	merged := benchmarkConversationMerged(300)
	for _, tc := range []struct{ name, id string }{
		{name: "first", id: "conv_000"},
		{name: "last", id: "conv_299"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Run("per_entry_lookup", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, ok := conversationEntryByID(merged, tc.id); !ok {
						b.Fatalf("条目缺失：%s", tc.id)
					}
				}
			})
			b.Run("targeted_scan", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, ok := conversationItemsByIDs(merged, []string{tc.id})[tc.id]; !ok {
						b.Fatalf("条目缺失：%s", tc.id)
					}
				}
			})
		})
	}
}

func TestModIndexHTTP(t *testing.T) {
	s, root := newTestServer(t)
	modDir := filepath.Join(root, "mods", "demo-1.0.0")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"demo","name":"示例","version":"1.0.0","entry":"index.js"}`
	if err := os.WriteFile(filepath.Join(modDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := doRequest(s, http.MethodGet, "/mods/index.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/mods/index.json 返回 %d：%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id": "demo"`) {
		t.Fatalf("清单缺少插件：%s", rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "mods", "index.json")); err != nil {
		t.Fatalf("清单未落盘：%v", err)
	}
}

// SSE 是无限长的连接：关闭流程必须先让它返回，否则 Shutdown 只能等满超时。
func TestStoreStreamStopsOnBeginShutdown(t *testing.T) {
	s := &Server{storeHub: newStoreHub(), closing: make(chan struct{})}
	rec := httptest.NewRecorder()
	lw := &logWriter{ResponseWriter: rec}
	req := httptest.NewRequest(http.MethodGet, "/api/store/stream?client=test", nil)

	done := make(chan struct{})
	go func() {
		s.handleStoreStream(lw, req)
		close(done)
	}()

	s.BeginShutdown()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("BeginShutdown 后 SSE 处理函数仍不返回")
	}
	if !strings.Contains(rec.Body.String(), ": connected") {
		t.Fatalf("SSE 首包缺失：%q", rec.Body.String())
	}
}

// 广播载荷必须是完整的 SSE data 帧：浏览器只认 data: 前缀，裸 JSON 会被当未知字段静默忽略。
func TestStoreHubBroadcastFramesPayload(t *testing.T) {
	h := newStoreHub()
	sub := h.add("")
	h.broadcast([]byte(`{"type":"memory-change"}`), "")
	select {
	case got := <-sub.ch:
		if string(got) != "data: {\"type\":\"memory-change\"}\n\n" {
			t.Fatalf("广播载荷应为 SSE data 帧：%q", got)
		}
	default:
		t.Fatal("广播后订阅者通道为空")
	}
}

// 缓冲写满的订阅者被断开而不是丢事件：通道关闭让 SSE 处理函数返回，
// 浏览器 EventSource 自动重连后由前端全量对齐；静默丢帧对前端来说是永远不会再来的。
func TestStoreHubDisconnectsSlowSubscriberOnOverflow(t *testing.T) {
	h := newStoreHub()
	sub := h.add("client-a")
	other := h.add("client-b")
	for i := 0; i < storeSubBuffer; i++ {
		h.broadcast([]byte(`{"type":"store-change"}`), "")
	}
	// 缓冲已满：这一次广播触发断开，而不是挤掉事件
	h.broadcast([]byte(`{"type":"store-change"}`), "")
	for i := 0; i < storeSubBuffer; i++ {
		if _, ok := <-sub.ch; !ok {
			t.Fatalf("缓冲内第 %d 帧不应缺失", i)
		}
	}
	if _, ok := <-sub.ch; ok {
		t.Fatal("缓冲满后的广播应断开慢订阅者（通道应已关闭）")
	}
	// 已断开的订阅者不进新帧，后续广播也不能 panic；其它订阅者不受牵连
	h.broadcast([]byte(`{"type":"store-change"}`), "")
	if _, ok := <-sub.ch; ok {
		t.Fatal("已断开的订阅者不应再收到事件")
	}
	select {
	case got := <-other.ch:
		if !strings.HasPrefix(string(got), "data: ") {
			t.Fatalf("未溢出的订阅者应照常收到帧：%q", got)
		}
	default:
		t.Fatal("慢订阅者断开不应影响其它订阅者")
	}
}

// 密钥表不再下发给任何页面：页面要的是「哪些已配置」的存在表（/api/secrets/status），
// 凭据由服务端按 keyRef 取。局域网设备更不该拿到原文。
func TestStoreNeverReturnsSecrets(t *testing.T) {
	s, _ := newTestServer(t)
	secrets := `{"apiKey":"sk-should-not-leak"}`
	patch, _ := json.Marshal(map[string]any{"data": map[string]any{store.SecretsKey: secrets}})
	if rec := doRequest(s, http.MethodPost, "/api/store", patch); rec.Code != http.StatusOK {
		t.Fatalf("写入密钥表失败：%d %s", rec.Code, rec.Body.String())
	}

	local := doRequest(s, http.MethodGet, "/api/store", nil)
	if strings.Contains(local.Body.String(), "sk-should-not-leak") {
		t.Fatalf("密钥表不该发给本机页面：%s", local.Body.String())
	}
	// 旧补丁要被转成 keyRef 落到密钥表，而不是被静默丢掉。
	if got := s.store.SecretForRef("setting:apiKey"); got != "sk-should-not-leak" {
		t.Fatalf("旧式 /api/store 密钥补丁应转存进密钥表：%q", got)
	}

	// 局域网来源同样不含密钥。
	req := httptest.NewRequest(http.MethodGet, "/api/store", nil)
	req.RemoteAddr = "192.168.1.77:51000"
	req.Host = "127.0.0.1:4199"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("局域网读取应成功（只是不含密钥）：%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "sk-should-not-leak") {
		t.Fatalf("密钥表不该发给局域网设备：%s", rec.Body.String())
	}
	if present := secretsPresent(t, s); !present["setting:apiKey"] {
		t.Fatalf("存在表应显示旧 Key 已配置：%v", present)
	}
}

// store-change 广播也不能带密钥：SSE 订阅者可能是局域网设备。
func TestStoreBroadcastDropsSecrets(t *testing.T) {
	s, _ := newTestServer(t)
	sub := s.storeHub.add("")
	defer s.storeHub.remove(sub)

	secrets := `{"apiKey":"sk-broadcast-leak"}`
	patch, _ := json.Marshal(map[string]any{"data": map[string]any{
		store.SecretsKey:  secrets,
		store.SettingsKey: `{"uiTheme":"day"}`,
	}})
	if rec := doRequest(s, http.MethodPost, "/api/store", patch); rec.Code != http.StatusOK {
		t.Fatalf("写入失败：%d %s", rec.Code, rec.Body.String())
	}
	select {
	case got := <-sub.ch:
		if strings.Contains(string(got), "sk-broadcast-leak") {
			t.Fatalf("广播里不该出现密钥原文：%s", got)
		}
		if !strings.Contains(string(got), "uiTheme") {
			t.Fatalf("非密钥键应照常广播：%s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("应收到 store-change 广播")
	}
}

// 容器部署（docker run -p）时，用户从别的设备用「宿主机IP:端口」访问；
// 容器内看不到宿主机 IP，白名单里不会有它。IP 字面量的 Host 头没有可劫持的域名，
// 不构成 DNS rebinding 风险，应当放行。域名 Host 仍然必须被拦。
func TestAllowedHostAcceptsIPLiteralOnly(t *testing.T) {
	s, _ := newTestServer(t)

	cases := []struct {
		host string
		want bool
	}{
		{"192.168.0.198:3999", true},     // 局域网 IP 直连：容器部署的常态
		{"10.0.0.5:3999", true},          // 任意 IP 字面量
		{"[::1]:3999", true},             // IPv6 字面量
		{"127.0.0.1:4199", true},         // 本机
		{"evil.example.com:3999", false}, // 域名不在白名单：仍然要拦（rebinding 防护）
		{"localhost:3999", true},         // 白名单内的名字
		{"", false},                      // 空 Host
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = tc.host
		if got := s.isAllowedHost(req); got != tc.want {
			t.Fatalf("Host=%q 的放行结果=%v，期望 %v", tc.host, got, tc.want)
		}
	}
}
