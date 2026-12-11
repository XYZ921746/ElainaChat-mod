package external

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// QQ 官方机器人的「扫码一键创建」。
//
// 走的是 q.qq.com 门户的 lite 接口（create_bind_task / poll_bind_result），
// 不是 bot.q.qq.com 的公开 API v2 —— 后者只给了 AppID/AppSecret 鉴权与收发消息，
// 没有创建机器人的能力。这套流程是扫码后由门户把 AppID 与「加密的 AppSecret」回给客户端，
// 客户端再用创建任务时本地生成的 AES-256 密钥解出来。AstrBot 等框架用的是同一套。
//
// 为什么值得做：手动方式要求用户先去开放平台创建机器人、复制只显示一次的 AppSecret，
// 对普通用户是一道很高的门槛；扫码则一步到位。
const (
	// qqPortalHost 是扫码绑定门户的默认主机（可用环境变量覆盖，便于代理）。
	qqPortalHost = "q.qq.com"
	// qqBindCreatePath / qqBindPollPath 是门户的两个 lite 接口。
	qqBindCreatePath = "/lite/create_bind_task"
	qqBindPollPath   = "/lite/poll_bind_result"
	// 绑定任务状态：0 未开始 / 1 待确认 / 2 已完成 / 3 已过期。
	qqBindStatusNone      = 0
	qqBindStatusPending   = 1
	qqBindStatusCompleted = 2
	qqBindStatusExpired   = 3
	// qqBindPollInterval 是轮询间隔；门户侧确认通常几秒内完成。
	qqBindPollInterval = 2 * time.Second
)

// qqPortalBase 返回门户基座。允许环境变量覆盖，便于走代理或联调。
func qqPortalBase() string {
	host := strings.TrimSpace(qqPortalHost)
	if host == "" {
		host = "q.qq.com"
	}
	host = strings.TrimPrefix(host, "https://")
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimSuffix(host, "/")
	return "https://" + host
}

// qqConnectURL 是二维码里要编码的地址：手机 QQ 扫码后打开绑定确认页。
func qqConnectURL(taskID string) string {
	return qqPortalBase() + "/qqbot/openclaw/connect.html?task_id=" + url.QueryEscape(taskID) + "&_wv=2"
}

// qqBindKey 生成 32 字节随机 AES-256 密钥（base64）。
func qqBindKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

// decryptQQSecret 解开门户回的 AppSecret。
// 密文是 base64(12 字节 nonce + 密文 + 16 字节 GCM tag)，密钥是创建任务时本地生成的 32 字节。
func decryptQQSecret(encrypted, bindKey string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(bindKey))
	if err != nil {
		return "", errors.New("绑定密钥解码失败")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encrypted))
	if err != nil {
		return "", errors.New("凭证密文解码失败")
	}
	if len(key) != 32 || len(raw) <= 28 {
		return "", errors.New("凭证密文格式异常")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := raw[:12]
	tag := raw[len(raw)-16:]
	ciphertext := raw[12 : len(raw)-16]
	plain, err := gcm.Open(nil, nonce, append(append([]byte{}, ciphertext...), tag...), nil)
	if err != nil {
		return "", errors.New("凭证解密失败")
	}
	return string(plain), nil
}

// qqPortalPost 发一个门户 lite 接口请求，返回解析后的 data 对象。
func qqPortalPost(ctx context.Context, path string, payload map[string]any) (map[string]any, error) {
	blob, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, qqPortalBase()+path, bytes.NewReader(blob))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d：%s", resp.StatusCode, clip(string(body), 160))
	}
	var parsed struct {
		RetCode *int           `json:"retcode"`
		Msg     string         `json:"msg"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("响应解析失败：%v", err)
	}
	if parsed.RetCode != nil && *parsed.RetCode != 0 {
		msg := strings.TrimSpace(parsed.Msg)
		if msg == "" {
			msg = strings.TrimSpace(parsed.Message)
		}
		if msg == "" {
			msg = fmt.Sprintf("retcode %d", *parsed.RetCode)
		}
		return nil, errors.New(msg)
	}
	if parsed.Data == nil {
		return map[string]any{}, nil
	}
	return parsed.Data, nil
}

// StartLogin 发起 QQ 扫码创建机器人：建绑定任务 → 出二维码 → 后台轮询。
// 成功后把 AppID 与 AppSecret 写进配置与密钥表。
func (e *QQEngine) StartLogin(shared Config) (LoginState, error) {
	e.cancelLogin()

	key, err := qqBindKey()
	if err != nil {
		return LoginState{State: "error", Detail: "生成绑定密钥失败：" + err.Error()}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	data, err := qqPortalPost(ctx, qqBindCreatePath, map[string]any{"key": key})
	cancel()
	if err != nil {
		return LoginState{State: "error", Detail: "创建绑定任务失败：" + err.Error()}, err
	}
	taskID := strings.TrimSpace(anyText(data["task_id"]))
	if taskID == "" {
		return LoginState{State: "error", Detail: "绑定任务响应缺少 task_id"}, errors.New("缺少 task_id")
	}

	content := qqConnectURL(taskID)
	image, err := qrDataURL(content)
	if err != nil {
		return LoginState{State: "error", Detail: "二维码生成失败：" + err.Error()}, err
	}

	stop := make(chan struct{})
	e.loginMu.Lock()
	e.loginStop = stop
	e.loginKey = key
	e.loginTask = taskID
	e.login = LoginState{State: "waiting", Image: image, Detail: "请用手机 QQ 扫码创建机器人"}
	e.loginMu.Unlock()

	go e.pollLogin(taskID, key, shared, stop)
	return LoginState{State: "waiting", Image: image, Detail: "请用手机 QQ 扫码创建机器人"}, nil
}

func (e *QQEngine) cancelLogin() {
	e.loginMu.Lock()
	stop := e.loginStop
	e.loginStop = nil
	e.loginMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// pollLogin 轮询绑定结果：待确认继续，完成则写凭据并连接，过期则提示重新获取。
func (e *QQEngine) pollLogin(taskID, key string, shared Config, stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(qqBindPollInterval):
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		data, err := qqPortalPost(ctx, qqBindPollPath, map[string]any{"task_id": taskID})
		cancel()
		if err != nil {
			// 网络抖动不算失败，继续轮询。
			continue
		}
		status := anyInt(data["status"])
		switch status {
		case qqBindStatusCompleted:
			appID := strings.TrimSpace(anyText(data["bot_appid"]))
			encSecret := strings.TrimSpace(anyText(data["bot_encrypt_secret"]))
			if appID == "" || encSecret == "" {
				e.setLogin(func(l *LoginState) { l.State = "error"; l.Detail = "扫码成功但未返回完整凭据" })
				return
			}
			secret, err := decryptQQSecret(encSecret, key)
			if err != nil {
				e.setLogin(func(l *LoginState) { l.State = "error"; l.Detail = err.Error() })
				return
			}
			e.finishLogin(appID, secret, shared)
			return
		case qqBindStatusExpired:
			e.setLogin(func(l *LoginState) { l.State = "expired"; l.Detail = "二维码已过期，请重新获取" })
			return
		default:
			continue
		}
	}
}

// finishLogin 保存扫码得到的凭据并启动连接。
func (e *QQEngine) finishLogin(appID, secret string, shared Config) {
	if err := e.table.set(e.cfg.ID, secret); err != nil {
		e.log.warn("保存 QQ AppSecret 失败（本次会话仍可用）：%v", err)
	}
	e.mu.Lock()
	e.cfg.AppID = appID
	e.cfg.Enabled = true
	e.shared = shared
	e.mu.Unlock()

	e.setLogin(func(l *LoginState) {
		l.State = "confirmed"
		l.Detail = "已创建机器人：" + appID
		l.BotID = appID
		l.Image = ""
	})
	e.log.info("QQ 扫码创建机器人成功：%s", appID)

	e.mu.Lock()
	cfg := e.cfg
	e.mu.Unlock()
	cfg.Enabled = true
	cfg.AppID = appID
	e.Start(cfg, shared)
	// AppID 与启用状态要落盘：只改内存的话，重启后这条实例又变回「未填 AppID」。
	if e.onPersist != nil {
		e.onPersist(cfg)
	}
}

// anyText 把接口里的字符串/数字统一成文本。
func anyText(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case float64:
		return fmt.Sprintf("%.0f", value)
	case json.Number:
		return value.String()
	default:
		return ""
	}
}

// anyInt 把接口里的数字/数字串统一成 int。
func anyInt(v any) int {
	switch value := v.(type) {
	case float64:
		return int(value)
	case int:
		return value
	case json.Number:
		n, _ := value.Int64()
		return int(n)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(value), "%d", &n); err == nil {
			return n
		}
	}
	return 0
}
