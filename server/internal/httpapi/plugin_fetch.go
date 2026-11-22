package httpapi

// 插件包「下载并安装」：服务端直接从官方索引/镜像取包、校验 zip、就地安装。
// 之前这条链是「浏览器分片下载 → 拼 Blob → 再 POST 上传」，包体积两次穿过页面；
// 搬到这里后页面只发一个包地址，下载、换源、完整性检查都在服务端完成。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
)

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type fetchInstallRequest struct {
	URL       string `json:"url"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
}

func (s *Server) handlePluginFetchInstall(w http.ResponseWriter, r *http.Request) {
	if !isLocal(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "message": "只有本机可以安装插件"}, nil)
		return
	}
	var body fetchInstallRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "请求体无效"}, nil)
		return
	}
	target := strings.TrimSpace(body.URL)
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "缺少包地址"}, nil)
		return
	}
	if !strings.HasPrefix(strings.ToLower(target), "https://") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "包地址必须是 https"}, nil)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = target[strings.LastIndex(target, "/")+1:]
		if i := strings.IndexAny(name, "?#"); i >= 0 {
			name = name[:i]
		}
	}
	// 名字先拒绝路径成分再净化：先净化会把 ../../hack.zip 静默改成 hack 并安装成功。
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "插件名不能包含路径成分（/ \\ ..）"}, nil)
		return
	}
	id := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, ".zip"), ".ZIP"), ".Zip")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "缺少插件名"}, nil)
		return
	}
	if s.relay == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"ok": false, "message": "下载服务未启用"}, nil)
		return
	}
	data, err := s.relay.DownloadPackage(r.Context(), target, body.SizeBytes, r.RemoteAddr, nil)
	if err != nil {
		s.log.Warnf("Mod", "下载插件包失败 %s：%v", target, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "message": "下载插件包失败：" + err.Error()}, nil)
		return
	}
	res, err := s.packages.InstallMod(data, id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": err.Error()}, nil)
		return
	}
	if _, _, err := s.packages.ScanMods(); err != nil {
		s.log.Warnf("Mod", "重扫插件失败：%v", err)
	}
	s.log.Infof("Mod", "已通过服务端下载安装插件：%s（%d 个文件，跳过 %d 个，%d 字节）",
		res.ID, res.Files, res.Skip, len(data))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "id": res.ID, "files": res.Files, "skipped": res.Skip,
		"bytes": len(data), "digest": digestOf(data),
		"message": "已安装 " + res.ID,
	}, nil)
}
