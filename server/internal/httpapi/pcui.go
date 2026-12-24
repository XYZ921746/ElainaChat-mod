package httpapi

import (
	"encoding/json"
	"net/http"

	"elainachat/server/internal/activity"
	"elainachat/server/internal/pcui"
	"elainachat/server/internal/store"
)

// pcuiDenyReason：屏幕操作能看到整台电脑的画面、能控制任意窗口的鼠标键盘，所以只认本机；
// 档位 off 时整块关闭。返回 (码, 文案)：码给页面选措辞，文案同时会进模型上下文。
func (s *Server) pcuiDenyReason(r *http.Request, access string) (string, string) {
	if !isLocal(r) {
		return "PCUI_LOCAL_ONLY", "只有本机能用电脑屏幕操作（能看到整台电脑的画面并控制鼠标键盘）"
	}
	if access == "off" {
		return "AGENT_DISABLED", "AI 的电脑操作已在设置里关闭（「AI 权限 → 关闭」）"
	}
	return "", ""
}

// pcuiEnabledByUser 服务端必须自己读设置（前端可被绕过），读不到一律当关闭。
func (s *Server) pcuiEnabledByUser() bool {
	data, err := s.store.Load()
	if err != nil {
		return false
	}
	var settings map[string]any
	if json.Unmarshal([]byte(data[store.SettingsKey]), &settings) != nil {
		return false
	}
	enabled, _ := settings["agentScreenEnabled"].(bool)
	return enabled
}

func (s *Server) handleAgentPcUi(w http.ResponseWriter, r *http.Request) {
	body, err := readJSON(r, 64*1024)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "请求体无效"}, nil)
		return
	}
	accessParam, _ := body["access"].(string)
	if accessParam == "" {
		accessParam, _ = body["permission"].(string)
	}
	access := s.mcpAccess(accessParam)
	if code, deny := s.pcuiDenyReason(r, access); deny != "" {
		payload := map[string]any{"ok": false, "message": deny}
		if code != "" {
			payload["code"] = code
		}
		writeJSON(w, http.StatusForbidden, payload, nil)
		return
	}
	if !s.pcuiEnabledByUser() {
		// 导航路径由前端按 code 生成（D24）；这里只留原因，供模型上下文与日志辨认。
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":      false,
			"code":    "PCUI_DISABLED",
			"message": "电脑屏幕操作没有打开：用户没有在设置里开启「允许依蕾娜操作电脑」。",
		}, nil)
		return
	}
	action := stringField(body, "action")
	params, _ := body["params"].(map[string]any)
	result := pcui.Run(action, params)
	// 一律 200：ok 在 body 里。动作失败的原因要原样进模型上下文，4xx/5xx 会让前端当成服务端坏了。
	writeJSON(w, http.StatusOK, result, nil)
}

// handleAgentActivity 是只读的「电脑在干什么」。这是隐私数据，但路由已过鉴权闸门：
// 密码就是这道门（已登录的局域网设备也能读）。
func (s *Server) handleAgentActivity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	access := s.mcpAccess(firstNonEmpty(q.Get("access"), q.Get("permission")))
	if access == "off" {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":            false,
			"agentDisabled": true,
			"code":          "AGENT_DISABLED",
			"message": "AI 的电脑操作已在设置里关闭（「AI 权限 → 关闭」）。" +
				"需要时请在「设置 → 能力 → AI 权限」里改回某一档。",
		}, nil)
		return
	}
	force := q.Get("force") == "1"
	writeJSON(w, http.StatusOK, activity.SummaryCached(force), nil)
}
