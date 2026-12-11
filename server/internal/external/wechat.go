package external

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 微信 iLink（ClawBot）协议常量。
//
// 与 OneBot 的差别：iLink 是 HTTP/JSON + 长轮询，不是 WebSocket，也不需要公网地址 ——
// 扫码登录后全部是出站请求，本机就能跑。登录得到的 bot_token 是凭据，走密钥表。
const (
	// wechatBotTokenSecret 是 bot_token 在密钥表里的名字。
	wechatBotTokenSecret = "wechatBotToken"
	// wechatDefaultBaseURL 是 iLink 业务 API 的默认基座；扫码确认后服务端可能回别的 baseurl。
	wechatDefaultBaseURL = "https://ilinkai.weixin.qq.com"
	// wechatChannelVersion 是 base_info.channel_version 的取值。
	wechatChannelVersion = "1.0.0"
	// wechatPollTimeout 是 getupdates 长轮询的客户端超时；服务端会挂住约 35 秒。
	wechatPollTimeout = 45 * time.Second
	// wechatSendTimeout 是发消息与其它短请求的超时。
	wechatSendTimeout = 15 * time.Second
	// wechatMaxTextChunk 是单条消息的最大字符数，超出分片发送。
	wechatMaxTextChunk = 2000
	// wechatExpiredCode 表示会话过期，需要重新扫码。
	wechatExpiredCode = -14
)

// SecretStore 是本包写凭据的最小接口。由 httpapi 装配，落到密钥表；
// bot_token 这类登录产物与用户填的 AppSecret 都走它，不落进设置包与备份。
type SecretStore interface {
	Get(ref string) string
	Set(ref string, value string) error
	Clear(ref string) error
}

// WeChatEngine 是微信 iLink 的连接持有者：扫码登录 → 长轮询 → 回复。
type WeChatEngine struct {
	log     Logger
	model   ModelFunc
	history *historyStore
	secrets SecretStore
	table   secretTable
	status  statusBox
	// onPersist 在登录改写实例字段后回调，让新值落盘（否则重启即丢）。
	onPersist func(Instance)

	mu       sync.Mutex
	cfg      Instance
	shared   Config
	cancel   context.CancelFunc
	running  bool
	baseURL  string
	botToken string
	botID    string
	cursor   string
	// contextTokens 按用户保存回复锚点：sendmessage 必须回传入站消息里的 token。
	contextTokens map[string]string

	loginMu   sync.Mutex
	login     LoginState
	loginStop chan struct{}
}

func newWeChatEngine(log Logger, model ModelFunc, history *historyStore, secrets SecretStore) *WeChatEngine {
	return &WeChatEngine{
		log:           log,
		model:         model,
		history:       history,
		secrets:       secrets,
		table:         secretTable{store: secrets},
		status:        statusBox{s: Status{State: StateStopped, Detail: "未启动"}},
		contextTokens: make(map[string]string),
		login:         LoginState{State: "idle"},
	}
}

// Status 返回当前状态快照。
func (e *WeChatEngine) Status() Status { return e.status.get() }

// Login 返回当前扫码登录进度。
func (e *WeChatEngine) Login() LoginState {
	e.loginMu.Lock()
	defer e.loginMu.Unlock()
	return e.login
}

func (e *WeChatEngine) setLogin(fn func(*LoginState)) {
	e.loginMu.Lock()
	fn(&e.login)
	e.loginMu.Unlock()
}

// Start 按给定配置启动。已登录（密钥表有 bot_token）就直接进长轮询；
// 没有凭据时只置为「需要扫码」，不自动开始轮询。
func (e *WeChatEngine) Start(cfg Instance, shared Config) {
	e.mu.Lock()
	oldCancel := e.cancel
	e.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	e.waitStopped(3 * time.Second)

	e.mu.Lock()
	e.cfg = cfg
	e.shared = shared
	e.baseURL = cfg.BaseURL
	if e.baseURL == "" {
		e.baseURL = wechatDefaultBaseURL
	}
	if e.secrets != nil {
		e.botToken = e.table.get(cfg.ID)
	}
	if !cfg.Enabled {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateStopped
			s.Detail = "已关闭"
			s.Since = nowMillis()
		})
		return
	}
	if !ValidBaseURL(e.baseURL) {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = "服务地址无效：需要 http:// 或 https:// 开头"
			s.LastError = s.Detail
			s.Since = nowMillis()
		})
		return
	}
	if e.botToken == "" {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = "未登录：请扫码登录微信"
			s.Since = nowMillis()
		})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.running = true
	baseURL := e.baseURL
	token := e.botToken
	botID := e.botID
	if botID == "" {
		botID = cfg.BotID
	}
	e.mu.Unlock()

	e.status.set(func(s *Status) {
		s.State = StateConnecting
		s.Detail = "正在连接"
		s.SelfID = botID
		s.Since = nowMillis()
	})
	go e.run(ctx, baseURL, token)
}

// Stop 停止长轮询。
func (e *WeChatEngine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.running = false
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.status.set(func(s *Status) {
		s.State = StateStopped
		s.Detail = "已停止"
		s.Since = nowMillis()
	})
}

// Logout 清掉登录凭据并停止。用户「退出登录 / 换号」时用。
func (e *WeChatEngine) Logout() {
	e.Stop()
	e.mu.Lock()
	e.botToken = ""
	e.botID = ""
	e.cursor = ""
	e.contextTokens = make(map[string]string)
	e.mu.Unlock()
	if e.secrets != nil {
		_ = e.table.clear(e.cfg.ID)
	}
	e.setLogin(func(l *LoginState) {
		*l = LoginState{State: "idle"}
	})
	e.status.set(func(s *Status) {
		s.State = StateStopped
		s.Detail = "已退出登录"
		s.SelfID = ""
		s.Since = nowMillis()
	})
}

func (e *WeChatEngine) waitStopped(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		running := e.running
		e.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// run 是长轮询主循环：请求 getupdates → 处理消息 → 推进游标，直到 ctx 取消或会话过期。
func (e *WeChatEngine) run(ctx context.Context, baseURL, token string) {
	backoff := reconnectBase
	reconnects := int64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		e.mu.Lock()
		cursor := e.cursor
		e.mu.Unlock()

		msgs, nextCursor, err := e.getUpdates(ctx, baseURL, token, cursor)
		if err != nil {
			if errors.Is(err, errWeChatExpired) {
				e.handleExpired()
				return
			}
			if ctx.Err() != nil {
				return
			}
			reconnects++
			e.status.set(func(s *Status) {
				s.State = StateError
				s.Detail = fmt.Sprintf("拉取消息失败：%s（%s 后重试）", err.Error(), backoff)
				s.LastError = err.Error()
				s.Since = nowMillis()
				s.Reconnects = reconnects
			})
			e.log.warn("微信拉取消息失败：%v（%s 后重试）", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		backoff = reconnectBase
		e.mu.Lock()
		if nextCursor != "" {
			e.cursor = nextCursor
		}
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateConnected
			s.Detail = "已连接"
			s.Since = nowMillis()
			s.LastError = ""
			s.Reconnects = reconnects
		})

		for _, msg := range msgs {
			e.handleMessage(ctx, baseURL, token, msg)
		}
	}
}

// errWeChatExpired 表示会话过期（服务端回 -14），需要重新扫码。
var errWeChatExpired = errors.New("微信登录已过期")

// wechatMessage 是 getupdates 返回的一条消息的最小投影。
type wechatMessage struct {
	MessageID    int64  `json:"message_id"`
	FromUserID   string `json:"from_user_id"`
	ToUserID     string `json:"to_user_id"`
	GroupID      string `json:"group_id"`
	MessageType  int    `json:"message_type"` // 1=USER 2=BOT
	MessageState int    `json:"message_state"`
	ContextToken string `json:"context_token"`
	ItemList     []struct {
		Type     int `json:"type"` // 1=TEXT
		TextItem *struct {
			Text string `json:"text"`
		} `json:"text_item"`
	} `json:"item_list"`
}

// text 抽消息里的纯文本：只取 TEXT 段，图片/语音/文件不参与。
func (m wechatMessage) text() string {
	var b strings.Builder
	for _, item := range m.ItemList {
		if item.Type != 1 || item.TextItem == nil {
			continue
		}
		b.WriteString(item.TextItem.Text)
	}
	return strings.TrimSpace(b.String())
}

// getUpdates 发一次长轮询。返回本批消息与新游标。
func (e *WeChatEngine) getUpdates(ctx context.Context, baseURL, token, cursor string) ([]wechatMessage, string, error) {
	body := map[string]any{
		"base_info":      map[string]any{"channel_version": wechatChannelVersion},
		"get_updates_buf": cursor,
	}
	var resp struct {
		GetUpdatesBuf string          `json:"get_updates_buf"`
		Msgs          []wechatMessage `json:"msgs"`
		Ret           int             `json:"ret"`
		Errcode       int             `json:"errcode"`
		Errmsg        string          `json:"errmsg"`
	}
	client := &http.Client{Timeout: wechatPollTimeout}
	if err := e.postJSON(ctx, client, baseURL, "/ilink/bot/getupdates", token, body, &resp); err != nil {
		return nil, "", err
	}
	if resp.Ret == wechatExpiredCode || resp.Errcode == wechatExpiredCode {
		return nil, "", errWeChatExpired
	}
	if resp.Ret != 0 {
		msg := strings.TrimSpace(resp.Errmsg)
		if msg == "" {
			msg = fmt.Sprintf("ret %d", resp.Ret)
		}
		return nil, "", errors.New(msg)
	}
	return resp.Msgs, resp.GetUpdatesBuf, nil
}

// handleExpired 处理会话过期：清凭据、置状态、提示重新扫码。
func (e *WeChatEngine) handleExpired() {
	e.mu.Lock()
	e.botToken = ""
	e.cursor = ""
	e.contextTokens = make(map[string]string)
	e.running = false
	e.mu.Unlock()
	if e.secrets != nil {
		_ = e.table.clear(e.cfg.ID)
	}
	e.status.set(func(s *Status) {
		s.State = StateError
		s.Detail = "登录已过期，请重新扫码登录"
		s.LastError = "session expired"
		s.Since = nowMillis()
	})
	e.log.warn("微信登录已过期，需要重新扫码")
}

// handleMessage 处理一条入站消息。
func (e *WeChatEngine) handleMessage(ctx context.Context, baseURL, token string, msg wechatMessage) {
	// 只处理用户发来的消息：BOT 自己发的不处理，否则会自问自答。
	if msg.MessageType == 2 {
		return
	}
	text := msg.text()
	if text == "" {
		return
	}

	e.mu.Lock()
	shared := e.shared
	instID := e.cfg.ID
	e.mu.Unlock()

	isGroup := strings.TrimSpace(msg.GroupID) != ""
	if isGroup && shared.Trigger != "all" {
		// iLink 的群消息里没有结构化的 @ 标记，这里不做 @ 判定，
		// 默认只回私聊；群聊需要显式打开「所有消息都回」。
		return
	}

	// 带实例 id：两条微信实例可以是同一个用户的两个机器人，历史不能互相串。
	convKey := "wechat:" + instID + ":private:" + msg.FromUserID
	if isGroup {
		convKey = "wechat:" + instID + ":group:" + msg.GroupID
	}
	if msg.ContextToken != "" {
		e.mu.Lock()
		e.contextTokens[convKey] = msg.ContextToken
		e.mu.Unlock()
	}

	if e.model == nil {
		e.log.info("收到微信消息（未配置模型，不回复）：%s", clip(text, 120))
		return
	}

	systemPrompt := buildSystemPrompt(shared, "微信", isGroup, "")
	history := e.history.snapshot(convKey)

	replyCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	reply, err := e.model(replyCtx, systemPrompt, history, text)
	if err != nil {
		e.log.warn("生成回复失败（%s）：%v", convKey, err)
		return
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return
	}

	e.history.append(convKey, "user", text, shared.MaxContext)
	e.history.append(convKey, "assistant", reply, shared.MaxContext)

	out := reply
	if shared.ReplyPrefix != "" {
		out = shared.ReplyPrefix + reply
	}
	if err := e.sendText(ctx, baseURL, token, msg, convKey, out); err != nil {
		e.log.warn("发送微信回复失败（%s）：%v", convKey, err)
		return
	}
	e.status.set(func(s *Status) { s.Messages++ })
	e.log.info("已回复 %s：%s", convKey, clip(reply, 120))
}

// sendText 发一条文本回复。长文本按 2000 字符分片，每片单独一次 sendmessage。
func (e *WeChatEngine) sendText(ctx context.Context, baseURL, token string, in wechatMessage, convKey, text string) error {
	e.mu.Lock()
	contextToken := e.contextTokens[convKey]
	e.mu.Unlock()
	if contextToken == "" {
		contextToken = in.ContextToken
	}
	if contextToken == "" {
		return errors.New("缺少 context_token，无法回复")
	}

	toUser := in.FromUserID
	if strings.TrimSpace(in.GroupID) != "" {
		toUser = in.GroupID
	}
	client := &http.Client{Timeout: wechatSendTimeout}
	for _, chunk := range splitRunes(text, wechatMaxTextChunk) {
		body := map[string]any{
			"base_info": map[string]any{"channel_version": wechatChannelVersion},
			"msg": map[string]any{
				"from_user_id":   "",
				"to_user_id":     toUser,
				"client_id":      newClientID(),
				"message_type":   2, // BOT
				"message_state":  2, // FINISH
				"context_token":  contextToken,
				"item_list": []map[string]any{
					{"type": 1, "text_item": map[string]any{"text": chunk}},
				},
			},
		}
		var resp struct {
			Ret     int    `json:"ret"`
			Errcode int    `json:"errcode"`
			Errmsg  string `json:"errmsg"`
		}
		if err := e.postJSON(ctx, client, baseURL, "/ilink/bot/sendmessage", token, body, &resp); err != nil {
			return err
		}
		if resp.Ret == wechatExpiredCode || resp.Errcode == wechatExpiredCode {
			return errWeChatExpired
		}
		if resp.Ret != 0 {
			msg := strings.TrimSpace(resp.Errmsg)
			if msg == "" {
				msg = fmt.Sprintf("ret %d", resp.Ret)
			}
			return errors.New(msg)
		}
	}
	return nil
}

// postJSON 发一个带 iLink 鉴权头的 POST。鉴权头是三个：AuthorizationType、Bearer token、X-WECHAT-UIN。
func (e *WeChatEngine) postJSON(ctx context.Context, client *http.Client, baseURL, path, token string, body any, out any) error {
	blob, err := json.Marshal(body)
	if err != nil {
		return err
	}
	target := strings.TrimRight(baseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(blob))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-WECHAT-UIN", wechatUIN())
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, clip(string(data), 200))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("响应解析失败：%v", err)
		}
	}
	return nil
}

// wechatUIN 生成 X-WECHAT-UIN：随机 uint32 的十进制串再做 base64。
func wechatUIN() string {
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	n := binary.BigEndian.Uint32(buf[:])
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%d", n)))
}

// newClientID 生成全局唯一的 client_id（前缀 + 毫秒时间戳 + 随机后缀）。
func newClientID() string {
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("elaina-wechat:%d-%x", time.Now().UnixMilli(), buf)
}

// splitRunes 按 rune 数量切分字符串（不切断多字节字符）。
func splitRunes(text string, max int) []string {
	if max <= 0 {
		return []string{text}
	}
	runes := []rune(text)
	if len(runes) <= max {
		return []string{text}
	}
	var out []string
	for len(runes) > max {
		out = append(out, string(runes[:max]))
		runes = runes[max:]
	}
	if len(runes) > 0 {
		out = append(out, string(runes))
	}
	return out
}

// StartLogin 发起扫码登录：取二维码，后台轮询状态直到确认/过期/取消。
// 返回二维码 data URL 供页面显示。重复调用会先取消上一次登录。
// shared 是当前共用设置，登录成功后按它启动连接。
func (e *WeChatEngine) StartLogin(shared Config) (LoginState, error) {
	e.cancelLogin()

	e.mu.Lock()
	baseURL := e.cfg.BaseURL
	if baseURL == "" {
		baseURL = wechatDefaultBaseURL
	}
	e.mu.Unlock()

	qrContent, pollToken, err := e.fetchQRCode(baseURL)
	if err != nil {
		return LoginState{State: "error", Detail: "获取二维码失败：" + err.Error()}, err
	}
	image, err := qrDataURL(qrContent)
	if err != nil {
		return LoginState{State: "error", Detail: "二维码生成失败：" + err.Error()}, err
	}

	stop := make(chan struct{})
	e.loginMu.Lock()
	e.loginStop = stop
	e.login = LoginState{State: "waiting", Image: image, Detail: "请用微信扫码"}
	e.loginMu.Unlock()

	go e.pollLogin(baseURL, pollToken, shared, stop)
	return LoginState{State: "waiting", Image: image, Detail: "请用微信扫码"}, nil
}

func (e *WeChatEngine) cancelLogin() {
	e.loginMu.Lock()
	stop := e.loginStop
	e.loginStop = nil
	e.loginMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

// fetchQRCode 取登录二维码，返回要编码进二维码的内容与轮询令牌。
func (e *WeChatEngine) fetchQRCode(baseURL string) (content, pollToken string, err error) {
	target := strings.TrimRight(baseURL, "/") + "/ilink/bot/get_bot_qrcode?bot_type=3"
	client := &http.Client{Timeout: wechatSendTimeout}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("iLink-App-ClientVersion", "1")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("HTTP %d：%s", resp.StatusCode, clip(string(data), 200))
	}
	var out struct {
		QRCode         string `json:"qrcode"`
		QRCodeImg      string `json:"qrcode_img_content"`
		QRCodeImgURL   string `json:"qrcode_img_url"`
		Ret            int    `json:"ret"`
		Errmsg         string `json:"errmsg"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", "", fmt.Errorf("响应解析失败：%v", err)
	}
	content = strings.TrimSpace(out.QRCodeImg)
	if content == "" {
		content = strings.TrimSpace(out.QRCodeImgURL)
	}
	if content == "" || out.QRCode == "" {
		msg := strings.TrimSpace(out.Errmsg)
		if msg == "" {
			msg = "响应缺少 qrcode 字段"
		}
		return "", "", errors.New(msg)
	}
	return content, out.QRCode, nil
}

// pollLogin 轮询扫码状态：wait/scaned 继续，confirmed 保存凭据并自动连接，expired 置过期。
func (e *WeChatEngine) pollLogin(baseURL, pollToken string, shared Config, stop chan struct{}) {
	client := &http.Client{Timeout: wechatSendTimeout}
	for {
		select {
		case <-stop:
			return
		case <-time.After(2 * time.Second):
		}

		target := strings.TrimRight(baseURL, "/") + "/ilink/bot/get_qrcode_status?qrcode=" + url.QueryEscape(pollToken)
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			e.setLogin(func(l *LoginState) { l.State = "error"; l.Detail = "查询扫码状态失败：" + err.Error() })
			return
		}
		req.Header.Set("iLink-App-ClientVersion", "1")
		resp, err := client.Do(req)
		if err != nil {
			// 网络抖动不算失败：继续轮询。
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()

		var out struct {
			Status   string `json:"status"`
			BaseURL  string `json:"baseurl"`
			BotToken string `json:"bot_token"`
			BotID    string `json:"ilink_bot_id"`
			UserID   string `json:"ilink_user_id"`
			Errmsg   string `json:"errmsg"`
		}
		if json.Unmarshal(data, &out) != nil {
			continue
		}
		switch out.Status {
		case "wait":
			continue
		case "scaned":
			e.setLogin(func(l *LoginState) { l.State = "scaned"; l.Detail = "已扫码，请在手机上确认" })
			continue
		case "expired":
			e.setLogin(func(l *LoginState) { l.State = "expired"; l.Detail = "二维码已过期，请重新获取" })
			return
		case "confirmed":
			e.finishLogin(baseURL, out.BaseURL, out.BotToken, out.BotID, out.UserID, shared)
			return
		default:
			if strings.TrimSpace(out.Errmsg) != "" {
				e.setLogin(func(l *LoginState) { l.State = "error"; l.Detail = out.Errmsg })
				return
			}
			continue
		}
	}
}

// finishLogin 保存登录凭据并启动长轮询。
func (e *WeChatEngine) finishLogin(baseURL, returnedBaseURL, token, botID, userID string, shared Config) {
	token = strings.TrimSpace(token)
	if token == "" {
		e.setLogin(func(l *LoginState) { l.State = "error"; l.Detail = "登录确认但未拿到凭据" })
		return
	}
	effectiveBase := baseURL
	if strings.TrimSpace(returnedBaseURL) != "" {
		effectiveBase = strings.TrimSpace(returnedBaseURL)
	}
	if e.secrets != nil {
		if err := e.table.set(e.cfg.ID, token); err != nil {
			e.log.warn("保存微信凭据失败（本次会话仍可用）：%v", err)
		}
	}

	e.mu.Lock()
	e.botToken = token
	e.botID = botID
	e.cfg.BaseURL = effectiveBase
	e.cfg.BotID = botID
	e.shared = shared
	e.cursor = ""
	e.mu.Unlock()

	e.setLogin(func(l *LoginState) {
		l.State = "confirmed"
		l.Detail = "登录成功"
		l.BotID = botID
		l.Image = ""
	})
	e.log.info("微信扫码登录成功：%s", botID)

	// 登录成功后按新凭据启动连接（能走到这里说明这条接口已添加）。
	e.mu.Lock()
	cfg := e.cfg
	e.mu.Unlock()
	cfg.Enabled = true
	cfg.BaseURL = effectiveBase
	cfg.BotID = botID
	e.Start(cfg, shared)
	// 扫码拿到的 baseurl / botId 与启用状态要落盘：只留在内存里，重启就退回「未登录」。
	if e.onPersist != nil {
		e.onPersist(cfg)
	}
}
