package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"elainachat/server/internal/wsx"
)

// 重连退避：首次 3 秒，之后翻倍到 30 秒封顶。
// OneBot 实现没起来时用户最常见的情况是「刚打开设置就填了地址」，
// 这时一直用 3 秒重试会刷满日志；翻倍退避既快又不会失控。
const (
	reconnectBase = 3 * time.Second
	reconnectMax  = 30 * time.Second
	// actionTimeout 是发一个 OneBot 动作（send_private_msg 等）的等待上限。
	actionTimeout = 15 * time.Second
	// echoPrefix 给动作请求打标，便于从事件流里区分回包。
	echoPrefix = "elaina-"
)

// OneBotEngine 是一条 OneBot 连接的生命周期持有者。
// 同一个实例只跑一条连接；Start 重复调用是幂等的，Stop 之后可以再 Start（配置改了就重启）。
type OneBotEngine struct {
	log     Logger
	model   ModelFunc
	history *historyStore
	status  statusBox
	// table 读访问令牌：OneBot 的鉴权在握手头里，令牌按实例存。
	table secretTable

	mu      sync.Mutex
	cfg     Instance
	conn    *wsx.Conn
	cancel  context.CancelFunc
	running bool
	// pending 是动作请求的等待表：echo → chan 回包。
	pendingMu sync.Mutex
	pending   map[string]chan oneBotActionResp
	echoSeq   int64
}

// newOneBotEngine 建一个 OneBot 引擎。model 为空时消息只记日志、不回复（便于只验连接）。
func newOneBotEngine(log Logger, model ModelFunc, history *historyStore, secrets SecretStore) *OneBotEngine {
	return &OneBotEngine{
		log:     log,
		model:   model,
		history: history,
		table:   secretTable{store: secrets},
		pending: make(map[string]chan oneBotActionResp),
		status:  statusBox{s: Status{State: StateStopped, Detail: "未启动"}},
	}
}

// Status 返回当前状态快照。
func (e *OneBotEngine) Status() Status { return e.status.get() }

// Start 按给定配置启动连接。已在运行时先停旧的（配置可能变了）。
// shared 是跨平台的共用设置（触发方式、人设、历史条数）。
func (e *OneBotEngine) Start(cfg Instance, shared Config) {
	e.mu.Lock()
	oldCancel := e.cancel
	e.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	// 等旧连接退出：否则新旧两条会同时收事件，同一条消息被回两次。
	e.waitStopped(3 * time.Second)

	e.mu.Lock()
	e.cfg = cfg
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
	if !ValidWSURL(cfg.WSURL) {
		e.running = false
		e.mu.Unlock()
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = "地址无效：需要 ws:// 或 wss:// 开头"
			s.LastError = s.Detail
			s.Since = nowMillis()
		})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.running = true
	e.mu.Unlock()

	go e.run(ctx, cfg, shared)
}

// Stop 停止连接。可重复调用。
func (e *OneBotEngine) Stop() {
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
	e.status.set(func(s *Status) {
		s.State = StateStopped
		s.Detail = "已停止"
		s.Since = nowMillis()
	})
}

func (e *OneBotEngine) waitStopped(timeout time.Duration) {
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

// authHeaders 取实现侧要求的访问令牌。
//
// OneBot 正向 WS 的鉴权在握手头里（Authorization: Bearer <token>，go-cqhttp 系的口径）；
// 令牌为空时不带这个头 —— 没设令牌的实现收到空的 Bearer 会直接拒绝。
func (e *OneBotEngine) authHeaders(cfg Instance) map[string]string {
	if e.table.store == nil {
		return nil
	}
	token := strings.TrimSpace(e.table.get(cfg.ID))
	if token == "" {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + token}
}

// run 是连接主循环：连上 → 读事件 → 断了就退避重连，直到 ctx 取消。
func (e *OneBotEngine) run(ctx context.Context, cfg Instance, shared Config) {
	backoff := reconnectBase
	reconnects := int64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		e.status.set(func(s *Status) {
			s.State = StateConnecting
			s.Detail = "正在连接 " + cfg.WSURL
			s.Since = nowMillis()
		})
		conn, err := wsx.DialWithHeaders(cfg.WSURL, 10*time.Second, e.authHeaders(cfg))
		if err != nil {
			e.status.set(func(s *Status) {
				s.State = StateError
				s.Detail = "连接失败：" + err.Error()
				s.LastError = err.Error()
				s.Since = nowMillis()
			})
			e.log.warn("连接 %s 失败：%v（%s 后重试）", cfg.WSURL, err, backoff)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			reconnects++
			continue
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
		})
		e.log.info("已连接 %s", cfg.WSURL)

		// 连上就问一次登录信息：界面上显示「当前是哪个 QQ」比只显示「已连接」有用得多。
		go e.probeLoginInfo(ctx)

		conn.ReadLoop(func(raw []byte) {
			e.handleFrame(ctx, cfg, shared, raw)
		})

		e.mu.Lock()
		if e.conn == conn {
			e.conn = nil
		}
		e.mu.Unlock()
		_ = conn.Close()

		if ctx.Err() != nil {
			return
		}
		reconnects++
		e.status.set(func(s *Status) {
			s.State = StateError
			s.Detail = fmt.Sprintf("连接断开，%s 后重连", backoff)
			s.Since = nowMillis()
			s.Reconnects = reconnects
		})
		e.log.warn("连接断开，%s 后重连", backoff)
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	next := cur * 2
	if next > reconnectMax {
		next = reconnectMax
	}
	return next
}

// sleepCtx 睡一段时间，ctx 取消时提前返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// oneBotActionResp 是 OneBot 动作请求的回包。
type oneBotActionResp struct {
	Status  string          `json:"status"`
	RetCode int             `json:"retcode"`
	Data    json.RawMessage `json:"data"`
	Echo    string          `json:"echo"`
	Message string          `json:"message"`
}

// handleFrame 分派一帧：动作回包进等待表，事件走消息处理。
func (e *OneBotEngine) handleFrame(ctx context.Context, cfg Instance, shared Config, raw []byte) {
	// 回包可能同时带 echo 与 post_type，先按 echo 认。
	var probe struct {
		Echo string `json:"echo"`
	}
	if json.Unmarshal(raw, &probe) == nil && probe.Echo != "" {
		e.deliverResponse(probe.Echo, raw)
		return
	}

	var ev oneBotEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		e.log.warn("事件解析失败：%v", err)
		return
	}
	if ev.PostType != "message" {
		// 心跳 / 生命周期 / 通知：这里不关心，静默丢弃。
		return
	}
	go e.handleMessage(ctx, cfg, shared, ev)
}

// deliverResponse 把动作回包交给等待方。
func (e *OneBotEngine) deliverResponse(echo string, raw []byte) {
	e.pendingMu.Lock()
	ch, ok := e.pending[echo]
	delete(e.pending, echo)
	e.pendingMu.Unlock()
	if !ok {
		return
	}
	var resp oneBotActionResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		close(ch)
		return
	}
	ch <- resp
	close(ch)
}

// callAction 发一个 OneBot 动作并等回包。
// 回包不保证顺序，所以用 echo 关联；超时就当失败 —— 卡住比失败更糟。
func (e *OneBotEngine) callAction(ctx context.Context, action string, params map[string]any) (oneBotActionResp, error) {
	e.mu.Lock()
	conn := e.conn
	e.mu.Unlock()
	if conn == nil {
		return oneBotActionResp{}, errors.New("未连接")
	}

	e.pendingMu.Lock()
	e.echoSeq++
	echo := echoPrefix + strconv.FormatInt(e.echoSeq, 10)
	ch := make(chan oneBotActionResp, 1)
	e.pending[echo] = ch
	e.pendingMu.Unlock()

	defer func() {
		e.pendingMu.Lock()
		delete(e.pending, echo)
		e.pendingMu.Unlock()
	}()

	payload := map[string]any{"action": action, "params": params, "echo": echo}
	blob, err := json.Marshal(payload)
	if err != nil {
		return oneBotActionResp{}, err
	}
	if err := conn.Send(string(blob)); err != nil {
		return oneBotActionResp{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return oneBotActionResp{}, errors.New("回包解析失败")
		}
		if resp.RetCode != 0 && resp.RetCode != 1 {
			// retcode 1 = 已受理但无数据，对发送类动作视为成功。
			msg := strings.TrimSpace(resp.Message)
			if msg == "" {
				msg = fmt.Sprintf("retcode %d", resp.RetCode)
			}
			return resp, errors.New(msg)
		}
		return resp, nil
	case <-time.After(actionTimeout):
		return oneBotActionResp{}, errors.New("动作超时")
	case <-ctx.Done():
		return oneBotActionResp{}, ctx.Err()
	}
}

// probeLoginInfo 连上后问一次机器人自己的 QQ 号，填进状态里。
// 配置里的 SelfID 可能没填或填错；以实现侧回报的为准，过滤自消息才可靠。
func (e *OneBotEngine) probeLoginInfo(ctx context.Context) {
	resp, err := e.callAction(ctx, "get_login_info", map[string]any{})
	if err != nil {
		e.log.warn("读取登录信息失败：%v", err)
		return
	}
	var info struct {
		UserID   int64  `json:"user_id"`
		Nickname string `json:"nickname"`
	}
	if json.Unmarshal(resp.Data, &info) != nil {
		return
	}
	e.status.set(func(s *Status) {
		s.SelfID = strconv.FormatInt(info.UserID, 10)
		if info.Nickname != "" {
			s.Detail = "已连接：" + info.Nickname
		}
	})
}

// handleMessage 处理一条消息事件。
func (e *OneBotEngine) handleMessage(ctx context.Context, cfg Instance, shared Config, ev oneBotEvent) {
	selfID := ev.SelfID
	if selfID == 0 {
		if parsed, err := strconv.ParseInt(e.status.get().SelfID, 10, 64); err == nil {
			selfID = parsed
		}
	}
	// 自己发的消息不处理：否则机器人会把自己的回复当成新消息，无限循环。
	if selfID != 0 && ev.UserID == selfID {
		return
	}

	isGroup := ev.MessageType == "group"
	// 群消息默认只回 @ 的：不加限制的话机器人在群里会接所有人的话，非常扰民。
	if isGroup && shared.Trigger != "all" && !mentionSelf(ev.Message, selfID) {
		return
	}

	text := stripAtSelf(messageText(ev.Message), selfID)
	if text == "" {
		text = stripAtSelf(strings.TrimSpace(ev.RawMessage), selfID)
	}
	if text == "" {
		return // 纯图片 / 表情 / 语音：没有可回复的文本
	}

	// 会话键：私聊按人、群聊按群。同一个人在群里和私聊里的上下文互不相干。
	// 带实例 id：两条 OneBot 实例可能挂在同一个号上，历史不能互相串。
	var convKey string
	if isGroup {
		convKey = "onebot:" + cfg.ID + ":group:" + strconv.FormatInt(ev.GroupID, 10)
	} else {
		convKey = "onebot:" + cfg.ID + ":private:" + strconv.FormatInt(ev.UserID, 10)
	}

	if e.model == nil {
		e.log.info("收到消息（未配置模型，不回复）：%s", clip(text, 120))
		return
	}

	senderName := ev.Sender.Card
	if senderName == "" {
		senderName = ev.Sender.Nickname
	}
	systemPrompt := buildSystemPrompt(shared, "QQ", isGroup, senderName)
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

	// 历史在成功回复后才记：失败的那一轮不该污染上下文。
	e.history.append(convKey, "user", text, shared.MaxContext)
	e.history.append(convKey, "assistant", reply, shared.MaxContext)

	out := reply
	if shared.ReplyPrefix != "" {
		out = shared.ReplyPrefix + reply
	}
	if err := e.sendReply(ctx, ev, isGroup, out); err != nil {
		e.log.warn("发送回复失败（%s）：%v", convKey, err)
		return
	}
	e.status.set(func(s *Status) { s.Messages++ })
	e.log.info("已回复 %s：%s", convKey, clip(reply, 120))
}

// sendReply 按来源选私聊还是群发。群发带 at，让对方知道是在回他。
func (e *OneBotEngine) sendReply(ctx context.Context, ev oneBotEvent, isGroup bool, text string) error {
	if isGroup {
		params := map[string]any{
			"group_id": ev.GroupID,
			"message":  text,
		}
		if ev.UserID != 0 {
			params["auto_escape"] = false
			// 用消息段形式，才能稳定地 @ 到提问的人；纯文本里手拼 CQ 码在不同实现上不一致。
			params["message"] = []map[string]any{
				{"type": "at", "data": map[string]any{"qq": strconv.FormatInt(ev.UserID, 10)}},
				{"type": "text", "data": map[string]any{"text": " " + text}},
			}
		}
		_, err := e.callAction(ctx, "send_group_msg", params)
		return err
	}
	_, err := e.callAction(ctx, "send_private_msg", map[string]any{
		"user_id": ev.UserID,
		"message": text,
	})
	return err
}

// buildSystemPrompt 拼外部消息用的人设：应用默认角色设定 + 外部场景说明。
// 不在这里重复角色正文 —— 那由模型调用方（httpapi 装配）注入。
// platform 是平台展示名（QQ / 微信），用于让模型知道自己在哪说话。
func buildSystemPrompt(shared Config, platform string, isGroup bool, senderName string) string {
	var b strings.Builder
	b.WriteString("你正在通过外部聊天平台（" + platform + "）与人对话。")
	if isGroup {
		b.WriteString("当前是群聊：只回应当前这一条消息，不要假装看见群里的其它消息。")
		if senderName != "" {
			b.WriteString("提问者的群昵称是「" + senderName + "」。")
		}
	} else {
		b.WriteString("当前是私聊。")
	}
	b.WriteString("回复会直接发到对方的聊天窗口，所以要简短自然、像在聊天软件里说话，不要用 Markdown 标题或长列表。")
	if shared.SystemPrompt != "" {
		b.WriteString("\n\n" + shared.SystemPrompt)
	}
	return b.String()
}

func clip(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}
