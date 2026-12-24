package httpapi

// 密钥表不再下发给页面：页面只需要「哪些 ref 已配置」的存在表，
// 凭据由服务端按 keyRef 从密钥表 / 内存覆盖层取。
// 这里提供三个入口：
//   - GET  /api/secrets/status  只回布尔存在表
//   - POST /api/secrets/set     单条 / 部分更新（页面填了新 Key 或清空）
//   - POST /api/secrets/promote 旧平铺 Key 搬到 provider:<id>（不经过页面取值）
// 全量 /api/secrets 仍保留给 APK 原生层：Keystore 的整份快照一次同步进内存覆盖层。

import (
	"encoding/json"
	"net/http"
	"strings"

	"elainachat/server/internal/store"
)

// applySecretRefs 把 refs 写进覆盖层：replace=true 是全量快照（APK 原生同步），
// 否则只更新提到的 ref。空值是显式清空：覆盖层留墓碑挡住磁盘回落，并同步清磁盘。
// 非空值在桌面端持久化到磁盘；服务模式（APK）不落盘 —— Keystore 才是那边的权威。
func (s *Server) applySecretRefs(refs map[string]string, replace bool) error {
	if len(refs) == 0 {
		return nil
	}
	if replace && s.serviceMode {
		// 外部接口的凭据由服务端扫码流程写入，Keystore 的整份快照里可能还没有它。
		// 全量替换不能把它当成“页面删除了”，否则扫码后一次页面刷新就会丢。
		if _, ok := refs["setting:"+externalSecretsKey]; !ok {
			existing := strings.TrimSpace(s.secrets.Get("setting:" + externalSecretsKey))
			if existing == "" {
				existing = strings.TrimSpace(s.store.SecretForRef("setting:" + externalSecretsKey))
			}
			if existing != "" {
				refs["setting:"+externalSecretsKey] = existing
			}
		}
	}
	if replace {
		s.secrets.Replace(refs)
	} else {
		for ref, value := range refs {
			if strings.TrimSpace(value) == "" {
				s.secrets.Tombstone(ref)
			} else {
				s.secrets.Set(ref, value)
			}
		}
	}
	var cleared []string
	nonEmpty := map[string]string{}
	for ref, value := range refs {
		if strings.TrimSpace(value) == "" {
			cleared = append(cleared, ref)
			continue
		}
		nonEmpty[ref] = value
	}
	if len(cleared) > 0 {
		if err := s.store.ClearSecretRefs(cleared); err != nil {
			s.log.Warnf("Secrets", "清除已删除的密钥条目失败（下次同步重试）：%v", err)
		}
	}
	if len(nonEmpty) > 0 && !s.serviceMode {
		return s.store.SetSecretRefs(nonEmpty)
	}
	return nil
}

// applyLegacySecretsPatch 接住旧页面的整份密钥表补丁：老前端仍走 /api/store 写密钥，
// 这里把它转成 keyRef 增量后从 patch 里摘掉，避免明文重新落回 store.json。
func (s *Server) applyLegacySecretsPatch(raw *string) {
	if raw == nil {
		return
	}
	var table map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(*raw)), &table) != nil {
		return
	}
	if err := s.applySecretRefs(store.ParseSecretRefs(table), false); err != nil {
		s.log.Warnf("Secrets", "旧版密钥补丁转存失败：%v", err)
	}
}

func (s *Server) handleSecretsStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"present": s.store.SecretStatus(s.secrets),
	}, nil)
}

func (s *Server) handleSecretsSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Secrets map[string]any `json:"secrets"`
	}
	if err := readJSONInto(r, 1<<20, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":      false,
			"code":    "SECRET_SYNC_INVALID",
			"message": "密钥同步请求体无效",
		}, nil)
		return
	}
	refs := store.ParseSecretRefs(body.Secrets)
	if err := s.applySecretRefs(refs, false); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":      false,
			"code":    "SECRET_PERSIST_FAILED",
			"message": "密钥保存失败（本次会话仍可用，重启后可能丢失）：" + err.Error(),
		}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"present": s.store.SecretStatus(s.secrets),
	}, nil)
}

func validSecretRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if strings.HasPrefix(ref, "provider:") {
		return strings.TrimSpace(strings.TrimPrefix(ref, "provider:")) != ""
	}
	if strings.HasPrefix(ref, "setting:") {
		return strings.TrimSpace(strings.TrimPrefix(ref, "setting:")) != ""
	}
	return false
}

func (s *Server) handleSecretsPromote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		From        string `json:"from"`
		To          string `json:"to"`
		ClearSource bool   `json:"clearSource"`
	}
	if err := readJSONInto(r, 1<<16, &body); err != nil || !validSecretRef(body.From) || !validSecretRef(body.To) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":      false,
			"code":    "SECRET_REF_INVALID",
			"message": "密钥迁移请求体无效",
		}, nil)
		return
	}
	value := strings.TrimSpace(s.store.SecretResolver(s.secrets)(body.From))
	if value == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok":      false,
			"code":    "SECRET_NOT_FOUND",
			"message": "源密钥不存在",
		}, nil)
		return
	}
	refs := map[string]string{body.To: value}
	if body.ClearSource && body.From != body.To {
		refs[body.From] = ""
	}
	if err := s.applySecretRefs(refs, false); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":      false,
			"code":    "SECRET_PERSIST_FAILED",
			"message": "密钥迁移保存失败：" + err.Error(),
		}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"present": s.store.SecretStatus(s.secrets),
	}, nil)
}
