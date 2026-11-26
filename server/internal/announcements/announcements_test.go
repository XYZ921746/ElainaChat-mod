package announcements

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"elainachat/server/internal/logx"
)

func TestNormalizeShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"裸数组", `[{"id":"a","title":"t","content":"c"}]`, 1},
		{"items 包裹", `{"items":[{"id":"a","title":"t","content":"c"}]}`, 1},
		{"缺字段整条丢弃", `[{"id":"a","title":"t"},{"title":"t","content":"c"},{"id":"","title":"t","content":"c"}]`, 0},
		{"非对象条目丢弃", `[1,"x",null,{"id":"a","title":"t","content":"c"}]`, 1},
		{"未知字段忽略", `[{"id":"a","title":"t","content":"c","evil":"x"}]`, 1},
	}
	for _, tc := range cases {
		items, err := Normalize([]byte(tc.raw))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(items) != tc.want {
			t.Fatalf("%s: 得到 %d 条，期望 %d", tc.name, len(items), tc.want)
		}
	}
}

func TestNormalizeActionAndDates(t *testing.T) {
	items, err := Normalize([]byte(`[{"id":"a","title":"t","content":"c","start":"2026-01-01","end":"2026-12-31","action":"market"}]`))
	if err != nil || len(items) != 1 {
		t.Fatalf("解析失败：%v %v", items, err)
	}
	item := items[0]
	if item.Action != "market" || item.Start != "2026-01-01" || item.End != "2026-12-31" {
		t.Fatalf("字段不对：%+v", item)
	}
	// 非法 action 归一成空串（页面只认 market）。
	items, _ = Normalize([]byte(`[{"id":"a","title":"t","content":"c","action":"javascript"}]`))
	if items[0].Action != "" {
		t.Fatalf("非法 action 应清空：%q", items[0].Action)
	}
}

func TestNormalizeInvalidJSON(t *testing.T) {
	if _, err := Normalize([]byte(`not json`)); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

func TestServiceMultiSourceFallback(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("应带 User-Agent")
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"a","title":"标题","content":"正文"}]}`))
	}))
	defer good.Close()

	svc := &Service{Sources: []string{bad.URL, good.URL}}
	result := svc.Get(context.Background())
	if !result.OK || len(result.Items) != 1 || result.Source != good.URL {
		t.Fatalf("应回退到第二个源：%+v", result)
	}
}

func TestServiceAllSourcesFail(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bad.Close()
	svc := &Service{Sources: []string{bad.URL}}
	result := svc.Get(context.Background())
	if result.OK {
		t.Fatalf("全失败应 ok:false：%+v", result)
	}
	if !strings.Contains(result.Message, "404") {
		t.Fatalf("错误信息应带状态码：%q", result.Message)
	}
	if result.Items == nil {
		t.Fatal("items 应是空数组而不是 null（前端直接遍历）")
	}
}

func TestServiceCachesAndFallsBackToStale(t *testing.T) {
	var hits int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			_, _ = w.Write([]byte(`[{"id":"a","title":"t","content":"c"}]`))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()

	svc := &Service{Sources: []string{upstream.URL}, TTL: 30 * time.Millisecond}
	first := svc.Get(context.Background())
	if !first.OK || first.Cached {
		t.Fatalf("首次应真实拉取：%+v", first)
	}
	// TTL 内直接吃缓存，不再打上游。
	second := svc.Get(context.Background())
	if !second.OK || !second.Cached {
		t.Fatalf("TTL 内应命中缓存：%+v", second)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("TTL 内不该再请求上游，实际 %d 次", hits)
	}
	// TTL 过后拉取失败 → 沿用上次成功结果并说明。
	time.Sleep(50 * time.Millisecond)
	third := svc.Get(context.Background())
	if !third.OK || !third.Cached || len(third.Items) != 1 {
		t.Fatalf("失败应回退到上次成功结果：%+v", third)
	}
	if !strings.Contains(third.Message, "上次成功") {
		t.Fatalf("应说明是旧结果：%q", third.Message)
	}
}

func TestServiceEmptyListIsSuccess(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer upstream.Close()
	svc := &Service{Sources: []string{upstream.URL}}
	result := svc.Get(context.Background())
	if !result.OK || len(result.Items) != 0 {
		t.Fatalf("空列表是成功而不是失败：%+v", result)
	}
}

func TestServiceBodyLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[` + strings.Repeat(`{"id":"a","title":"t","content":"c"},`, 40000) + `{"id":"b","title":"t","content":"c"}]`))
	}))
	defer upstream.Close()
	svc := &Service{Sources: []string{upstream.URL}}
	result := svc.Get(context.Background())
	if result.OK {
		t.Fatal("超过体积上限应失败")
	}
}

func TestServiceTruncatesLongContent(t *testing.T) {
	long := strings.Repeat("字", maxBodyChars+100)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"a","title":"t","content":"` + long + `"}]`))
	}))
	defer upstream.Close()
	svc := &Service{Sources: []string{upstream.URL}}
	result := svc.Get(context.Background())
	if !result.OK {
		t.Fatalf("应成功：%+v", result)
	}
	if len([]rune(result.Items[0].Content)) != maxBodyChars {
		t.Fatalf("正文应截断到 %d 字，实际 %d", maxBodyChars, len([]rune(result.Items[0].Content)))
	}
}

func TestServiceLogsSuccessOnce(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"a","title":"t","content":"c"}]`))
	}))
	defer upstream.Close()
	log := logx.Discard()
	svc := &Service{Sources: []string{upstream.URL}, TTL: 10 * time.Millisecond, Log: log}
	for i := 0; i < 3; i++ {
		if result := svc.Get(context.Background()); !result.OK {
			t.Fatalf("第 %d 次拉取应成功：%+v", i+1, result)
		}
		time.Sleep(20 * time.Millisecond)
	}
	entries := log.Query(logx.Query{Tags: []string{"Announce"}, Search: "公告拉取成功"}).Entries
	if len(entries) != 1 {
		t.Fatalf("成功日志应只记一次，实际 %d 次", len(entries))
	}
}

// 源全失败时默认视图不应出现 WARN/ERROR：失败明细必须留在 DEBUG，
// 否则每个 TTL 都会把同一条网络错误写进默认日志。
func TestServiceFailuresStayAtDebug(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer bad.Close()
	log := logx.Discard()
	svc := &Service{Sources: []string{bad.URL}, Log: log}
	if result := svc.Get(context.Background()); result.OK {
		t.Fatal("源失败时应返回 ok:false")
	}
	entries := log.Query(logx.Query{Tags: []string{"Announce"}}).Entries
	if len(entries) == 0 {
		t.Fatal("失败原因应留在 DEBUG 供排障")
	}
	for _, entry := range entries {
		if entry.Level != "DEBUG" {
			t.Fatalf("默认日志不应出现拉取失败：%s %s", entry.Level, entry.Message)
		}
	}
}
