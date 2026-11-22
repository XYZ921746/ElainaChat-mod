package market

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestService(sources ...string) *Service {
	return &Service{
		TTL:     time.Minute,
		Timeout: 2 * time.Second,
		UA:      "test",
		Sources: sources,
	}
}

func TestFetchReturnsRawAndCount(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"plugins":[{"id":"a"},{"id":"b"}]}`))
	}))
	defer upstream.Close()
	s := newTestService(upstream.URL)
	result := s.Get(context.Background(), "")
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
	result := s.Get(context.Background(), "")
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
	result := s.Get(context.Background(), "")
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
	if first := s.Get(context.Background(), ""); !first.OK {
		t.Fatalf("首次应成功")
	}
	fail = true
	time.Sleep(5 * time.Millisecond)
	stale := s.Get(context.Background(), "")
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
	if first := s.Get(context.Background(), ""); first.Count != 1 {
		t.Fatalf("内置源应有 1 个插件")
	}
	got := s.Get(context.Background(), custom.URL)
	if got.Source != custom.URL || got.Count != 2 {
		t.Fatalf("自定义源应立刻生效：source=%s count=%d", got.Source, got.Count)
	}
	// 自定义源不该污染共享缓存。
	if again := s.Get(context.Background(), ""); again.Count != 1 {
		t.Fatalf("共享缓存不该被自定义源覆盖：count=%d", again.Count)
	}
}

func TestNonJSONIsFailure(t *testing.T) {
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<!doctype html><html></html>`))
	}))
	defer html.Close()
	s := newTestService(html.URL)
	result := s.Get(context.Background(), "")
	if result.OK || !strings.Contains(result.Message, "不是合法 JSON") {
		t.Fatalf("HTML 应报非 JSON：ok=%v msg=%s", result.OK, result.Message)
	}
}
