package external

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"elainachat/server/internal/wsx"
)

// QQ 官方机器人（QQ 开放平台 v2）协议常量。
//
// 与 OneBot 的差别：这里连的是腾讯官方网关，凭据是 AppID + AppSecret（换取 access_token），
// 事件是 op 码封装的 JSON（op=0 分发、op=10 Hello、op=2 Identify、op=1 心跳），
// 回复走 HTTP API 而不是同一条 WS。网关是 wss，所以需要 wsx 的 TLS 支持。
const (
	// qqAppSecretSecret 是 AppSecret 在密钥表里的名字。它是凭据，不落设置包。
	qqAppSecretSecret = "qqBotAppSecret"
	// qqTokenURL 是换取 access_token 的地址。
	qqTokenURL = "https://bots.qq.com/app/getAppAccessToken"
	// qqIntentGroupC2C 是群聊 + 单聊事件（GROUP_AT_MESSAGE_CREATE / C2C_MESSAGE_CREATE）。
	qqIntentGroupC2C = 1 << 25
	// qqPassiveWindow 是被动回复的有效期；超过后 msg_id 失效。
	qqPassiveWindow = 60 * time.Minute
)

// QQEngine 是 QQ 官方机器人的连接持有者：换 token → 连网关 → 收事件 → HTTP 回复。
type QQEngine struct {
	log     Logger
	model   ModelFunc
	history *historyStore
	secrets SecretStore
	table   secretTable
	status  statusBox
	// onPersist 在扫码拿到 AppID 后回调，让新值落盘（否则重启即丢）。
	onPersist func(Instance)

	mu      sync.Mutex
	cfg     Instance
	shared  Config
	conn    *wsx.Conn
	cancel  context.CancelFunc
	running bool

	// token 缓存：access_token 有效期约 2 小时，到期前复用，避免每个请求都换一次。
	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time

	// msgSeq 给同一 msg_id 的多次回复递增序号；同 msg_id+msg_seq 不能重发。
	msgSeq int64

	// sessionID/seq 是重连后 Resume 恢复会话所需的凭据与最新事件序号。
	// 网关会周期性下发 op7 要求迁移节点，不带着它们重连只能重新 Identify，
	// 等于抛弃旧会话，迁移窗口内的事件也会漏掉。
	sessMu    sync.Mutex
	sessionID string
	seq       int64

	// 扫码创建机器人（q.qq.com 门户的 lite 接口）的进度。
	loginMu   sync.Mutex
	login     LoginState
	loginStop chan struct{}
	loginKey  string
	loginTask string
}

func newQQEngine(log Logger, model ModelFunc, history *historyStore, secrets SecretStore) *QQEngine {
	return &QQEngine{
		log:     log,
		model:   model,
		history: history,
		secrets: secrets,
		table:   secretTable{store: secrets},
		status:  statusBox{s: Status{State: StateStopped, Detail: "未启动"}},
		login:   LoginState{State: "idle"},
	}
}

// Status 返回当前状态快照。
func (e *QQEngine) Status() Status { return e.status.get() }

// Login 返回当前扫码创建机器人的进度。
func (e *QQEngine) Login() LoginState {
	e.loginMu.Lock()
	defer e.loginMu.Unlock()
	return e.login
}

func (e *QQEngine) setLogin(fn func(*LoginState)) {
	e.loginMu.Lock()
	fn(&e.login)
	e.loginMu.Unlock()
}

// Start 按配置启动网关连接。已在运行时先停旧的。
func (e *QQEngine) Start(cfg Instance, shared Config) {
	// 重启必须走 Stop：只取消 ctx 不关闭 conn 时读循环不会退出，
	// waitStopped 永远等不到 running=false，旧网关连接还会继续收事件。
	e.Stop()
	e.waitStopped(3 * time.Second)

	e.mu.Lock()
	e.cfg = cfg
	e.shared = shared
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
	if strings.TrimSpace(cfg.AppID) == "" {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = "未填 AppID"
			s.LastError = s.Detail
			s.Since = nowMillis()
		})
		return
	}
	if e.secret() == "" {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = "未填 AppSecret"
			s.LastError = s.Detail
			s.Since = nowMillis()
		})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.running = true
	e.mu.Unlock()

	e.status.set(func(s *Status) {
		s.State = StateConnecting
		s.Detail = "正在连接 QQ 网关"
		s.SelfID = cfg.AppID
		s.Since = nowMillis()
	})
	go e.run(ctx, cfg, shared)
}

// Stop 断开网关。
func (e *QQEngine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.running = false
	conn := e.conn
	e.conn = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close()
	}
	e.clearSession()
	e.status.set(func(s *Status) {
		s.State = StateStopped
		s.Detail = "已停止"
		s.Since = nowMillis()
	})
}

func (e *QQEngine) clearSession() {
	e.sessMu.Lock()
	e.sessionID = ""
	e.seq = 0
	e.sessMu.Unlock()
}

func (e *QQEngine) sessionSnapshot() (string, int64) {
	e.sessMu.Lock()
	defer e.sessMu.Unlock()
	return e.sessionID, e.seq
}

func (e *QQEngine) waitStopped(timeout time.Duration) {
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

// secret 从密钥表取 AppSecret。
func (e *QQEngine) secret() string {
	if e.secrets == nil {
		return ""
	}
	return e.table.get(e.cfg.ID)
}

// apiBase 返回 API 基座（正式 / 沙箱）。
func apiBase(cfg Instance) string {
	if cfg.Sandbox {
		return "https://sandbox.api.sgroup.qq.com"
	}
	return "https://api.sgroup.qq.com"
}

// run 是网关主循环：换 token → 取网关地址 → 连 WS → 收事件，断了退避重连。
func (e *QQEngine) run(ctx context.Context, cfg Instance, shared Config) {
	backoff := reconnectBase
	reconnects := int64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		token, err := e.accessTokenFor(ctx, cfg)
		if err != nil {
			reconnects++
			e.status.set(func(s *Status) {
				s.State = StateError
				s.Detail = "获取 access_token 失败：" + err.Error()
				s.LastError = err.Error()
				s.Since = nowMillis()
				s.Reconnects = reconnects
			})
			e.log.warn("QQ 获取 access_token 失败：%v（%s 后重试）", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		gateway, err := e.gatewayURL(ctx, cfg, token)
		if err != nil {
			reconnects++
			e.status.set(func(s *Status) {
				s.State = StateError
				s.Detail = "获取网关地址失败：" + err.Error()
				s.LastError = err.Error()
				s.Since = nowMillis()
				s.Reconnects = reconnects
			})
			e.log.warn("QQ 获取网关地址失败：%v（%s 后重试）", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}

		conn, err := wsx.Dial(gateway, 10*time.Second)
		if err != nil {
			reconnects++
			e.status.set(func(s *Status) {
				s.State = StateError
				s.Detail = "连接 QQ 网关失败：" + err.Error()
				s.LastError = err.Error()
				s.Since = nowMillis()
				s.Reconnects = reconnects
			})
			e.log.warn("QQ 网关连接失败：%v（%s 后重试）", err, backoff)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		// 建连期间可能已经被 Stop / 新配置替换：此时没有持有 conn，Stop 关不到它。
		if ctx.Err() != nil {
			_ = conn.Close()
			return
		}

		e.mu.Lock()
		e.conn = conn
		e.mu.Unlock()
		backoff = reconnectBase
		e.status.set(func(s *Status) {
			s.State = StateConnected
			s.Detail = "已连接"
			s.Since = nowMillis()
			s.LastError = ""
			s.Reconnects = reconnects
			s.SelfID = cfg.AppID
		})
		e.log.info("已连接 QQ 网关")

		// 心跳与识别都在 readLoop 内处理：Hello 到达后才发 Identify 或 Resume。
		reason := e.readLoop(ctx, conn, cfg, shared, token)

		e.mu.Lock()
		if e.conn == conn {
			e.conn = nil
		}
		e.mu.Unlock()
		_ = conn.Close()

		if ctx.Err() != nil {
			return
		}
		if reason == qqReconnectRequested || reason == qqSessionInvalid {
			// 网关要求迁移 / 会话失效属于协议内的重连指令：立即重连，不走断线退避，
			// 也不计入故障重连次数。
			backoff = reconnectBase
			detail := "网关要求重连，正在重连"
			if reason == qqSessionInvalid {
				detail = "会话失效，正在重新识别"
			}
			e.status.set(func(s *Status) {
				s.State = StateConnecting
				s.Detail = detail
				s.Since = nowMillis()
				s.Reconnects = reconnects
			})
			continue
		}
		reconnects++
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = fmt.Sprintf("网关断开，%s 后重连", backoff)
			s.Since = nowMillis()
			s.Reconnects = reconnects
		})
		e.log.warn("QQ 网关断开，%s 后重连", backoff)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

// qqReconnectReason 说明 readLoop 为什么退出，外层据此决定立即重连还是走断线退避。
type qqReconnectReason int

const (
	qqClosedConn qqReconnectReason = iota
	qqReconnectRequested
	qqSessionInvalid
)

// qqPayload 是网关的一帧：op 决定语义，d 是载荷，s 是序号，t 是事件名。
type qqPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
	S  int64           `json:"s"`
	T  string          `json:"t"`
}

// readLoop 处理网关帧：op10 Hello → 发 Identify（有会话时发 Resume）并起心跳；
// op0 分发事件并记录序号与会话；op7/op9 返回原因让外层重连。
func (e *QQEngine) readLoop(ctx context.Context, conn *wsx.Conn, cfg Instance, shared Config, token string) qqReconnectReason {
	// 启动标记不能兼作停止信号：心跳 goroutine 首次 tick 看到停止位为 true 就会直接退出。
	var heartbeatStarted atomic.Bool
	var heartbeatStop atomic.Bool
	reason := qqClosedConn
	conn.ReadLoop(func(raw []byte) {
		var p qqPayload
		if json.Unmarshal(raw, &p) != nil {
			return
		}
		if p.S > 0 {
			e.sessMu.Lock()
			e.seq = p.S
			e.sessMu.Unlock()
		}
		switch p.Op {
		case 10: // Hello：拿到心跳间隔，发 Identify 或 Resume
			var hello struct {
				HeartbeatInterval int64 `json:"heartbeat_interval"`
			}
			_ = json.Unmarshal(p.D, &hello)
			interval := hello.HeartbeatInterval
			if interval <= 0 {
				interval = 45000
			}
			var blob []byte
			if sessionID, seq := e.sessionSnapshot(); sessionID != "" {
				blob, _ = json.Marshal(map[string]any{
					"op": 6,
					"d": map[string]any{
						"token":      "QQBot " + token,
						"session_id": sessionID,
						"seq":        seq,
					},
				})
			} else {
				blob, _ = json.Marshal(map[string]any{
					"op": 2,
					"d": map[string]any{
						"token":      "QQBot " + token,
						"intents":    qqIntentGroupC2C,
						"shard":      []int{0, 1},
						"properties": map[string]any{},
					},
				})
			}
			if err := conn.Send(string(blob)); err != nil {
				e.log.warn("QQ 发送鉴权帧失败：%v", err)
				return
			}
			// 心跳在独立 goroutine：readLoop 阻塞在读上，不能在这里 sleep。
			if !heartbeatStarted.Swap(true) {
				go e.heartbeat(ctx, conn, time.Duration(interval)*time.Millisecond, &heartbeatStop)
			}
		case 0: // 事件分发
			if p.T == "READY" || p.T == "RESUMED" {
				var ready struct {
					SessionID string `json:"session_id"`
				}
				if json.Unmarshal(p.D, &ready) == nil && ready.SessionID != "" {
					e.sessMu.Lock()
					e.sessionID = ready.SessionID
					e.sessMu.Unlock()
				}
			}
			e.handleDispatch(ctx, cfg, shared, token, p)
		case 7: // 网关计划内迁移：带着会话与序号重连，走 Resume
			e.log.info("QQ 网关要求重连（op=%d）", p.Op)
			reason = qqReconnectRequested
			_ = conn.Close()
		case 9: // 会话失效：丢弃旧会话，重连后重新 Identify
			e.log.info("QQ 网关会话失效（op=%d），重新识别", p.Op)
			e.clearSession()
			reason = qqSessionInvalid
			_ = conn.Close()
		}
	})
	heartbeatStop.Store(true)
	return reason
}

// heartbeat 定期发 op1 心跳并带上最新事件序号，直到 ctx 取消或连接断开。
func (e *QQEngine) heartbeat(ctx context.Context, conn *wsx.Conn, interval time.Duration, stop *atomic.Bool) {
	if interval <= 0 {
		interval = 45 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if stop.Load() {
				return
			}
			var lastSeq any
			if _, seq := e.sessionSnapshot(); seq > 0 {
				lastSeq = seq
			}
			blob, _ := json.Marshal(map[string]any{"op": 1, "d": lastSeq})
			if err := conn.Send(string(blob)); err != nil {
				return
			}
		}
	}
}

// qqEvent 是事件里用得到的字段。群 @ 消息与单聊消息字段高度重合，合起来解析。
type qqEvent struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp"`
	GroupID   string `json:"group_openid"`
	Author    struct {
		ID           string `json:"id"`
		MemberOpenID string `json:"member_openid"`
		UnionOpenID  string `json:"union_openid"`
		Username     string `json:"username"`
		Bot          bool   `json:"bot"`
	} `json:"author"`
}

// handleDispatch 处理 op0 事件：只认群 @ 与单聊消息。
func (e *QQEngine) handleDispatch(ctx context.Context, cfg Instance, shared Config, token string, p qqPayload) {
	var isGroup bool
	switch p.T {
	case "GROUP_AT_MESSAGE_CREATE":
		isGroup = true
	case "C2C_MESSAGE_CREATE":
		isGroup = false
	default:
		return
	}
	var ev qqEvent
	if json.Unmarshal(p.D, &ev) != nil {
		return
	}
	// 机器人自己发的不处理。
	if ev.Author.Bot {
		return
	}
	text := strings.TrimSpace(ev.Content)
	if text == "" {
		return
	}
	go e.handleMessage(ctx, cfg, shared, token, isGroup, ev, text)
}

// handleMessage 生成回复并发送。
func (e *QQEngine) handleMessage(ctx context.Context, cfg Instance, shared Config, token string, isGroup bool, ev qqEvent, text string) {
	// 官方群里只有 @ 机器人才会推送事件，所以群聊不存在「要不要回」的判定；
	// 单聊也是用户主动发起。这里不再按 Trigger 过滤。
	// 带实例 id：两条 QQ 官方机器人可能被拉进同一个群，历史不能互相串。
	convKey := "qq:" + cfg.ID + ":private:" + ev.Author.ID
	if isGroup {
		convKey = "qq:" + cfg.ID + ":group:" + ev.GroupID
	}

	if e.model == nil {
		e.log.info("收到 QQ 消息（未配置模型，不回复）：%s", clip(text, 120))
		return
	}

	prompt := buildPromptContext(shared, cfg, "QQ", isGroup, ev.Author.Username)
	history := e.history.snapshot(convKey)

	replyCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	reply, err := e.model(replyCtx, prompt, history, text)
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
	if err := e.sendReply(ctx, cfg, token, isGroup, ev, out); err != nil {
		e.log.warn("发送 QQ 回复失败（%s）：%v", convKey, err)
		return
	}
	e.status.set(func(s *Status) { s.Messages++ })
	e.log.info("已回复 %s：%s", convKey, clip(reply, 120))
}

// sendReply 按群 / 单聊选发送地址，带 msg_id 作被动回复（60 分钟内有效）。
func (e *QQEngine) sendReply(ctx context.Context, cfg Instance, token string, isGroup bool, ev qqEvent, text string) error {
	seq := atomic.AddInt64(&e.msgSeq, 1)
	body := map[string]any{
		"content":  text,
		"msg_type": 0,
		"msg_id":   ev.ID,
		"msg_seq":  seq,
	}
	var path string
	if isGroup {
		path = "/v2/groups/" + ev.GroupID + "/messages"
	} else {
		path = "/v2/users/" + ev.Author.ID + "/messages"
	}
	return e.postJSON(ctx, apiBase(cfg), path, token, body)
}

// accessTokenFor 取一个可用的 access_token：缓存未过期就复用，否则重新换。
func (e *QQEngine) accessTokenFor(ctx context.Context, cfg Instance) (string, error) {
	e.tokenMu.Lock()
	if e.accessToken != "" && time.Now().Before(e.tokenExpiry) {
		token := e.accessToken
		e.tokenMu.Unlock()
		return token, nil
	}
	e.tokenMu.Unlock()

	body := map[string]any{
		"appId":        cfg.AppID,
		"clientSecret": e.secret(),
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   any    `json:"expires_in"`
		Code        int    `json:"code"`
		Message     string `json:"message"`
	}
	if err := e.doJSON(ctx, http.MethodPost, qqTokenURL, nil, body, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.AccessToken) == "" {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = "响应缺少 access_token"
		}
		return "", errors.New(msg)
	}
	ttl := parseExpiresIn(resp.ExpiresIn)
	if ttl <= 0 {
		ttl = 7200 * time.Second
	}
	e.tokenMu.Lock()
	e.accessToken = resp.AccessToken
	// 提前 1 分钟过期，避免边界上刚好用到失效的 token。
	e.tokenExpiry = time.Now().Add(ttl - time.Minute)
	e.tokenMu.Unlock()
	return resp.AccessToken, nil
}

// gatewayURL 取网关地址。
func (e *QQEngine) gatewayURL(ctx context.Context, cfg Instance, token string) (string, error) {
	var resp struct {
		URL string `json:"url"`
	}
	headers := map[string]string{"Authorization": "QQBot " + token}
	if err := e.doJSON(ctx, http.MethodGet, apiBase(cfg)+"/gateway", headers, nil, &resp); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.URL) == "" {
		return "", errors.New("响应缺少 url")
	}
	return resp.URL, nil
}

// postJSON 发一个带 QQBot 鉴权的 POST。
func (e *QQEngine) postJSON(ctx context.Context, base, path, token string, body any) error {
	headers := map[string]string{"Authorization": "QQBot " + token}
	return e.doJSON(ctx, http.MethodPost, base+path, headers, body, nil)
}

// doJSON 发一个 JSON 请求；headers 为额外头，body 为请求体（nil 表示无体），out 为响应落点。
func (e *QQEngine) doJSON(ctx context.Context, method, target string, headers map[string]string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		blob, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(blob)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	client := &http.Client{Timeout: wechatSendTimeout}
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

// parseExpiresIn 兼容 expires_in 的两种形态：数字或数字字符串。
func parseExpiresIn(v any) time.Duration {
	switch value := v.(type) {
	case float64:
		return time.Duration(value) * time.Second
	case string:
		var n int64
		if _, err := fmt.Sscanf(strings.TrimSpace(value), "%d", &n); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}
