package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// 自定义更新源允许 http：发布页链接应与源本身同协议，不能被 safeHTTPS 静默换成官方页。
func TestAppUpdateCustomSourceKeepsHTTPPage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag":"v9.9.9","url":"http://example.com/release","notes":"mock"}`))
	}))
	defer upstream.Close()

	s, _ := newTestServer(t)
	rec := doRequest(s, http.MethodGet, "/api/app/update?source="+url.QueryEscape(upstream.URL), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态 %d：%s", rec.Code, rec.Body.String())
	}
	var response struct {
		OK      bool `json:"ok"`
		Summary *struct {
			LatestTag string `json:"latestTag"`
			PageURL   string `json:"pageUrl"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.OK || response.Summary == nil {
		t.Fatalf("自定义源应返回成功摘要：%s", rec.Body.String())
	}
	if response.Summary.LatestTag != "v9.9.9" {
		t.Fatalf("版本标签错误：%q", response.Summary.LatestTag)
	}
	if response.Summary.PageURL != "http://example.com/release" {
		t.Fatalf("http 发布页被丢弃：%q", response.Summary.PageURL)
	}
}
