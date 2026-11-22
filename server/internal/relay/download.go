package relay

// 插件包下载：原本在页面侧（download.js）做镜像回退 + 分片并发 + 完整性快检。
// 搬到服务端后：不受浏览器 CORS/Range 限制（跨域响应读不到 Content-Range 时前端只能退回单流），
// 可以用连接池、把「下载 + 校验 + 安装」收进一次请求，并且换源逻辑只有一份。
//
// 安全边界与 /api/relay 一致：只允许 https 且拒绝云元数据地址；镜像候选按包名推导，
// 不接受调用方给的任意 URL 列表（否则就成了可配置的 SSRF 跳板）。

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const packageDownloadMax = 200 << 20 // 与插件上传上限一致

var (
	// 官方索引域名与镜像：只认这两个源下的 store/packages/（自建源猜不出镜像路径）。
	packageSourceRe = regexp.MustCompile(`(?i)^https://(?:xyz921746\.github\.io/web|cdn\.jsdelivr\.net/gh/XYZ921746/web@main)/store/packages/([^/?#]+\.zip)(?:\?[^#]*)?$`)
	packageMirrors  = []string{
		"https://xyz921746.github.io/web",
		"https://gcore.jsdelivr.net/gh/XYZ921746/web@main",
		"https://testingcf.jsdelivr.net/gh/XYZ921746/web@main",
	}
)

// PackageMirrors 返回同一包的候选地址（原地址 → 镜像），去重保序。
func PackageMirrors(raw string) []string {
	match := packageSourceRe.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return []string{raw}
	}
	file := match[1]
	out := make([]string, 0, len(packageMirrors))
	seen := map[string]bool{}
	for _, base := range packageMirrors {
		u := base + "/store/packages/" + file
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// DownloadPackage 逐个源尝试，全部失败返回最后一个错误。
// remoteAddr 是触发下载的 HTTP 客户端来源（r.RemoteAddr）：包地址可能来自请求体，
// 公网来源不允许借下载跳板打内网 —— 与代理端点同口径；空值按本机处理（后台任务）。
// onProgress 只在有实际进展时调用（跨源重试会把进度归零）。
func (h *Handler) DownloadPackage(ctx context.Context, rawURL string, sizeHint int64, remoteAddr string, onProgress func(got, total int64)) ([]byte, error) {
	remote := strings.TrimSpace(remoteAddr)
	if remote == "" {
		remote = "127.0.0.1"
	}
	var lastErr error
	for _, candidate := range PackageMirrors(rawURL) {
		target, allowInternal, status, message := h.resolveTarget(ctx, candidate, remote)
		if status != 0 {
			lastErr = errors.New(message)
			continue
		}
		data, err := h.downloadOne(ctx, target, allowInternal, sizeHint, onProgress)
		if err != nil {
			lastErr = err
			if onProgress != nil {
				onProgress(0, 0)
			}
			continue
		}
		if !zipLooksComplete(data) {
			lastErr = errors.New("下载结果不完整（zip 尾部缺失）")
			if onProgress != nil {
				onProgress(0, 0)
			}
			continue
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("下载失败")
	}
	return nil, lastErr
}

func (h *Handler) downloadOne(ctx context.Context, target *url.URL, allowInternal bool, sizeHint int64, onProgress func(got, total int64)) ([]byte, error) {
	timeout := 120 * time.Second
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := newClient(allowInternal, false, timeout)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = sizeHint
	}
	buf := bytes.NewBuffer(make([]byte, 0, 1<<20))
	chunk := make([]byte, 64*1024)
	var got int64
	for {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			got += int64(n)
			if got > packageDownloadMax {
				return nil, errors.New("包体积超过上限")
			}
			buf.Write(chunk[:n])
			if onProgress != nil {
				onProgress(got, total)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}
	return buf.Bytes(), nil
}

// zipLooksComplete 在尾部 64KB 内找 EOCD 签名：索引声明体积偏小时会拼出尾部截断的包，
// 当场发现就换源，不把坏字节交给解压才发现。
func zipLooksComplete(data []byte) bool {
	tail := data
	if len(tail) > 65536 {
		tail = tail[len(tail)-65536:]
	}
	for i := len(tail) - 22; i >= 0; i-- {
		if tail[i] == 0x50 && tail[i+1] == 0x4b && tail[i+2] == 0x05 && tail[i+3] == 0x06 {
			return true
		}
	}
	return false
}

// PackageDigest 是包的 sha256（十六进制），供页面显示/校验。
func PackageDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// zipEntryCount 仅用于诊断日志：确认拿到的确实是 zip 而不是 HTML 错误页。
func zipEntryCount(data []byte) int {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return -1
	}
	return len(reader.File)
}
