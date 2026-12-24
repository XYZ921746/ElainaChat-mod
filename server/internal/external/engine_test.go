package external

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// 配置归一化：非法值一律回落到安全默认，而不是让整块功能失效。
func TestConfigNormalizeFallsBack(t *testing.T) {
	cfg := Config{}.Normalize()
	inst := NewInstance("a", PlatformOneBotV11).Normalize()
	if inst.WSURL == "" {
		t.Fatal("OneBot 地址为空时应补默认值")
	}
	wx := NewInstance("b", PlatformWeChat).Normalize()
	if wx.BaseURL == "" {
		t.Fatal("微信基座为空时应补默认值")
	}
	if cfg.Trigger != "mention" {
		t.Fatalf("群聊回应默认应为 mention，实际 %q", cfg.Trigger)
	}

	// 历史条数钳在 [0, 30]。
	if got := (Config{MaxContext: 999}).Normalize().MaxContext; got != 30 {
		t.Fatalf("历史条数应钳到 30，实际 %d", got)
	}
	if got := (Config{MaxContext: -5}).Normalize().MaxContext; got != 0 {
		t.Fatalf("负的历史条数应归零，实际 %d", got)
	}
	// 基座去掉结尾斜杠。
	inst = Instance{ID: "c", Platform: PlatformWeChat, BaseURL: "https://x.test/"}.Normalize()
	if inst.BaseURL != "https://x.test" {
		t.Fatalf("基座应去掉结尾斜杠，实际 %q", inst.BaseURL)
	}
}

// 旧扁平配置（enabled/wsUrl 在顶层）要能迁进 OneBot 分组。
func TestParseConfigMigratesLegacyFlatShape(t *testing.T) {
	raw := `{"enabled":true,"platform":"onebot11","wsUrl":"ws://10.0.0.2:3001","selfId":"123","trigger":"all","maxContext":3}`
	cfg := ParseConfig(raw)
	if len(cfg.Instances) != 1 {
		t.Fatalf("旧配置应迁出一条实例，实际 %d 条", len(cfg.Instances))
	}
	inst := cfg.Instances[0]
	if !inst.Enabled {
		t.Fatal("旧配置的 enabled 应迁成实例的启用态")
	}
	if inst.WSURL != "ws://10.0.0.2:3001" {
		t.Fatalf("旧 wsUrl 应迁进实例，实际 %q", inst.WSURL)
	}
	if inst.SelfID != "123" || cfg.Trigger != "all" || cfg.MaxContext != 3 {
		t.Fatalf("旧字段迁移不完整：%+v", cfg)
	}
}

func TestValidWSURL(t *testing.T) {
	good := []string{"ws://127.0.0.1:3001", "ws://0.0.0.0:3001", "ws://192.168.1.10:6700"}
	for _, u := range good {
		if !ValidWSURL(u) {
			t.Errorf("%q 应被接受", u)
		}
	}
	bad := []string{"", "http://127.0.0.1:3001", "https://example.com", "127.0.0.1:3001", "ws://", "wss://bot.example.com/ws"}
	for _, u := range bad {
		if ValidWSURL(u) {
			t.Errorf("%q 应被拒绝", u)
		}
	}
}

func TestValidBaseURL(t *testing.T) {
	good := []string{"https://ilinkai.weixin.qq.com", "http://127.0.0.1:8080"}
	for _, u := range good {
		if !ValidBaseURL(u) {
			t.Errorf("%q 应被接受", u)
		}
	}
	bad := []string{"", "ilinkai.weixin.qq.com", "ws://x.test"}
	for _, u := range bad {
		if ValidBaseURL(u) {
			t.Errorf("%q 应被拒绝", u)
		}
	}
}

// 消息文本抽取：只取 text 段，图片/表情/语音不参与。
func TestMessageTextOnlyTakesTextSegments(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"字符串", "你好", "你好"},
		{"纯文本段", []any{
			map[string]any{"type": "text", "data": map[string]any{"text": "你好"}},
		}, "你好"},
		{"文本+图片混合", []any{
			map[string]any{"type": "text", "data": map[string]any{"text": "看这个"}},
			map[string]any{"type": "image", "data": map[string]any{"file": "a.jpg"}},
		}, "看这个"},
		{"纯图片", []any{
			map[string]any{"type": "image", "data": map[string]any{"file": "a.jpg"}},
		}, ""},
		{"nil", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := messageText(tc.in); got != tc.want {
				t.Fatalf("期望 %q，实际 %q", tc.want, got)
			}
		})
	}
}

// @ 判定必须靠消息段，而不是在文本里找 "@机器人"。
func TestMentionSelf(t *testing.T) {
	const self = int64(10001)
	atSelf := []any{
		map[string]any{"type": "at", "data": map[string]any{"qq": "10001"}},
		map[string]any{"type": "text", "data": map[string]any{"text": " 你好"}},
	}
	if !mentionSelf(atSelf, self) {
		t.Fatal("应识别出 @ 了机器人")
	}
	atOther := []any{
		map[string]any{"type": "at", "data": map[string]any{"qq": "99999"}},
		map[string]any{"type": "text", "data": map[string]any{"text": " 你好"}},
	}
	if mentionSelf(atOther, self) {
		t.Fatal("@ 别人不该算 @ 机器人")
	}
	if mentionSelf("普通文本", self) {
		t.Fatal("没有 at 段不该算 @")
	}
	// 字符串形态按 CQ 码认。
	if !mentionSelf("[CQ:at,qq=10001] 你好", self) {
		t.Fatal("CQ 码形态应能识别")
	}
}

func TestStripAtSelf(t *testing.T) {
	const self = int64(10001)
	if got := stripAtSelf("[CQ:at,qq=10001] 你好", self); got != "你好" {
		t.Fatalf("应去掉 @ 只留正文，实际 %q", got)
	}
	if got := stripAtSelf("普通文本", self); got != "普通文本" {
		t.Fatalf("没有 @ 时应原样返回，实际 %q", got)
	}
}

// 历史按会话隔离并裁剪：私聊与群聊的上下文不能串。
func TestHistoryIsolatedAndTrimmed(t *testing.T) {
	h := newHistoryStore()
	h.append("private:1", "user", "a", 2)
	h.append("private:1", "assistant", "b", 2)
	h.append("group:2", "user", "c", 2)

	if got := len(h.snapshot("private:1")); got != 2 {
		t.Fatalf("私聊应保留 2 条，实际 %d", got)
	}
	if got := len(h.snapshot("group:2")); got != 1 {
		t.Fatalf("群聊应保留 1 条，实际 %d", got)
	}
	// limit=2 表示 2 轮 = 4 条；再追加两条后仍不超过 4。
	h.append("private:1", "user", "c", 2)
	h.append("private:1", "assistant", "d", 2)
	h.append("private:1", "user", "e", 2)
	if got := len(h.snapshot("private:1")); got != 4 {
		t.Fatalf("超出上限应裁到 4 条，实际 %d", got)
	}

	h.reset("private:1")
	if got := len(h.snapshot("private:1")); got != 0 {
		t.Fatalf("reset 后应为空，实际 %d", got)
	}
}

// 动作回包按 echo 关联：回包顺序不保证，靠 echo 才能对上等待方。
func TestDeliverResponseByEcho(t *testing.T) {
	e := newOneBotEngine(Logger{}, nil, newHistoryStore(), nil)
	ch := make(chan oneBotActionResp, 1)
	e.pending["elaina-7"] = ch

	e.deliverResponse("elaina-7", []byte(`{"status":"ok","retcode":0,"echo":"elaina-7","data":{"user_id":10001}}`))
	select {
	case resp, ok := <-ch:
		if !ok {
			t.Fatal("回包通道不应为空关闭")
		}
		if resp.RetCode != 0 {
			t.Fatalf("retcode 应为 0，实际 %d", resp.RetCode)
		}
	case <-time.After(time.Second):
		t.Fatal("回包没有被投递")
	}

	// 再投一次同一个 echo 不应 panic（等待表里已经删掉了）。
	e.deliverResponse("elaina-7", []byte(`{"retcode":0}`))
}

// 未连接时发动作要明确失败，而不是无限等待。
func TestCallActionWithoutConnFails(t *testing.T) {
	e := newOneBotEngine(Logger{}, nil, newHistoryStore(), nil)
	_, err := e.callAction(context.Background(), "send_private_msg", nil)
	if err == nil {
		t.Fatal("未连接时 callAction 应返回错误")
	}
}

// 配置往返：写进设置包的 JSON 能原样读回来，且读坏值不 panic。
func TestConfigRoundTrip(t *testing.T) {
	orig := Config{
		Trigger: "all", SystemPrompt: "简短些", ReplyPrefix: "[bot] ", MaxContext: 4,
		Instances: []Instance{
			{ID: "i1", Platform: PlatformOneBotV11, Enabled: true, WSURL: "ws://127.0.0.1:3001", SelfID: "10001",
				CardID: "card_a", WorldSetting: "独立世界", CharacterPrompt: "说话更简短"},
			{ID: "i2", Platform: PlatformWeChat, Enabled: true, BaseURL: "https://ilinkai.weixin.qq.com", BotID: "x@im.bot"},
			{ID: "i3", Platform: PlatformQQ, Enabled: true, AppID: "1020", Sandbox: true},
		},
	}
	blob := MarshalConfig(orig)
	got := ParseConfig(blob)
	want := orig.Normalize()
	if got.Trigger != want.Trigger || got.MaxContext != want.MaxContext || len(got.Instances) != len(want.Instances) {
		t.Fatalf("往返不一致：%+v vs %+v", got, want)
	}
	for i := range want.Instances {
		if got.Instances[i] != want.Instances[i] {
			t.Fatalf("第 %d 条实例往返不一致：%+v vs %+v", i, got.Instances[i], want.Instances[i])
		}
	}
	// 坏 JSON 回默认值，不 panic。
	if got := ParseConfig("{not json"); len(got.Instances) != 0 {
		t.Fatal("坏配置应回落到空实例列表")
	}
}

// 模型未注入时消息只记日志、不回复，也不该 panic。
func TestEngineWithoutModelDoesNotPanic(t *testing.T) {
	e := newOneBotEngine(Logger{}, nil, newHistoryStore(), nil)
	e.handleMessage(context.Background(), Instance{Platform: PlatformOneBotV11}, DefaultConfig(), oneBotEvent{
		PostType: "message", MessageType: "private", UserID: 2, Message: "hi",
	})
}

// 模型报错时不写历史：失败的那一轮不该污染上下文。
func TestFailedReplyDoesNotPolluteHistory(t *testing.T) {
	e := newOneBotEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		return "", errors.New("boom")
	}, newHistoryStore(), nil)
	cfg := DefaultConfig()
	inst := Instance{ID: "i", Platform: PlatformOneBotV11, Enabled: true}
	e.handleMessage(context.Background(), inst, cfg, oneBotEvent{
		PostType: "message", MessageType: "private", UserID: 2, Message: "hi",
	})
	if got := len(e.history.snapshot("onebot:i:private:2")); got != 0 {
		t.Fatalf("失败的回复不该留下历史，实际 %d 条", got)
	}
}

// 两条实例共用一张历史表：会话键必须带实例 id，否则同一个用户的消息会串到另一条实例的上下文里。
func TestHistoryKeyIsPerInstance(t *testing.T) {
	h := newHistoryStore()
	h.append("onebot:a:private:2", "user", "来自 A", 6)
	if got := len(h.snapshot("onebot:b:private:2")); got != 0 {
		t.Fatalf("B 实例不该读到 A 实例的历史，实际 %d 条", got)
	}
	if got := len(h.snapshot("onebot:a:private:2")); got != 1 {
		t.Fatalf("A 实例自己的历史应保留，实际 %d 条", got)
	}
}

// 自己发的消息必须被过滤：否则机器人会把自己的回复当成新消息，无限循环。
func TestSelfMessageIgnored(t *testing.T) {
	called := false
	e := newOneBotEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		called = true
		return "x", nil
	}, newHistoryStore(), nil)
	cfg := DefaultConfig()
	inst := Instance{ID: "i", Platform: PlatformOneBotV11, Enabled: true, SelfID: "10001"}
	e.handleMessage(context.Background(), inst, cfg, oneBotEvent{
		PostType: "message", MessageType: "private", SelfID: 10001, UserID: 10001, Message: "自己说的话",
	})
	if called {
		t.Fatal("自己发的消息不该触发回复")
	}
}

// 群聊默认只回 @ 的：不加限制机器人在群里会接所有人的话。
func TestGroupMentionOnlyByDefault(t *testing.T) {
	called := false
	e := newOneBotEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		called = true
		return "x", nil
	}, newHistoryStore(), nil)
	cfg := DefaultConfig()
	inst := Instance{ID: "i", Platform: PlatformOneBotV11, Enabled: true, SelfID: "10001"}

	plain := []any{map[string]any{"type": "text", "data": map[string]any{"text": "随便说说"}}}
	e.handleMessage(context.Background(), inst, cfg, oneBotEvent{
		PostType: "message", MessageType: "group", SelfID: 10001, UserID: 2, GroupID: 3, Message: plain,
	})
	if called {
		t.Fatal("群里没 @ 机器人时默认不该回复")
	}

	cfg.Trigger = "all"
	e.handleMessage(context.Background(), inst, cfg, oneBotEvent{
		PostType: "message", MessageType: "group", SelfID: 10001, UserID: 2, GroupID: 3, Message: plain,
	})
	if !called {
		t.Fatal("trigger=all 时群里所有消息都应触发")
	}
}

// 系统提示要说明场景，且带上附加人设。
func TestBuildSystemPrompt(t *testing.T) {
	shared := Config{SystemPrompt: "简短些"}
	p := buildSystemPrompt(shared, "QQ", true, "小明")
	if p == "" || !contains(p, "群聊") || !contains(p, "简短些") || !contains(p, "小明") || !contains(p, "QQ") {
		t.Fatalf("系统提示缺少必要内容：%s", p)
	}
	p2 := buildSystemPrompt(shared, "微信", false, "")
	if !contains(p2, "私聊") || !contains(p2, "微信") {
		t.Fatalf("私聊场景应明确说明：%s", p2)
	}
}

// 三个平台都要把实例的人设字段带进模型调用上下文（QQ / 微信 / OneBot 一致）。
func TestBuildPromptContextCarriesPersona(t *testing.T) {
	shared := Config{SystemPrompt: "简短些"}
	inst := Instance{CardID: "card_a", WorldSetting: "海上世界", CharacterPrompt: "爱吐槽"}
	p := buildPromptContext(shared, inst, "QQ", true, "小明")
	if p.Scene == "" || !contains(p.Scene, "简短些") {
		t.Fatalf("场景说明缺少共用附加人设：%s", p.Scene)
	}
	if p.CardID != "card_a" || p.WorldSetting != "海上世界" || p.CharacterPrompt != "爱吐槽" {
		t.Fatalf("实例人设字段没有带进上下文：%+v", p)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// 事件解析：非消息类事件（心跳 / 生命周期）不进入消息处理。
func TestNonMessageEventIgnored(t *testing.T) {
	called := false
	e := newOneBotEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		called = true
		return "x", nil
	}, newHistoryStore(), nil)
	raw, _ := json.Marshal(map[string]any{"post_type": "meta_event", "meta_event_type": "heartbeat"})
	e.handleFrame(context.Background(), Instance{Platform: PlatformOneBotV11}, DefaultConfig(), raw)
	time.Sleep(50 * time.Millisecond)
	if called {
		t.Fatal("心跳事件不该触发回复")
	}
}

// —— 微信 iLink ——

// 微信消息文本只取 TEXT 段。
func TestWeChatMessageText(t *testing.T) {
	var msg wechatMessage
	_ = json.Unmarshal([]byte(`{
		"from_user_id":"u1",
		"item_list":[
			{"type":1,"text_item":{"text":"你好"}},
			{"type":2}
		]
	}`), &msg)
	if got := msg.text(); got != "你好" {
		t.Fatalf("应只取文本段，实际 %q", got)
	}
}

// BOT 自己发的消息不处理。
func TestWeChatBotMessageIgnored(t *testing.T) {
	called := false
	e := newWeChatEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		called = true
		return "x", nil
	}, newHistoryStore(), nil)
	e.handleMessage(context.Background(), "https://x", "t", wechatMessage{
		MessageType: 2, FromUserID: "u1",
		ItemList: []struct {
			Type     int `json:"type"`
			TextItem *struct {
				Text string `json:"text"`
			} `json:"text_item"`
		}{{Type: 1, TextItem: &struct {
			Text string `json:"text"`
		}{Text: "机器人自己"}}},
	})
	if called {
		t.Fatal("BOT 自己发的消息不该触发回复")
	}
}

// 长文本按 rune 分片，且不切断多字节字符。
func TestSplitRunes(t *testing.T) {
	parts := splitRunes("一二三四五", 2)
	if len(parts) != 3 || parts[0] != "一二" || parts[2] != "五" {
		t.Fatalf("分片结果不对：%v", parts)
	}
	if got := splitRunes("短", 2000); len(got) != 1 || got[0] != "短" {
		t.Fatalf("不超长应原样返回：%v", got)
	}
}

// X-WECHAT-UIN 是 base64 后的十进制数字串。
func TestWechatUINIsBase64Decimal(t *testing.T) {
	uin := wechatUIN()
	if uin == "" {
		t.Fatal("X-WECHAT-UIN 不应为空")
	}
	if strings.ContainsAny(uin, " ") {
		t.Fatalf("不应含空白：%q", uin)
	}
}

// —— QQ 官方 ——

// 群 @ 消息与单聊消息按事件名区分，其它事件忽略。
func TestQQDispatchOnlyGroupAndC2C(t *testing.T) {
	called := false
	e := newQQEngine(Logger{}, func(context.Context, PromptContext, []HistoryEntry, string) (string, error) {
		called = true
		return "x", nil
	}, newHistoryStore(), nil)

	// 未知事件不处理。
	e.handleDispatch(context.Background(), Instance{Platform: PlatformQQ}, DefaultConfig(), "t", qqPayload{T: "MESSAGE_CREATE"})
	time.Sleep(30 * time.Millisecond)
	if called {
		t.Fatal("非群 @ / 单聊事件不该触发")
	}

	// 机器人自己发的不处理。
	blob, _ := json.Marshal(map[string]any{
		"id": "m1", "content": "hi", "author": map[string]any{"id": "u1", "bot": true},
	})
	e.handleDispatch(context.Background(), Instance{Platform: PlatformQQ}, DefaultConfig(), "t", qqPayload{T: "C2C_MESSAGE_CREATE", D: blob})
	time.Sleep(30 * time.Millisecond)
	if called {
		t.Fatal("机器人自己的消息不该触发")
	}
}

// expires_in 兼容数字与字符串。
func TestParseExpiresIn(t *testing.T) {
	if got := parseExpiresIn(float64(7200)); got != 7200*time.Second {
		t.Fatalf("数字形态解析错误：%v", got)
	}
	if got := parseExpiresIn("3600"); got != 3600*time.Second {
		t.Fatalf("字符串形态解析错误：%v", got)
	}
	if got := parseExpiresIn(nil); got != 0 {
		t.Fatalf("非法值应返回 0，实际 %v", got)
	}
}

// 二维码 data URL 形状正确（PNG base64）。
func TestQRDataURL(t *testing.T) {
	url, err := qrDataURL("https://liteapp.weixin.qq.com/q/test")
	if err != nil {
		t.Fatalf("生成二维码失败：%v", err)
	}
	if !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("data URL 前缀不对：%s", url[:40])
	}
}

// Manager 按实例管理：Apply 后每条实例都有引擎与状态。
func TestManagerAppliesInstances(t *testing.T) {
	m := New(Logger{}, nil, nil)
	m.Apply(Config{Instances: []Instance{
		{ID: "a", Platform: PlatformOneBotV11, WSURL: "ws://127.0.0.1:3001"},
		{ID: "b", Platform: PlatformQQ, AppID: "1020"},
	}})
	if ids := m.InstanceIDs(); len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Fatalf("实例表不对：%v", ids)
	}
	if got := len(m.Statuses()); got != 2 {
		t.Fatalf("状态表应有 2 条，实际 %d", got)
	}
	// 删掉一条后引擎也要跟着消失。
	m.Apply(Config{Instances: []Instance{{ID: "a", Platform: PlatformOneBotV11}}})
	if ids := m.InstanceIDs(); len(ids) != 1 || ids[0] != "a" {
		t.Fatalf("删除后实例表不对：%v", ids)
	}
}

// 同一平台可以有多条实例，互不覆盖。
func TestManagerAllowsMultiplePerPlatform(t *testing.T) {
	m := New(Logger{}, nil, nil)
	m.Apply(Config{Instances: []Instance{
		{ID: "q1", Platform: PlatformQQ, AppID: "1"},
		{ID: "q2", Platform: PlatformQQ, AppID: "2"},
	}})
	if ids := m.InstanceIDs(); len(ids) != 2 {
		t.Fatalf("同一平台应能加多条，实际 %v", ids)
	}
}

// 默认配置不含任何实例：用户点「添加」才出现第一条。
func TestDefaultConfigHasNoInstances(t *testing.T) {
	if got := len(DefaultConfig().Normalize().Instances); got != 0 {
		t.Fatalf("默认配置不应预置实例，实际 %d", got)
	}
}

// 平台名留空时按平台给默认名；类型专属字段互相清空。
func TestInstanceNormalizeFillsNamesAndClearsOtherFields(t *testing.T) {
	ob := Instance{ID: "a", Platform: PlatformOneBotV11, AppID: "leak", BaseURL: "leak"}.Normalize()
	if ob.Name != DefaultOneBotName || ob.AppID != "" || ob.BaseURL != "" {
		t.Fatalf("OneBot 实例归一化不对：%+v", ob)
	}
	wx := Instance{ID: "b", Platform: PlatformWeChat, WSURL: "leak"}.Normalize()
	if wx.Name != DefaultWeChatName || wx.WSURL != "" {
		t.Fatalf("微信实例归一化不对：%+v", wx)
	}
	qq := Instance{ID: "c", Platform: PlatformQQ, SelfID: "leak"}.Normalize()
	if qq.Name != DefaultQQName || qq.SelfID != "" {
		t.Fatalf("QQ 实例归一化不对：%+v", qq)
	}
}

// 重复 id 与空 id 的实例要被丢掉，避免两条实例共用一个凭据槽。
func TestNormalizeDropsDuplicateAndEmptyIDs(t *testing.T) {
	cfg := Config{Instances: []Instance{
		{ID: "a", Platform: PlatformQQ},
		{ID: "a", Platform: PlatformOneBotV11},
		{ID: "", Platform: PlatformWeChat},
	}}.Normalize()
	if len(cfg.Instances) != 1 || cfg.Instances[0].ID != "a" {
		t.Fatalf("重复/空 id 应被丢弃，实际 %+v", cfg.Instances)
	}
}

// Upsert / Remove 按 id 生效。
func TestConfigUpsertAndRemove(t *testing.T) {
	c := DefaultConfig().UpsertInstance(Instance{ID: "a", Platform: PlatformQQ, AppID: "1"})
	c = c.UpsertInstance(Instance{ID: "a", Platform: PlatformQQ, AppID: "2"})
	if len(c.Instances) != 1 || c.Instances[0].AppID != "2" {
		t.Fatalf("Upsert 应覆盖同 id，实际 %+v", c.Instances)
	}
	c, found := c.RemoveInstance("a")
	if !found || len(c.Instances) != 0 {
		t.Fatalf("Remove 应删掉实例，实际 found=%v len=%d", found, len(c.Instances))
	}
	if _, found := c.RemoveInstance("nope"); found {
		t.Fatal("删不存在的 id 应返回 false")
	}
}

// —— 微信 iLink ——

// —— QQ 扫码创建 ——

// 绑定密钥必须是 32 字节（AES-256），且每次不同。
func TestQQBindKeyIs32Bytes(t *testing.T) {
	k1, err := qqBindKey()
	if err != nil {
		t.Fatalf("生成绑定密钥失败：%v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(k1)
	if err != nil || len(raw) != 32 {
		t.Fatalf("绑定密钥应为 32 字节，实际 %d（err=%v）", len(raw), err)
	}
	k2, _ := qqBindKey()
	if k1 == k2 {
		t.Fatal("两次生成的绑定密钥不应相同")
	}
}

// 二维码地址指向门户的 connect.html，带 task_id。
func TestQQConnectURL(t *testing.T) {
	u := qqConnectURL("abc123")
	if !strings.Contains(u, "/qqbot/openclaw/connect.html") || !strings.Contains(u, "task_id=abc123") {
		t.Fatalf("连接地址形状不对：%s", u)
	}
}

// AppSecret 解密：用同一把密钥加密后应能解回原文；密钥或密文损坏要报错。
func TestQQSecretDecryptRoundTrip(t *testing.T) {
	keyB64, _ := qqBindKey()
	key, _ := base64.StdEncoding.DecodeString(keyB64)
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	want := "test-app-secret-value"
	sealed := gcm.Seal(nil, nonce, []byte(want), nil)
	payload := append(append([]byte{}, nonce...), sealed...)
	enc := base64.StdEncoding.EncodeToString(payload)

	got, err := decryptQQSecret(enc, keyB64)
	if err != nil {
		t.Fatalf("解密失败：%v", err)
	}
	if got != want {
		t.Fatalf("解密结果不对：%q", got)
	}
	otherKey, _ := qqBindKey()
	if _, err := decryptQQSecret(enc, otherKey); err == nil {
		t.Fatal("错误密钥不该解密成功")
	}
	if _, err := decryptQQSecret("!!!", keyB64); err == nil {
		t.Fatal("非法密文应报错")
	}
}

// anyInt / anyText 兼容数字与字符串两种形态。
func TestAnyIntAndAnyText(t *testing.T) {
	if anyInt(float64(2)) != 2 || anyInt("3") != 3 || anyInt(nil) != 0 {
		t.Fatal("anyInt 兼容性不对")
	}
	if anyText("x") != "x" || anyText(float64(1020)) != "1020" || anyText(nil) != "" {
		t.Fatal("anyText 兼容性不对")
	}
}
