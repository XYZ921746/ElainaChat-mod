package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	"elainachat/server/internal/store"
)

func pcuiBody(action string, params map[string]any, access string) []byte {
	if params == nil {
		params = map[string]any{}
	}
	raw, _ := json.Marshal(map[string]any{"action": action, "params": params, "access": access})
	return raw
}

func postPcUi(s *Server, remoteAddr string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/agent/pcui", bytes.NewReader(body))
	req.RemoteAddr = remoteAddr
	req.Host = "127.0.0.1:4199"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:4199")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func enableScreen(t *testing.T, s *Server) {
	t.Helper()
	settings := `{"agentScreenEnabled":true}`
	if _, err := s.store.MergeAndSave(map[string]*string{store.SettingsKey: &settings}); err != nil {
		t.Fatalf("写入设置失败：%v", err)
	}
}

func TestPcUiRejectsNonLocalCaller(t *testing.T) {
	s, _ := newTestServer(t)
	enableScreen(t, s)
	rec := postPcUi(s, "192.168.1.77:51000", pcuiBody("电脑状态", nil, "full"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非本机来源应被拒绝：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["code"] != "PCUI_LOCAL_ONLY" {
		t.Errorf("应带语义码 PCUI_LOCAL_ONLY：%v", payload)
	}
}

func TestPcUiRejectsWhenAgentDisabled(t *testing.T) {
	s, _ := newTestServer(t)
	enableScreen(t, s)
	rec := postPcUi(s, "127.0.0.1:51000", pcuiBody("电脑状态", nil, "off"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("off 档应被拒绝：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["code"] != "AGENT_DISABLED" {
		t.Errorf("应带语义码 AGENT_DISABLED：%v", payload)
	}
}

func TestPcUiRequiresUserSwitch(t *testing.T) {
	s, _ := newTestServer(t)
	rec := postPcUi(s, "127.0.0.1:51000", pcuiBody("电脑状态", nil, "strict"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("开关关闭时应被拒绝：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["code"] != "PCUI_DISABLED" {
		t.Errorf("应带语义码 PCUI_DISABLED：%v", payload)
	}
	// D24：后端不写页面导航文案（设置 → …）；导航由前端按 code 生成。
	if msg, _ := payload["message"].(string); bytes.Contains([]byte(msg), []byte("设置 →")) {
		t.Errorf("后端消息不应含导航路径：%s", msg)
	}
}

func TestPcUiStatusReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("电脑屏幕操作只支持 Windows")
	}
	s, _ := newTestServer(t)
	enableScreen(t, s)
	rec := postPcUi(s, "127.0.0.1:51000", pcuiBody("电脑状态", nil, "strict"))
	if rec.Code != http.StatusOK {
		t.Fatalf("电脑状态应返回 200：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["ok"] != true {
		t.Fatalf("电脑状态应成功：%v", payload)
	}
	if text, _ := payload["text"].(string); text == "" {
		t.Errorf("电脑状态应带文字结果：%v", payload)
	}
	// 不存在的窗口必须在服务端被拒绝，不能真的操作。
	rec = postPcUi(s, "127.0.0.1:51000", pcuiBody("电脑点击", map[string]any{"window": "w:deadbeef", "x": 1, "y": 1}, "full"))
	if rec.Code != http.StatusOK {
		t.Fatalf("动作失败也应 200（ok 在 body 里）：%d %s", rec.Code, rec.Body.String())
	}
	payload = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["ok"] != false {
		t.Fatalf("不存在的窗口应失败：%v", payload)
	}
}
