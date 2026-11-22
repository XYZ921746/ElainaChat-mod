package relay

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"elainachat/server/internal/logx"
)

func makeZip(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	file, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPackageMirrorsOfficialSource(t *testing.T) {
	urls := PackageMirrors("https://xyz921746.github.io/web/store/packages/pet-1.1.0.zip")
	if len(urls) < 2 {
		t.Fatalf("官方源应展开出镜像候选：%v", urls)
	}
	if urls[0] != "https://xyz921746.github.io/web/store/packages/pet-1.1.0.zip" {
		t.Fatalf("原地址应排第一：%v", urls)
	}
	if !strings.Contains(urls[1], "jsdelivr") {
		t.Fatalf("第二个应是镜像：%v", urls)
	}
	// 非官方源不猜镜像（自建源的目录结构未知）。
	custom := PackageMirrors("https://my.example/pkgs/x.zip")
	if len(custom) != 1 || custom[0] != "https://my.example/pkgs/x.zip" {
		t.Fatalf("自建源不该展开镜像：%v", custom)
	}
}

func TestDownloadPackageFromUpstream(t *testing.T) {
	payload := makeZip(t, "manifest.json", `{"id":"pet","version":"1.1.0"}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(payload)
	}))
	defer upstream.Close()

	h := New(logx.Discard())
	data, err := h.DownloadPackage(context.Background(), upstream.URL+"/store/packages/pet-1.1.0.zip", int64(len(payload)), "127.0.0.1", nil)
	if err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("内容不一致：%d vs %d 字节", len(data), len(payload))
	}
	if !zipLooksComplete(data) {
		t.Fatal("完整 zip 应通过 EOCD 检查")
	}
}

func TestDownloadPackageRejectsTruncated(t *testing.T) {
	payload := makeZip(t, "manifest.json", `{"id":"pet"}`)
	truncated := payload[:len(payload)-30] // 砍掉尾部：EOCD 丢失
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(truncated)
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	if _, err := h.DownloadPackage(context.Background(), upstream.URL+"/store/packages/x.zip", 0, "127.0.0.1", nil); err == nil {
		t.Fatal("尾部截断的包应被拒绝")
	}
}

func TestDownloadPackageHTMLErrorPage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not found</html>"))
	}))
	defer upstream.Close()
	h := New(logx.Discard())
	if _, err := h.DownloadPackage(context.Background(), upstream.URL+"/x.zip", 0, "127.0.0.1", nil); err == nil {
		t.Fatal("HTML 错误页应被 EOCD 检查拒绝")
	}
}

func TestDownloadPackageMetadataHostDenied(t *testing.T) {
	h := New(logx.Discard())
	if _, err := h.DownloadPackage(context.Background(), "https://169.254.169.254/store/packages/x.zip", 0, "127.0.0.1", nil); err == nil {
		t.Fatal("云元数据地址应被拒绝")
	}
}

func TestZipLooksComplete(t *testing.T) {
	if zipLooksComplete([]byte("not a zip")) {
		t.Fatal("非 zip 不应通过")
	}
	payload := makeZip(t, "a.txt", "x")
	if !zipLooksComplete(payload) {
		t.Fatal("合法 zip 应通过")
	}
}
