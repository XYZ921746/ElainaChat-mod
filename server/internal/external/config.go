// Package external 把外部聊天平台接进本应用，由 AI 自动回复。
//
// 目前支持三个平台：
//
//   - onebot11：OneBot v11 反向 WebSocket 服务端。本应用监听 ws:// 地址，NapCat / LLOneBot /
//     go-cqhttp 一类实现作为 WS 客户端连入；事件与发送都走同一条连接。主流机器人框架
//     （AstrBot 等）也是这个方向，OneBot 实现侧只需配一个反向 WS 地址。
//   - wechat：微信 iLink（ClawBot）HTTP/JSON 协议。扫码登录后长轮询收消息、HTTP 发消息，
//     不需要公网地址，也不需要 WebSocket。
//   - qq：QQ 官方机器人（QQ 开放平台）v2。用 AppID/AppSecret 换 access_token，连官方
//     WebSocket 网关收事件，回复走 HTTP API。
//
// 微信 / QQ 官方走「出站」：它们的回调式接入要求外部平台能访问到本机，而本应用默认只监听回环、
// 绝大多数用户也没有公网地址。OneBot 反向 WS 的监听放在回环或局域网即可，同样不需要公网。
//
// 一条配置对应一个「实例」：同一个平台可以加任意多条（两个 OneBot 实现、两个微信号、
// 两个 QQ 官方机器人），各自独立开关、独立状态、独立凭据。实例由前端生成 id，
// 服务端只做去重与校验。
//
// 与主链路的关系：本包**只读**设置（默认对话模型与提供商），不写任何业务数据、
// 不碰 store、不注册插槽、不影响页面与插件的既有行为。消息进来后复用服务端已有的
// 对话网关发请求，回复再走对应平台的发送接口发回去。
package external

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"elainachat/server/internal/logx"
)

// 平台标识。
const (
	PlatformOneBotV11 = "onebot11"
	PlatformWeChat    = "wechat"
	PlatformQQ        = "qq"
)

// AllPlatforms 是全部平台的固定顺序，供前端遍历。
var AllPlatforms = []string{PlatformOneBotV11, PlatformWeChat, PlatformQQ}

// Instance 是一条外部接口实例。三个平台的字段放在同一个结构里（联合体）：
// 存成 JSON 时没用的字段留空，比三层嵌套的 interface 更好序列化与迁移。
type Instance struct {
	// ID 是实例标识，由前端生成（uuid），服务端保证唯一。
	ID string `json:"id"`
	// Platform 取 AllPlatforms 之一。
	Platform string `json:"platform"`
	// Name 是用户给这条接口起的名字（方块上显示）。为空时按平台给默认名。
	Name string `json:"name"`
	// Enabled 是这条实例的开关。关闭时不建立连接。
	Enabled bool `json:"enabled"`

	// —— OneBot v11 ——
	// WSURL 是 OneBot 实现的 WebSocket 地址，例如 ws://127.0.0.1:3001。
	WSURL string `json:"wsUrl,omitempty"`
	// SelfID 是兼容既有配置的 QQ 号提示；实际值以实现侧 get_login_info 回报为准，界面不提供手动填写。
	SelfID string `json:"selfId,omitempty"`

	// —— 微信 iLink ——
	// BaseURL 是业务 API 基座；扫码确认后服务端会回一个 baseurl，若不同则以那个为准。
	BaseURL string `json:"baseUrl,omitempty"`
	// BotID 是登录后的 ilink_bot_id（形如 xxx@im.bot），只读回显。
	BotID string `json:"botId,omitempty"`

	// —— QQ 官方 ——
	// AppID 是开放平台的应用 ID，公开标识，不是凭据。
	AppID string `json:"appId,omitempty"`
	// Sandbox 走沙箱域名（调试用）；正式环境留 false。
	Sandbox bool `json:"sandbox,omitempty"`

	// —— 会话人设（三个平台共用，对应页面「会话人设」） ——
	// CardID 绑定的人设卡 id；空串表示跟随应用当前的全局人设卡。
	CardID string `json:"cardId,omitempty"`
	// WorldSetting 是独立世界观，只对这个外部接口生效。
	WorldSetting string `json:"worldSetting,omitempty"`
	// CharacterPrompt 是独立人设补充，只对这个外部接口生效。
	CharacterPrompt string `json:"characterPrompt,omitempty"`
}

// Config 是「外部接口」的整份用户配置。它随设置包（elaina_external_bridge）保存。
type Config struct {
	// Trigger 决定群里哪些消息该回：mention（只回 @ 它的）/ all（群里所有消息都回）。
	// 私聊始终都回 —— 私聊里 @ 一个机器人没有意义。
	Trigger string `json:"trigger"`
	// SystemPrompt 是给外部消息用的额外人设说明；为空时只用应用的默认角色设定。
	SystemPrompt string `json:"systemPrompt"`
	// ReplyPrefix 非空时加在每条回复前，便于对方看出这是自动回复。
	ReplyPrefix string `json:"replyPrefix"`
	// MaxContext 是每次请求带多少条历史（0 = 只带当前这一条）。
	MaxContext int `json:"maxContext"`

	// Instances 是全部已添加的外部接口，顺序即界面上的顺序。
	Instances []Instance `json:"instances"`
}

// 平台默认显示名。
const (
	DefaultOneBotName = "OneBot"
	DefaultWeChatName = "微信"
	DefaultQQName     = "QQ 官方"
)

// DefaultWeChatBaseURL 是 iLink 业务 API 的默认基座。扫码确认后若服务端回不同 baseurl，以回的为准。
const DefaultWeChatBaseURL = "https://ilinkai.weixin.qq.com"

// DefaultOneBotWSURL 是 OneBot 反向 WebSocket 的默认监听地址。
const DefaultOneBotWSURL = "ws://127.0.0.1:3001"

// DefaultConfig 返回一份空配置（不预置任何实例）。
func DefaultConfig() Config {
	return Config{Trigger: "mention", MaxContext: 6}
}

// NewInstance 建一条平台默认值填好的实例。
func NewInstance(id, platform string) Instance {
	inst := Instance{ID: id, Platform: platform, Enabled: false}
	switch platform {
	case PlatformOneBotV11:
		inst.Name = DefaultOneBotName
		inst.WSURL = DefaultOneBotWSURL
	case PlatformWeChat:
		inst.Name = DefaultWeChatName
		inst.BaseURL = DefaultWeChatBaseURL
	case PlatformQQ:
		inst.Name = DefaultQQName
	}
	return inst
}

// Normalize 把实例收敛到合法范围：平台名合法、名称/地址补默认值、类型专属字段清空。
func (i Instance) Normalize() Instance {
	out := i
	out.ID = strings.TrimSpace(out.ID)
	out.Platform = strings.TrimSpace(out.Platform)
	out.Name = strings.TrimSpace(out.Name)
	out.CardID = strings.TrimSpace(out.CardID)
	if len([]rune(out.CardID)) > 120 {
		out.CardID = string([]rune(out.CardID)[:120])
	}
	out.WorldSetting = clipRunes(strings.TrimSpace(out.WorldSetting), 400)
	out.CharacterPrompt = clipRunes(strings.TrimSpace(out.CharacterPrompt), 400)
	switch out.Platform {
	case PlatformOneBotV11:
		if out.Name == "" {
			out.Name = DefaultOneBotName
		}
		out.WSURL = strings.TrimSpace(out.WSURL)
		if out.WSURL == "" {
			out.WSURL = DefaultOneBotWSURL
		}
		out.SelfID = strings.TrimSpace(out.SelfID)
		out.BaseURL, out.BotID, out.AppID, out.Sandbox = "", "", "", false
	case PlatformWeChat:
		if out.Name == "" {
			out.Name = DefaultWeChatName
		}
		out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
		if out.BaseURL == "" {
			out.BaseURL = DefaultWeChatBaseURL
		}
		out.BotID = strings.TrimSpace(out.BotID)
		out.WSURL, out.SelfID, out.AppID, out.Sandbox = "", "", "", false
	case PlatformQQ:
		if out.Name == "" {
			out.Name = DefaultQQName
		}
		out.AppID = strings.TrimSpace(out.AppID)
		out.WSURL, out.SelfID, out.BaseURL, out.BotID = "", "", "", ""
	default:
		out.Platform = PlatformOneBotV11
		out = out.Normalize()
	}
	return out
}

// Normalize 收敛整份配置：共用项钳范围、实例逐个收敛、丢掉重复 id 与未知平台。
func (c Config) Normalize() Config {
	out := c
	if out.Trigger != "all" {
		out.Trigger = "mention"
	}
	out.SystemPrompt = strings.TrimSpace(out.SystemPrompt)
	out.ReplyPrefix = strings.TrimSpace(out.ReplyPrefix)
	if out.MaxContext < 0 {
		out.MaxContext = 0
	}
	if out.MaxContext > 30 {
		out.MaxContext = 30
	}
	seen := map[string]bool{}
	list := make([]Instance, 0, len(out.Instances))
	for _, inst := range out.Instances {
		inst = inst.Normalize()
		if inst.ID == "" || seen[inst.ID] {
			continue
		}
		seen[inst.ID] = true
		list = append(list, inst)
	}
	out.Instances = list
	return out
}

// FindInstance 按 id 找实例。
func (c Config) FindInstance(id string) (Instance, bool) {
	for _, inst := range c.Instances {
		if inst.ID == id {
			return inst, true
		}
	}
	return Instance{}, false
}

// UpsertInstance 按 id 覆盖或追加一条实例，返回新配置。
func (c Config) UpsertInstance(inst Instance) Config {
	out := c
	for i := range out.Instances {
		if out.Instances[i].ID == inst.ID {
			out.Instances[i] = inst
			return out
		}
	}
	out.Instances = append(out.Instances, inst)
	return out
}

// RemoveInstance 删掉一条实例，返回新配置与是否删到了。
func (c Config) RemoveInstance(id string) (Config, bool) {
	out := c
	list := make([]Instance, 0, len(out.Instances))
	found := false
	for _, inst := range out.Instances {
		if inst.ID == id {
			found = true
			continue
		}
		list = append(list, inst)
	}
	out.Instances = list
	return out, found
}

// ValidWSURL 判断 OneBot 反向 WebSocket 的监听地址是否可用：本应用监听它，
// 只接受 ws://（明文；wss 监听未支持）。
func ValidWSURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "ws"
}

// ValidBaseURL 判断微信基座是否可用：必须是 http/https 且带主机名。
func ValidBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

// ModelFunc 是「把一段对话送进模型，拿回文本」的能力。
// 由 httpapi 装配时注入，本包不依赖 relay / store，便于单独测试。
// prompt 里带外部平台场景与该实例的人设设置；绑定的人设卡内容由 httpapi 从 store 解析。
type ModelFunc func(ctx context.Context, prompt PromptContext, history []HistoryEntry, userText string) (string, error)

// PromptContext 是一次外部回复需要的角色与场景上下文。
type PromptContext struct {
	// Scene 是平台场景说明（平台名、群聊/私聊、附加人设说明）。
	Scene string
	// CardID 绑定的人设卡 id；空串表示跟随应用当前人设卡。
	CardID string
	// WorldSetting / CharacterPrompt 是该实例的独立世界观与人设补充。
	WorldSetting    string
	CharacterPrompt string
}

// Status 是给设置页看的单条实例状态快照。
type Status struct {
	// State 取 stopped / connecting / connected / error。
	State string `json:"state"`
	// Detail 是给人看的一句话说明（连上了 / 连不上时为什么）。
	Detail string `json:"detail"`
	// SelfID 是当前连上的机器人标识（OneBot 的 QQ 号 / iLink 的 bot_id / QQ 的 AppID）。
	SelfID string `json:"selfId"`
	// Nickname 是机器人昵称（OneBot 的 get_login_info 回报；其它平台为空）。
	Nickname string `json:"nickname"`
	// Since 是状态开始时间（Unix 毫秒），用于显示「已连接 3 分钟」。
	Since int64 `json:"since"`
	// LastError 是最近一次失败原因；成功后清空。
	LastError string `json:"lastError"`
	// Messages 是本次连接内已处理的消息数，便于确认链路真的在跑。
	Messages int64 `json:"messages"`
	// Reconnects 是断线重连次数：一直涨说明地址或实现侧有问题。
	Reconnects int64 `json:"reconnects"`
}

// LoginState 是扫码登录的进度（微信 / QQ 官方）。
type LoginState struct {
	// State 取 idle / waiting / scaned / confirmed / expired / error。
	State string `json:"state"`
	// Image 是二维码 PNG 的 data URL，前端直接塞进 <img>。
	Image string `json:"image"`
	// Detail 是给人看的说明。
	Detail string `json:"detail"`
	// BotID 是确认后的机器人标识。
	BotID string `json:"botId"`
}

// 状态机取值。
const (
	StateStopped    = "stopped"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateError      = "error"
)

// Logger 是本包对日志的最小依赖；nil 时静默。
type Logger struct {
	L *logx.Logger
}

func (l Logger) info(format string, args ...any) {
	if l.L != nil {
		l.L.Infof("External", format, args...)
	}
}

func (l Logger) warn(format string, args ...any) {
	if l.L != nil {
		l.L.Warnf("External", format, args...)
	}
}

// statusBox 是 Status 的并发安全容器。
type statusBox struct {
	mu sync.RWMutex
	s  Status
}

func (b *statusBox) set(fn func(*Status)) {
	b.mu.Lock()
	fn(&b.s)
	b.mu.Unlock()
}

func (b *statusBox) get() Status {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.s
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// oneBotEvent 是 OneBot v11 事件的最小投影：只取这里用得到的字段。
// post_type / message_type / raw_message / message 的结构在各实现之间略有差异，
// 所以 message 用 any 收，交给 messageText 统一抽文本。
type oneBotEvent struct {
	PostType    string `json:"post_type"`
	MessageType string `json:"message_type"`
	SubType     string `json:"sub_type"`
	SelfID      int64  `json:"self_id"`
	UserID      int64  `json:"user_id"`
	GroupID     int64  `json:"group_id"`
	MessageID   int64  `json:"message_id"`
	RawMessage  string `json:"raw_message"`
	Message     any    `json:"message"`
	// Sender 只在群消息里出现，用于称呼对方。
	Sender struct {
		UserID   int64  `json:"user_id"`
		Nickname string `json:"nickname"`
		Card     string `json:"card"`
	} `json:"sender"`
}

// messageText 从 OneBot 的 message 字段抽纯文本。
//
// 各实现对 message 的形态不统一：字符串、或者消息段数组 [{type:"text",data:{text:"…"}}]。
// 只抽 text 段：图片/语音/表情既无法送进模型，也不该被当成文字回答。
func messageText(msg any) string {
	switch v := msg.(type) {
	case string:
		return v
	case []any:
		var b strings.Builder
		for _, item := range v {
			seg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if kind, _ := seg["type"].(string); kind != "text" {
				continue
			}
			data, ok := seg["data"].(map[string]any)
			if !ok {
				continue
			}
			if text, ok := data["text"].(string); ok {
				b.WriteString(text)
			}
		}
		return b.String()
	default:
		return ""
	}
}

// mentionSelf 判断群里这条消息是否 @ 了机器人。
// 用消息段里的 at 段判断，而不是在 raw_message 里找 "@机器人"：
// 后者在昵称含空格、或实现把 @ 渲染成 CQ 码时都会失配。
func mentionSelf(msg any, selfID int64) bool {
	segs, ok := msg.([]any)
	if !ok {
		// 字符串形态只可能是 CQ 码或纯文本：按 [CQ:at,qq=<selfID>] 认一次。
		if text, ok := msg.(string); ok && selfID != 0 {
			return strings.Contains(text, fmt.Sprintf("[CQ:at,qq=%d]", selfID))
		}
		return false
	}
	for _, item := range segs {
		seg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if kind, _ := seg["type"].(string); kind != "at" {
			continue
		}
		data, ok := seg["data"].(map[string]any)
		if !ok {
			continue
		}
		qq, _ := data["qq"].(string)
		if qq != "" && qq == fmt.Sprint(selfID) {
			return true
		}
	}
	return false
}

// stripAtSelf 去掉正文里的 @机器人，避免把「@Bot 你好」整句送给模型。
func stripAtSelf(text string, selfID int64) string {
	text = strings.ReplaceAll(text, fmt.Sprintf("[CQ:at,qq=%d]", selfID), "")
	text = strings.ReplaceAll(text, fmt.Sprintf("[CQ:at,qq=%d] ", selfID), "")
	return strings.TrimSpace(text)
}

// HistoryEntry 是每个会话（私聊按用户、群聊按群）保留的一小段上下文。
type HistoryEntry struct {
	Role string
	Text string
}

// historyStore 按会话键保存最近若干轮对话。
// 只放内存：外部平台的对话不属于本应用的数据，重启即清；写盘反而会把它混进备份。
type historyStore struct {
	mu   sync.Mutex
	data map[string][]HistoryEntry
}

func newHistoryStore() *historyStore {
	return &historyStore{data: make(map[string][]HistoryEntry)}
}

// append 追加一条并裁剪到 limit*2 条（一问一答算两条）。
func (h *historyStore) append(key, role, text string, limit int) {
	if limit <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	list := append(h.data[key], HistoryEntry{Role: role, Text: text})
	max := limit * 2
	if len(list) > max {
		list = list[len(list)-max:]
	}
	h.data[key] = list
}

// snapshot 取当前会话的历史副本（调用方随后会追加新消息，不能共享底层数组）。
func (h *historyStore) snapshot(key string) []HistoryEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	src := h.data[key]
	out := make([]HistoryEntry, len(src))
	copy(out, src)
	return out
}

// reset 清掉某个会话的历史（用户要求「重新开始」时用）。
func (h *historyStore) reset(key string) {
	h.mu.Lock()
	delete(h.data, key)
	h.mu.Unlock()
}

// ParseConfig 从设置包里的 JSON 串读配置，并把旧形状迁到实例列表。
//
// 旧形状：三个平台各一个平铺对象（oneBot / weChat / qq），外加更早的「OneBot 字段全在顶层」。
// 迁移时按出现顺序生成实例，id 固定成 "<platform>-legacy"，凭据迁移据此认领旧值。
// 读不出来时回默认值：配置损坏不该让整块功能消失，用户还能在界面上重新填。
func ParseConfig(raw string) Config {
	if strings.TrimSpace(raw) == "" {
		return DefaultConfig()
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &probe) != nil {
		return DefaultConfig()
	}
	if _, ok := probe["instances"]; ok {
		var c Config
		if json.Unmarshal([]byte(raw), &c) != nil {
			return DefaultConfig()
		}
		return c.Normalize()
	}

	// 旧形状 → 实例列表。
	var legacy struct {
		Enabled      bool   `json:"enabled"` // 更早的顶层 OneBot 开关
		WSURL        string `json:"wsUrl"`
		SelfID       string `json:"selfId"`
		Trigger      string `json:"trigger"`
		SystemPrompt string `json:"systemPrompt"`
		ReplyPrefix  string `json:"replyPrefix"`
		MaxContext   int    `json:"maxContext"`

		OneBot *struct {
			Added   bool   `json:"added"`
			Enabled bool   `json:"enabled"`
			Name    string `json:"name"`
			WSURL   string `json:"wsUrl"`
			SelfID  string `json:"selfId"`
		} `json:"oneBot"`
		WeChat *struct {
			Added   bool   `json:"added"`
			Enabled bool   `json:"enabled"`
			Name    string `json:"name"`
			BaseURL string `json:"baseUrl"`
			BotID   string `json:"botId"`
		} `json:"weChat"`
		QQ *struct {
			Added   bool   `json:"added"`
			Enabled bool   `json:"enabled"`
			Name    string `json:"name"`
			AppID   string `json:"appId"`
			Sandbox bool   `json:"sandbox"`
		} `json:"qq"`
	}
	if json.Unmarshal([]byte(raw), &legacy) != nil {
		return DefaultConfig()
	}

	c := DefaultConfig()
	c.Trigger = legacy.Trigger
	c.SystemPrompt = legacy.SystemPrompt
	c.ReplyPrefix = legacy.ReplyPrefix
	c.MaxContext = legacy.MaxContext

	add := func(inst Instance) {
		c.Instances = append(c.Instances, inst.Normalize())
	}
	// 更早的顶层形状没有 oneBot 键，但有 wsUrl：视为一条已添加的 OneBot。
	if legacy.OneBot == nil && strings.TrimSpace(legacy.WSURL) != "" {
		inst := NewInstance(LegacyInstanceID(PlatformOneBotV11), PlatformOneBotV11)
		inst.Enabled = legacy.Enabled
		inst.WSURL = legacy.WSURL
		inst.SelfID = legacy.SelfID
		add(inst)
	}
	if legacy.OneBot != nil && (legacy.OneBot.Added || strings.TrimSpace(legacy.OneBot.WSURL) != "") {
		inst := NewInstance(LegacyInstanceID(PlatformOneBotV11), PlatformOneBotV11)
		inst.Enabled = legacy.OneBot.Enabled
		inst.Name = legacy.OneBot.Name
		inst.WSURL = legacy.OneBot.WSURL
		inst.SelfID = legacy.OneBot.SelfID
		add(inst)
	}
	if legacy.WeChat != nil && (legacy.WeChat.Added || strings.TrimSpace(legacy.WeChat.BaseURL) != "") {
		inst := NewInstance(LegacyInstanceID(PlatformWeChat), PlatformWeChat)
		inst.Enabled = legacy.WeChat.Enabled
		inst.Name = legacy.WeChat.Name
		inst.BaseURL = legacy.WeChat.BaseURL
		inst.BotID = legacy.WeChat.BotID
		add(inst)
	}
	if legacy.QQ != nil && (legacy.QQ.Added || strings.TrimSpace(legacy.QQ.AppID) != "") {
		inst := NewInstance(LegacyInstanceID(PlatformQQ), PlatformQQ)
		inst.Enabled = legacy.QQ.Enabled
		inst.Name = legacy.QQ.Name
		inst.AppID = legacy.QQ.AppID
		inst.Sandbox = legacy.QQ.Sandbox
		add(inst)
	}
	return c.Normalize()
}

// LegacyInstanceID 是旧配置迁移出来的实例 id：凭据迁移按它认领旧值。
func LegacyInstanceID(platform string) string { return platform + "-legacy" }

// MarshalConfig 把配置写回设置包用的 JSON 串。
func MarshalConfig(c Config) string {
	blob, err := json.Marshal(c.Normalize())
	if err != nil {
		return "{}"
	}
	return string(blob)
}
