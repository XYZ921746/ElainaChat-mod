package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// /api/mcp/test 会按请求体里的配置起子进程或发远程请求，所以它必须守住三条：
// 只给本机、远程地址过 SSRF 校验、本地命令过与 /api/agent/exec 同一条审批链。
// 这三条任缺一条，它就是「一条 POST 在宿主上起任意进程」的旁路。

func mcpTestBody(t *testing.T, server map[string]any, access string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"server": server, "access": access})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// 非本机来源一律拒绝：这是配置编辑器里的测试按钮，不是给远程客户端的能力入口。
func TestMCPTestRejectsNonLocalCaller(t *testing.T) {
	s, _ := newTestServer(t)
	body := mcpTestBody(t, map[string]any{"id": "x", "url": "https://example.com/mcp"}, "full")

	req := httptest.NewRequest(http.MethodPost, "/api/mcp/test", bytes.NewReader(body))
	// Host 用回环（通过 Host 白名单），RemoteAddr 用局域网地址：这才真正测到 LOCAL_ONLY 那一道。
	req.RemoteAddr = "192.168.1.77:51000"
	req.Host = "127.0.0.1:4199"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:4199")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("非本机来源应被拒绝：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["code"] != "LOCAL_ONLY" {
		t.Errorf("应带语义码 LOCAL_ONLY：%v", payload)
	}
}

// 远程地址必须过 SSRF 校验：否则这就是一个「内网/元数据地址探测器」，
// 而且上游响应体会被塞进错误消息回给调用方。
func TestMCPTestRejectsInternalTarget(t *testing.T) {
	s, _ := newTestServer(t)
	body := mcpTestBody(t, map[string]any{"id": "x", "url": "http://169.254.169.254/latest/meta-data"}, "full")

	req := httptest.NewRequest(http.MethodPost, "/api/mcp/test", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:51000"
	req.Host = "127.0.0.1:4199"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:4199")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)

	// 元数据地址任何来源都拒（本机来源也一样）：它只可能是拿本机凭据的跳板。
	// 目标校验不通过时回 400 + 语义码，而不是静默去连。
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("元数据地址应被目标校验拒绝（400）：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	if payload["code"] != "MCP_TARGET_REJECTED" {
		t.Errorf("应带语义码 MCP_TARGET_REJECTED：%v", payload)
	}
}

// 本地命令等于在宿主上起进程：危险命令必须回 needApproval，不能直接跑。
// 不判这一下，{"command":"powershell","args":["-c","…"]} 就绕过了 pccmd 的全部判定。
func TestMCPTestDangerousCommandNeedsApproval(t *testing.T) {
	s, _ := newTestServer(t)
	// rm -rf 属于 dangerousTarget 一类：删除类命令在 pccmd 里是明确的高危。
	body := mcpTestBody(t, map[string]any{
		"id": "x", "command": "sh", "args": []any{"-c", "rm -rf /tmp/whatever"},
	}, "strict")

	rec := doRequest(s, http.MethodPost, "/api/mcp/test", body)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("危险命令首拍应要求确认（403）：%d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是 JSON：%s", rec.Body.String())
	}
	if payload["needApproval"] != true {
		t.Fatalf("应标记 needApproval：%v", payload)
	}
	if payload["code"] != "MCP_COMMAND_NEEDS_APPROVAL" {
		t.Errorf("应带语义码 MCP_COMMAND_NEEDS_APPROVAL：%v", payload)
	}
	if token, _ := payload["approvalToken"].(string); token == "" {
		t.Fatalf("应下发审批令牌：%v", payload)
	}
}

// 安全命令不该被要求确认：否则「测试连接」这个按钮每次都弹框，用户会习惯性点确定。
func TestMCPTestSafeCommandNotGated(t *testing.T) {
	s, _ := newTestServer(t)
	body := mcpTestBody(t, map[string]any{
		"id": "x", "command": "npx", "args": []any{"-y", "@modelcontextprotocol/server-filesystem"},
	}, "strict")

	rec := doRequest(s, http.MethodPost, "/api/mcp/test", body)
	if rec.Code == http.StatusForbidden {
		var payload map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &payload)
		if payload["needApproval"] == true {
			t.Fatalf("安全命令不该被要求确认：%s", rec.Body.String())
		}
	}
}
