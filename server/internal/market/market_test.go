package market

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"elainachat/server/internal/logx"
)

func newTestService(sources ...string) *Service {
	s := New(nil)
	s.TTL = time.Minute
	s.Timeout = 2 * time.Second
	s.UA = "test"
	s.Sources = sources
	s.CommunitySources = nil
	return s
}

func TestFetchReturnsRawAndCount(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"},{"id":"b"}]}`))
	}))
	defer upstream.Close()
	s := newTestService(upstream.URL)
	result := s.Get(context.Background(), "", true)
	if !result.OK || result.Count != 2 {
		t.Fatalf("应拉到 2 个插件：ok=%v count=%d msg=%s", result.OK, result.Count, result.Message)
	}
	// 索引原文必须整体透传：条目字段由页面解释，服务端不固化结构。
	var raw struct {
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(result.Raw, &raw); err != nil || len(raw.Plugins) != 2 {
		t.Fatalf("raw 应保留完整索引：%s", string(result.Raw))
	}
}

func TestFallbackToSecondSource(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"x"}]}`))
	}))
	defer good.Close()
	s := newTestService(bad.URL, good.URL)
	result := s.Get(context.Background(), "", true)
	if !result.OK || result.Source != good.URL {
		t.Fatalf("应回落到第二个源：ok=%v source=%s", result.OK, result.Source)
	}
}

// 空列表算失败：多半是拉到了错误页或半截文件，用它覆盖上次成功清单会让"可更新"全部消失。
func TestEmptyPluginsCountsAsFailure(t *testing.T) {
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[]}`))
	}))
	defer empty.Close()
	s := newTestService(empty.URL)
	result := s.Get(context.Background(), "", true)
	if result.OK {
		t.Fatalf("空列表应算失败，实际 ok=true")
	}
	if !strings.Contains(result.Message, "没有插件") {
		t.Fatalf("失败原因应说明空列表：%s", result.Message)
	}
}

func TestStaleCacheKeepsLastSuccess(t *testing.T) {
	var fail bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer upstream.Close()
	s := newTestService(upstream.URL)
	s.TTL = time.Millisecond // 立刻过期，强制走 fetch
	if first := s.Get(context.Background(), "", true); !first.OK {
		t.Fatalf("首次应成功")
	}
	fail = true
	time.Sleep(5 * time.Millisecond)
	stale := s.Get(context.Background(), "", true)
	if !stale.OK || !stale.Cached {
		t.Fatalf("拉取失败应沿用上次成功结果：ok=%v cached=%v", stale.OK, stale.Cached)
	}
	if stale.Count != 1 {
		t.Fatalf("沿用的应是上次的清单：count=%d", stale.Count)
	}
}

// 自定义源不进共享缓存：用户改完地址该立刻生效，而不是等 TTL 过期。
func TestCustomSourceBypassesCache(t *testing.T) {
	builtin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"builtin"}]}`))
	}))
	defer builtin.Close()
	custom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"custom"},{"id":"custom2"}]}`))
	}))
	defer custom.Close()
	s := newTestService(builtin.URL)
	if first := s.Get(context.Background(), "", true); first.Count != 1 {
		t.Fatalf("内置源应有 1 个插件")
	}
	got := s.Get(context.Background(), custom.URL, true)
	if got.Source != custom.URL || got.Count != 2 {
		t.Fatalf("自定义源应立刻生效：source=%s count=%d", got.Source, got.Count)
	}
	// 自定义源不该污染共享缓存。
	if again := s.Get(context.Background(), "", true); again.Count != 1 {
		t.Fatalf("共享缓存不该被自定义源覆盖：count=%d", again.Count)
	}
}

func TestNonJSONIsFailure(t *testing.T) {
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html></html>`))
	}))
	defer html.Close()
	s := newTestService(html.URL)
	result := s.Get(context.Background(), "", true)
	if result.OK || !strings.Contains(result.Message, "不是合法 JSON") {
		t.Fatalf("HTML 应报非 JSON：ok=%v msg=%s", result.OK, result.Message)
	}
}

// 拨号期复检：来源不放行内网时，目标解析到内网地址必须在拨号阶段被拒，
// 不能等入口 ValidateTarget 查过就放行（入口校验与真实拨号之间域名可以换 IP）。
func TestDialRejectsInternalWhenNotAllowed(t *testing.T) {
	// 127.0.0.1 上的服务端：allowInternal=false 时拨号期必须拒绝，不发出请求。
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer upstream.Close()
	s := newTestService(upstream.URL)
	result := s.Get(context.Background(), "", false)
	if result.OK {
		t.Fatalf("不放行内网时解析到 127.0.0.1 必须被拒，实际 ok=true")
	}
	if !strings.Contains(result.Message, "内网地址") {
		t.Fatalf("失败原因应说明内网地址被拒：%s", result.Message)
	}
	// 同一目标在放行口径下应能拉到（证明拒绝是口径判定，不是目标本身不可达）。
	okResult := s.Get(context.Background(), "", true)
	if !okResult.OK {
		t.Fatalf("放行内网时应能拉到：ok=%v msg=%s", okResult.OK, okResult.Message)
	}
}

func TestLogsSuccessOnce(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer upstream.Close()
	log := logx.Discard()
	s := newTestService(upstream.URL)
	s.TTL = 10 * time.Millisecond
	s.Log = log
	for i := 0; i < 3; i++ {
		if result := s.Get(context.Background(), "", true); !result.OK {
			t.Fatalf("第 %d 次拉取应成功：%s", i+1, result.Message)
		}
		time.Sleep(20 * time.Millisecond)
	}
	entries := log.Query(logx.Query{Tags: []string{"Market"}, Search: "索引拉取成功"}).Entries
	if len(entries) != 1 {
		t.Fatalf("成功日志应只记一次，实际 %d 次", len(entries))
	}
}

// 源全失败时默认视图不应出现 WARN/ERROR：失败明细必须留在 DEBUG，
// 否则每个 TTL 都会把同一条网络错误写进默认日志。
func TestFailuresStayAtDebug(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	log := logx.Discard()
	s := newTestService(bad.URL)
	s.Log = log
	if result := s.Get(context.Background(), "", true); result.OK {
		t.Fatal("源失败时应返回 ok:false")
	}
	entries := log.Query(logx.Query{Tags: []string{"Market"}}).Entries
	if len(entries) == 0 {
		t.Fatal("失败原因应留在 DEBUG 供排障")
	}
	for _, entry := range entries {
		if entry.Level != "DEBUG" {
			t.Fatalf("默认日志不应出现拉取失败：%s %s", entry.Level, entry.Message)
		}
	}
}

// 应用启动不访问商店源：StartBackground 必须等第一次按需拉取成功后才开始定时刷新。
// 从不打开商店、也不打开插件页的用户，启动时不该被拉一次索引。
func TestStartBackgroundWaitsForFirstGet(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer upstream.Close()
	s := newTestService(upstream.URL)
	s.TTL = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartBackground(ctx)
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("启动后不应访问商店源，实际 %d 次", got)
	}
	if result := s.Get(ctx, "", true); !result.OK {
		t.Fatalf("首次按需拉取应成功：%s", result.Message)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("首次按需拉取应只访问一次，实际 %d 次", got)
	}
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("TTL 未到不应后台刷新，实际 %d 次", got)
	}
}

// client() 每个请求新建一次 Transport（fetchOne 每次调用它），空闲连接必须定时自清：
// 没有 IdleConnTimeout 时 socket 与读 goroutine 会永久留在各自的池里（与 relay.newClient 同因）。
func TestClientTransportReclaimsIdleConns(t *testing.T) {
	s := newTestService()
	c := s.client(true)
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport 类型不对：%T", c.Transport)
	}
	if tr.IdleConnTimeout <= 0 {
		t.Fatalf("一次性 Transport 必须设置 IdleConnTimeout，实际 %v", tr.IdleConnTimeout)
	}
	if tr.DialContext == nil {
		t.Fatalf("拨号期 SSRF 复检缺失（DialContext 为 nil）")
	}
}

func TestMergeCommunityPrefersMainAndDedupes(t *testing.T) {
	main := json.RawMessage(`{"baseUrl":"https://example/","plugins":[{"id":"a","name":"主索引"},{"id":"b","name":"主 B"}]}`)
	community := json.RawMessage(`{"plugins":[{"id":"a","name":"自动 A"},{"id":"b","name":"自动 B"},{"id":"c","name":"自动 C"},{"name":"缺 id"}]}`)
	merged, count, err := MergeCommunity(main, community)
	if err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	if count != 3 {
		t.Fatalf("合并后应有 3 个插件，实际 %d", count)
	}
	var doc struct {
		BaseURL string `json:"baseUrl"`
		Plugins []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(merged, &doc); err != nil {
		t.Fatalf("合并结果不是合法 JSON：%v", err)
	}
	if doc.BaseURL != "https://example/" {
		t.Fatalf("主索引其它字段应保留：%q", doc.BaseURL)
	}
	if len(doc.Plugins) != 3 {
		t.Fatalf("plugins 数量不对：%d", len(doc.Plugins))
	}
	byID := map[string]string{}
	for _, p := range doc.Plugins {
		byID[p.ID] = p.Name
	}
	if byID["a"] != "主索引" || byID["b"] != "主 B" || byID["c"] != "自动 C" {
		t.Fatalf("去重/优先级不对：%v", byID)
	}
}

func TestMergeCommunityIgnoresEmptyOrBadCommunity(t *testing.T) {
	main := json.RawMessage(`{"plugins":[{"id":"a"}]}`)
	for _, community := range []string{"", "not-json", `{"plugins":[]}`, `{"plugins":[{"id":"a"}]}`} {
		merged, count, err := MergeCommunity(main, json.RawMessage(community))
		if err != nil || count != 1 || string(merged) != string(main) {
			t.Fatalf("社区索引为 %q 时主索引应原样返回：count=%d err=%v", community, count, err)
		}
	}
}

func TestGetMergesCommunityIndex(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a","name":"main"}]}`))
	}))
	defer main.Close()
	community := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a","name":"auto"},{"id":"b","name":"auto-b"}]}`))
	}))
	defer community.Close()
	s := newTestService(main.URL)
	s.CommunitySources = []string{community.URL}
	result := s.Get(context.Background(), "", true)
	if !result.OK || result.Count != 2 {
		t.Fatalf("应合并为 2 个插件：ok=%v count=%d msg=%s", result.OK, result.Count, result.Message)
	}
	var doc struct {
		Plugins []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(result.Raw, &doc); err != nil {
		t.Fatalf("合并结果不是合法 JSON：%v", err)
	}
	names := map[string]string{}
	for _, p := range doc.Plugins {
		names[p.ID] = p.Name
	}
	if names["a"] != "main" || names["b"] != "auto-b" {
		t.Fatalf("合并结果不对：%v", names)
	}
}

func TestCommunityEmptyOrFailedKeepsMain(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer main.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[]}`))
	}))
	defer empty.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()

	s := newTestService(main.URL)
	s.CommunitySources = []string{empty.URL}
	if got := s.Get(context.Background(), "", true); !got.OK || got.Count != 1 {
		t.Fatalf("社区索引为空不应影响主索引：ok=%v count=%d", got.OK, got.Count)
	}
	s2 := newTestService(main.URL)
	s2.CommunitySources = []string{bad.URL}
	if got := s2.Get(context.Background(), "", true); !got.OK || got.Count != 1 {
		t.Fatalf("社区索引失败不应影响主索引：ok=%v count=%d", got.OK, got.Count)
	}
}

func TestCustomSourceSkipsCommunity(t *testing.T) {
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"}]}`))
	}))
	defer main.Close()
	community := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"auto"}]}`))
	}))
	defer community.Close()
	custom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"custom"},{"id":"custom2"}]}`))
	}))
	defer custom.Close()
	s := newTestService(main.URL)
	s.CommunitySources = []string{community.URL}
	got := s.Get(context.Background(), custom.URL, true)
	if got.Count != 2 {
		t.Fatalf("自定义源不应叠加自动收录：count=%d", got.Count)
	}
}

func TestNewReadsCommunityEnv(t *testing.T) {
	t.Setenv("ELAINA_MARKET_COMMUNITY", "https://a.example/community.json, https://b.example/community.json")
	s := New(nil)
	if len(s.CommunitySources) != 2 || s.CommunitySources[0] != "https://a.example/community.json" {
		t.Fatalf("环境变量没有解析成社区源：%v", s.CommunitySources)
	}
}
