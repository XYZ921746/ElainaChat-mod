package httpapi

// GitHub 仓库直装：用户给 owner/repo，服务端读仓库根 manifest.json，
// 再从 codeload 拉源码 zip 安装。这样插件作者不必先投稿商店索引。
//
// 只接受 github.com 的两段式仓库名；manifest 与源码包都走 GitHub 固定域名，
// 不把用户输入直接拼成任意 URL（避免这条安装链变成 SSRF 跳板）。

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"elainachat/server/internal/plugin"
)

var githubRepoSegRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

const (
	repoManifestLimit   = 1 << 20
	repoManifestTimeout = 15 * time.Second
)

var errRepoManifestMissing = errors.New("仓库根目录没有 manifest.json")

// repoManifestClient 固定访问 raw.githubusercontent.com；不跟随重定向，
// 避免 Location 把请求带去别的主机。
var repoManifestClient = &http.Client{
	Timeout: repoManifestTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type repoInstallRequest struct {
	Repo string `json:"repo"`
}

// parseGitHubRepo 接受 owner/repo、github.com/owner/repo 与完整仓库 URL。
func parseGitHubRepo(raw string) (owner, repo string, err error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "", errors.New("仓库地址为空")
	}
	if strings.HasPrefix(text, "git@github.com:") {
		text = strings.TrimPrefix(text, "git@github.com:")
	}
	text = strings.TrimPrefix(text, "https://")
	text = strings.TrimPrefix(text, "http://")
	text = strings.TrimPrefix(text, "www.")
	text = strings.TrimPrefix(text, "github.com/")
	if i := strings.IndexAny(text, "?#"); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimSuffix(strings.TrimSuffix(text, "/"), ".git")
	parts := strings.Split(text, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New("仓库地址应形如 owner/repo 或 https://github.com/owner/repo")
	}
	owner, repo = parts[0], parts[1]
	if !githubRepoSegRe.MatchString(owner) || !githubRepoSegRe.MatchString(repo) {
		return "", "", errors.New("仓库地址里有不合法字符")
	}
	if strings.HasPrefix(owner, ".") || strings.HasPrefix(repo, ".") ||
		strings.Contains(owner, "..") || strings.Contains(repo, "..") {
		return "", "", errors.New("仓库地址不能以点开头或包含 ..")
	}
	return owner, repo, nil
}

func fetchRepoManifest(ctx context.Context, owner, repo string) ([]byte, error) {
	target := "https://raw.githubusercontent.com/" + owner + "/" + repo + "/HEAD/manifest.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ElainaChat-Mod/install")
	resp, err := repoManifestClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errRepoManifestMissing
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, repoManifestLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > repoManifestLimit {
		return nil, errors.New("manifest.json 超过 1MB")
	}
	return body, nil
}

// zipPluginFiles 返回剥掉单一顶层目录后的 manifest.json 与文件集合。
// GitHub 的源码 zip 都带 <repo>-<ref>/ 一层；InstallMod 也按同样规则剥，
// 两边必须用同一判断，否则会出现「校验通过、安装后 manifest 却不在根目录」。
func zipPluginFiles(data []byte) (manifestJSON []byte, files map[string]bool, err error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, errors.New("源码包不是有效的 zip")
	}
	rawNames := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		rawNames = append(rawNames, f.Name)
	}
	strip := zipSingleTopDir(rawNames)
	files = make(map[string]bool, len(rawNames))
	for _, f := range zr.File {
		rel := f.Name
		if strip {
			if i := strings.Index(rel, "/"); i >= 0 {
				rel = rel[i+1:]
			} else {
				rel = ""
			}
		}
		if rel == "" || strings.HasSuffix(rel, "/") {
			continue
		}
		files[rel] = true
		if rel != "manifest.json" || manifestJSON != nil {
			continue
		}
		rc, openErr := f.Open()
		if openErr != nil {
			return nil, nil, fmt.Errorf("读取源码包里的 manifest.json 失败：%w", openErr)
		}
		raw, readErr := io.ReadAll(io.LimitReader(rc, repoManifestLimit+1))
		rc.Close()
		if readErr != nil {
			return nil, nil, fmt.Errorf("读取源码包里的 manifest.json 失败：%w", readErr)
		}
		if len(raw) > repoManifestLimit {
			return nil, nil, errors.New("源码包里的 manifest.json 超过 1MB")
		}
		manifestJSON = raw
	}
	if manifestJSON == nil {
		return nil, nil, errors.New("源码包根目录没有 manifest.json")
	}
	return manifestJSON, files, nil
}

func zipSingleTopDir(names []string) bool {
	top := ""
	for _, name := range names {
		if strings.HasSuffix(name, "/") {
			continue
		}
		i := strings.Index(name, "/")
		if i < 0 {
			return false
		}
		first := name[:i]
		if top == "" {
			top = first
		} else if top != first {
			return false
		}
	}
	return top != ""
}

func (s *Server) handlePluginRepoInstall(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok": false, "code": "REPO_FORBIDDEN", "message": "只有本机可以安装插件",
		}, nil)
		return
	}
	var body repoInstallRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_INVALID", "message": "请求体无效",
		}, nil)
		return
	}
	owner, repo, err := parseGitHubRepo(body.Repo)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_INVALID", "message": err.Error(),
		}, nil)
		return
	}
	if s.relay == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "REPO_DOWNLOAD_DISABLED", "message": "下载服务未启用",
		}, nil)
		return
	}

	manifestRaw, err := fetchRepoManifest(r.Context(), owner, repo)
	if err != nil {
		status := http.StatusBadGateway
		errCode := "REPO_MANIFEST_FETCH_FAILED"
		if errors.Is(err, errRepoManifestMissing) {
			status = http.StatusNotFound
			errCode = "REPO_MANIFEST_MISSING"
		}
		s.log.Warnf("Mod", "读取仓库 manifest 失败 %s/%s：%v", owner, repo, err)
		writeJSON(w, status, map[string]any{
			"ok": false, "code": errCode, "message": "读取仓库 manifest 失败：" + err.Error(),
		}, nil)
		return
	}
	info, err := plugin.ParseManifestInfo(manifestRaw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_MANIFEST_INVALID", "message": err.Error(),
		}, nil)
		return
	}

	zipURL := "https://codeload.github.com/" + owner + "/" + repo + "/zip/HEAD"
	data, err := s.relay.DownloadPackage(r.Context(), zipURL, 0, r.RemoteAddr, nil)
	if err != nil {
		s.log.Warnf("Mod", "下载仓库源码包失败 %s/%s：%v", owner, repo, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "code": "REPO_DOWNLOAD_FAILED", "message": "下载仓库源码包失败：" + err.Error(),
		}, nil)
		return
	}

	zipManifest, files, err := zipPluginFiles(data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_PACKAGE_INVALID", "message": err.Error(),
		}, nil)
		return
	}
	zipInfo, err := plugin.ParseManifestInfo(zipManifest)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_PACKAGE_INVALID", "message": "源码包里的 manifest.json 无效：" + err.Error(),
		}, nil)
		return
	}
	if zipInfo.ID != info.ID {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_PACKAGE_INVALID",
			"message": "源码包里的 manifest.json 与仓库根目录的不一致（id 从 " + info.ID + " 变成 " + zipInfo.ID + "），请稍后重试",
		}, nil)
		return
	}
	if !files[zipInfo.Entry] {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_PACKAGE_INVALID",
			"message": "源码包里找不到 manifest.entry 指向的 " + zipInfo.Entry,
		}, nil)
		return
	}

	res, err := s.packages.InstallMod(data, zipInfo.ID)
	if err != nil {
		s.log.Warnf("Mod", "安装仓库插件失败 %s/%s：%v", owner, repo, err)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "REPO_INSTALL_FAILED", "message": "安装插件失败：" + err.Error(),
		}, nil)
		return
	}
	if _, _, err := s.packages.ScanMods(); err != nil {
		s.log.Warnf("Mod", "重扫插件失败：%v", err)
	}
	s.log.Infof("Mod", "已通过 GitHub 仓库安装插件：%s（%s/%s，%d 个文件）", res.ID, owner, repo, res.Files)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "id": res.ID, "name": info.Name, "version": info.Version,
		"repo": owner + "/" + repo, "files": res.Files, "skipped": res.Skip,
		"message": "已安装 " + info.Name,
	}, nil)
}
