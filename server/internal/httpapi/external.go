package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"elainachat/server/internal/external"
	"elainachat/server/internal/relay"
	"elainachat/server/internal/store"
)

// 外部接口的配置存在设置包里的这个键。
// 与其它设置同一条通路：随 elaina_open_settings 保存，导入备份时一起走。
const externalConfigKey = "elaina_external_bridge"

// 凭据不在这里：所有实例的凭据装在密钥表的这一个键下（{ 实例id: 凭据 }），
// 与 chatProviderKeys 同一种形状。为什么不是「一个实例一个密钥名」——密钥名受两端白名单约束
// （前端 API_SECRET_NAMES、Android ALLOWED_NAMES 都是固定清单），不能按实例动态生成。
const externalSecretsKey = "externalSecrets"

// initExternal 在服务启动时按已保存的配置决定是否自动连接。
// 失败只记日志、不影响启动：外部接口是可选能力，坏掉不该拖垮应用。
// StartExternal 是给入口调用的公开版本：服务就绪后按已保存配置决定是否自动连接。
func (s *Server) StartExternal() { s.initExternal() }

func (s *Server) initExternal() {
	if s.external == nil {
		return
	}
	cfg := s.loadExternalConfig()
	// 即使当前没有启用实例也要 Apply：Manager 需要为关闭的实例保留引擎，
	// 否则重启后用户对一条未启用实例点「扫码登录」会得到“这条接口不存在”。
	s.external.Apply(cfg)
	enabled := 0
	for _, inst := range cfg.Instances {
		if inst.Enabled {
			enabled++
		}
	}
	if enabled > 0 {
		s.log.Infof("External", "按已保存的配置启动外部接口：%d 条启用", enabled)
	}
}

// loadExternalConfig 从设置包读配置；读不到时回默认值。
// 顺带把旧版「每平台一个密钥名」的凭据迁进按实例存的表：只迁一次（迁完表里就有了）。
func (s *Server) loadExternalConfig() external.Config {
	values, err := s.store.Load()
	if err != nil {
		return external.DefaultConfig()
	}
	cfg := external.ParseConfig(values[externalConfigKey])
	s.migrateExternalSecrets(cfg)
	return cfg
}

// legacySecretForPlatform 是旧版每平台一个凭据名。只用于一次性迁移。
func legacySecretForPlatform(platform string) string {
	switch platform {
	case external.PlatformOneBotV11:
		return "onebotAccessToken"
	case external.PlatformWeChat:
		return "wechatBotToken"
	case external.PlatformQQ:
		return "qqBotAppSecret"
	}
	return ""
}

// migrateExternalSecrets 把旧密钥名下的凭据搬进按实例存的表。
// 认领者只可能是迁移出来的那条实例（id 形如 "<platform>-legacy"），
// 且表里已有该实例凭据时不覆盖（用户已经在新界面重填过）。
func (s *Server) migrateExternalSecrets(cfg external.Config) {
	table := s.externalSecretTable()
	changed := false
	for _, inst := range cfg.Instances {
		if inst.ID != external.LegacyInstanceID(inst.Platform) {
			continue
		}
		if strings.TrimSpace(table[inst.ID]) != "" {
			continue
		}
		legacy := strings.TrimSpace(s.store.SecretForRef("setting:" + legacySecretForPlatform(inst.Platform)))
		if legacy == "" {
			continue
		}
		table[inst.ID] = legacy
		changed = true
	}
	if !changed {
		return
	}
	blob, err := json.Marshal(table)
	if err != nil {
		return
	}
	if err := s.applySecretRefs(map[string]string{"setting:" + externalSecretsKey: string(blob)}, false); err != nil {
		s.log.Warnf("External", "迁移旧版外部接口凭据失败（下次启动重试）：%v", err)
	}
}

// saveExternalConfig 把配置写回设置包。
// 只改这一个键（MergeAndSave 按键合并）：整包重写会覆盖页面同时保存的其它设置。
func (s *Server) saveExternalConfig(cfg external.Config) error {
	value := external.MarshalConfig(cfg)
	_, err := s.store.MergeAndSave(map[string]*string{externalConfigKey: &value})
	return err
}

// persistExternalInstance 把扫码登录改写的实例字段写回设置包。
// 登录发生在引擎内部（拿到 token / AppID 后立即连），页面此刻可能已经关了，
// 所以不能指望页面再提交一次配置 —— 这里直接按键合并写回。
func (s *Server) persistExternalInstance(inst external.Instance) {
	cfg := s.loadExternalConfig()
	// 扫码轮询还在跑时实例可能已经被删掉：此时写回会把已删除的实例重新加回配置，
	// 而它的引擎已经不在 Manager 里，变成一条谁也管不到的“幽灵实例”。
	if _, ok := cfg.FindInstance(inst.ID); !ok {
		s.log.Warnf("External", "忽略已删除实例的扫码登录写回：%s", inst.ID)
		return
	}
	cfg = cfg.UpsertInstance(inst).Normalize()
	if err := s.saveExternalConfig(cfg); err != nil {
		s.log.Warnf("External", "扫码登录后保存配置失败（本次会话仍可用）：%v", err)
	}
}

// externalSecretTable 读出「实例 id → 凭据」整张表。
func (s *Server) externalSecretTable() map[string]string {
	out := map[string]string{}
	raw := strings.TrimSpace(s.store.SecretForRef("setting:" + externalSecretsKey))
	if raw == "" {
		return out
	}
	if json.Unmarshal([]byte(raw), &out) != nil {
		return map[string]string{}
	}
	return out
}

// externalSecretStore 是本包写凭据的适配器：落到密钥表（服务模式经内存覆盖层 + Keystore）。
type externalSecretStore struct{ s *Server }

func (e externalSecretStore) Get(ref string) string {
	return strings.TrimSpace(e.s.store.SecretForRef(ref))
}

func (e externalSecretStore) Set(ref string, value string) error {
	return e.s.applySecretRefs(map[string]string{ref: value}, false)
}

func (e externalSecretStore) Clear(ref string) error {
	return e.s.applySecretRefs(map[string]string{ref: ""}, false)
}

// buildExternalModelFunc 把「外部消息 → 模型回复」接到默认对话模型上。
//
// 复用页面同一份配置（defaultChatModel + chatProviders + 密钥表），
// 不另设一套模型设置：用户在设置里换默认模型，外部接口自然跟着换。
func (s *Server) buildExternalModelFunc() external.ModelFunc {
	return func(ctx context.Context, prompt external.PromptContext, history []external.HistoryEntry, userText string) (string, error) {
		provider, model, ok := s.defaultChatProvider()
		if !ok {
			return "", errNoChatModel
		}
		messages := make([]map[string]any, 0, len(history)+2)
		if sys := s.buildExternalSystemPrompt(prompt); sys != "" {
			messages = append(messages, map[string]any{"role": "system", "content": sys})
		}
		for _, item := range history {
			role := "user"
			if item.Role == "assistant" {
				role = "assistant"
			}
			messages = append(messages, map[string]any{"role": role, "content": item.Text})
		}
		messages = append(messages, map[string]any{"role": "user", "content": userText})

		return s.relay.CompleteChat(ctx, relay.CompleteRequest{
			BaseURL:   provider.BaseURL,
			APIFormat: provider.APIFormat,
			KeyRef:    "provider:" + provider.ID,
			Model:     model,
			Messages:  messages,
		})
	}
}

// externalCard 是外部接口人设解析用到的人设卡字段。
type externalCard struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Title           string `json:"title"`
	WorldSetting    string `json:"worldSetting"`
	CharacterPrompt string `json:"characterPrompt"`
}

// resolveExternalCard 从 store 的人设卡数据里取出生效的那张：
// 指定 id 且存在就用它；空 id 或指定 id 已删（同页面 effectiveCardForConversation 的口径）回落到全局当前卡。
func (s *Server) resolveExternalCard(cardID string) (externalCard, bool) {
	values, err := s.store.Load()
	if err != nil {
		return externalCard{}, false
	}
	var cards []externalCard
	if raw := strings.TrimSpace(values[store.CharacterListKey]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cards)
	}
	if len(cards) == 0 {
		if raw := strings.TrimSpace(values[store.CharacterActiveKey]); raw != "" {
			var legacy externalCard
			if json.Unmarshal([]byte(raw), &legacy) == nil && strings.TrimSpace(legacy.Name) != "" {
				cards = []externalCard{legacy}
			}
		}
	}
	if len(cards) == 0 {
		return externalCard{}, false
	}
	if want := strings.TrimSpace(cardID); want != "" {
		for _, card := range cards {
			if strings.TrimSpace(card.ID) == want {
				return card, true
			}
		}
	}
	current := strings.TrimSpace(values[store.CharacterCurrentKey])
	for _, card := range cards {
		if strings.TrimSpace(card.ID) == current {
			return card, true
		}
	}
	return cards[0], true
}

// buildExternalSystemPrompt 拼外部接口的一条 system 消息：人设卡（或回落的全局卡）+ 实例独立世界观/人设补充 + 平台场景说明。
func (s *Server) buildExternalSystemPrompt(p external.PromptContext) string {
	parts := make([]string, 0, 4)
	if card, ok := s.resolveExternalCard(p.CardID); ok {
		name := strings.TrimSpace(card.Name)
		title := strings.TrimSpace(card.Title)
		character := strings.TrimSpace(card.CharacterPrompt)
		world := strings.TrimSpace(card.WorldSetting)
		if name != "" || title != "" || character != "" {
			var b strings.Builder
			b.WriteString("# 角色卡\n")
			if name != "" {
				b.WriteString("角色名：" + name + "\n")
			}
			if title != "" {
				b.WriteString("称号：" + title + "\n")
			}
			if character != "" {
				b.WriteString(character)
			}
			if name != "" {
				b.WriteString("\n\n你就是「" + name + "」本人：按这个角色的身份、性格与口吻说话，始终以角色本人回应。")
			}
			parts = append(parts, strings.TrimSpace(b.String()))
		}
		if world != "" {
			parts = append(parts, "# 世界观设定\n"+world)
		}
	}
	customWorld := strings.TrimSpace(p.WorldSetting)
	customCharacter := strings.TrimSpace(p.CharacterPrompt)
	if customWorld != "" || customCharacter != "" {
		var b strings.Builder
		b.WriteString("# 当前接口专属设定（仅这个外部接口有效）\n")
		if customWorld != "" {
			b.WriteString("【独立世界观】\n" + customWorld + "\n")
		}
		if customCharacter != "" {
			b.WriteString("【独立人设补充】\n" + customCharacter)
		}
		parts = append(parts, strings.TrimSpace(b.String()))
	}
	if scene := strings.TrimSpace(p.Scene); scene != "" {
		parts = append(parts, scene)
	}
	return strings.Join(parts, "\n\n")
}

// errNoChatModel 表示还没配默认对话模型：外部接口能连上，但回不了话。
var errNoChatModel = errorString("还没有设置默认对话模型，外部消息无法自动回复")

type errorString string

func (e errorString) Error() string { return string(e) }

// chatProvider 是服务端视角下的一个对话提供商。
type chatProvider struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	BaseURL   string `json:"baseUrl"`
	APIFormat string `json:"apiFormat"`
}

// defaultChatProvider 从设置包解析「当前默认对话模型」对应的提供商。
// 解析口径与页面一致：defaultChatModel 给 providerId + model，
// 提供商本体在 chatProviders 数组里按 id 找。
func (s *Server) defaultChatProvider() (chatProvider, string, bool) {
	values, err := s.store.Load()
	if err != nil {
		return chatProvider{}, "", false
	}
	settings, ok := store.ParseSettings(values[store.SettingsKey])
	if !ok {
		return chatProvider{}, "", false
	}
	pair, ok := settings["defaultChatModel"].(map[string]any)
	if !ok {
		return chatProvider{}, "", false
	}
	providerID := strings.TrimSpace(anyString(pair["providerId"]))
	model := strings.TrimSpace(anyString(pair["model"]))
	if providerID == "" || model == "" {
		return chatProvider{}, "", false
	}
	list, ok := settings["chatProviders"].([]any)
	if !ok {
		return chatProvider{}, "", false
	}
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(anyString(obj["id"])) != providerID {
			continue
		}
		prov := chatProvider{
			ID:        providerID,
			Name:      strings.TrimSpace(anyString(obj["name"])),
			BaseURL:   strings.TrimSpace(anyString(obj["baseUrl"])),
			APIFormat: strings.TrimSpace(anyString(obj["apiFormat"])),
		}
		if prov.BaseURL == "" {
			return chatProvider{}, "", false
		}
		return prov, model, true
	}
	return chatProvider{}, "", false
}

// anyString 复刻 JS 的 String(x || ”)：只取标量与字符串。
func anyString(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	case float64:
		return strings.TrimSuffix(strings.TrimSuffix(
			jsonNumber(value), ".0"), ".")
	default:
		return ""
	}
}

func jsonNumber(v float64) string {
	blob, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(blob)
}

// handleExternalStatus 回全部实例状态与配置（配置里不含凭据）。
func (s *Server) handleExternalStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.loadExternalConfig()
	statuses := map[string]external.Status{}
	logins := map[string]external.LoginState{}
	present := map[string]bool{}
	if s.external != nil {
		statuses = s.external.Statuses()
		logins = s.external.AllLogins()
	}
	// 凭据存在表：给每条实例回报「它有没有凭据」，前端据此决定按钮文案。
	table := s.externalSecretTable()
	for _, inst := range cfg.Instances {
		present[inst.ID] = table[inst.ID] != ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"config":    cfg,
		"statuses":  statuses,
		"logins":    logins,
		"present":   present,
		"supported": s.external != nil,
	}, nil)
}

// handleExternalConfig 保存配置并按其启停。
// 保存与启停是同一次操作：用户改完地址就该立即生效，而不是还要再点一次「应用」。
func (s *Server) handleExternalConfig(w http.ResponseWriter, r *http.Request) {
	var body external.Config
	if err := readJSONInto(r, 128*1024, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "EXTERNAL_CONFIG_INVALID", "message": "配置格式无效",
		}, nil)
		return
	}
	cfg := body.Normalize()
	// 启用某条实例时校验它的必填项：存一个连不上的地址只会让状态页反复报错。
	for _, inst := range cfg.Instances {
		if !inst.Enabled {
			continue
		}
		switch inst.Platform {
		case external.PlatformOneBotV11:
			if !external.ValidWSURL(inst.WSURL) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok": false, "code": "EXTERNAL_BAD_URL",
					"message": "「" + inst.Name + "」的监听地址无效：需要以 ws:// 开头（如 ws://127.0.0.1:3001）",
				}, nil)
				return
			}
		case external.PlatformWeChat:
			if !external.ValidBaseURL(inst.BaseURL) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok": false, "code": "EXTERNAL_BAD_URL",
					"message": "「" + inst.Name + "」的服务地址无效：需要以 http:// 或 https:// 开头",
				}, nil)
				return
			}
		case external.PlatformQQ:
			if strings.TrimSpace(inst.AppID) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"ok": false, "code": "EXTERNAL_QQ_NO_APPID",
					"message": "「" + inst.Name + "」缺少 AppID：可点「扫码创建机器人」自动填入",
				}, nil)
				return
			}
		}
	}
	if err := s.saveExternalConfig(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "code": "EXTERNAL_SAVE_FAILED", "message": "配置保存失败：" + err.Error(),
		}, nil)
		return
	}
	if s.external != nil {
		s.external.Apply(cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg}, nil)
}

// handleExternalTest 检查连接：不传 id 时汇总全部实例，传了就只看那一条。
// 只读状态、不发测试消息（避免真的给谁发一条）。
func (s *Server) handleExternalTest(w http.ResponseWriter, r *http.Request) {
	if s.external == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "EXTERNAL_UNAVAILABLE", "message": "外部接口未装配",
		}, nil)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id != "" {
		status := s.external.Status(id)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     status.State == external.StateConnected,
			"status": status,
			"message": map[bool]string{
				true:  "连接正常",
				false: "当前没有连上：" + status.Detail,
			}[status.State == external.StateConnected],
		}, nil)
		return
	}
	statuses := s.external.Statuses()
	allOK := len(statuses) > 0
	for _, st := range statuses {
		if st.State != external.StateConnected {
			allOK = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       allOK,
		"statuses": statuses,
		"message": map[bool]string{
			true:  "全部接口连接正常",
			false: "有接口未连接，详见状态",
		}[allOK],
	}, nil)
}

// handleExternalStop 断开指定实例（配置保留，便于下次一键再启）。不传 id 时断开全部。
func (s *Server) handleExternalStop(w http.ResponseWriter, r *http.Request) {
	if s.external != nil {
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			s.external.StopAll()
		} else {
			s.external.Stop(id)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
}

// handleExternalRemove 删除一条外部接口：停连接、从列表移除。
// 凭据由 Manager 在实例消失时一并清掉（删接口意味着不再要这个机器人）。
func (s *Server) handleExternalRemove(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "EXTERNAL_NO_ID", "message": "缺少实例 id",
		}, nil)
		return
	}
	cfg, found := s.loadExternalConfig().RemoveInstance(id)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"ok": false, "code": "EXTERNAL_NOT_FOUND", "message": "这条接口不存在",
		}, nil)
		return
	}
	cfg = cfg.Normalize()
	if err := s.saveExternalConfig(cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "code": "EXTERNAL_SAVE_FAILED", "message": "配置保存失败：" + err.Error(),
		}, nil)
		return
	}
	if s.external != nil {
		s.external.Apply(cfg)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": cfg}, nil)
}

// handleExternalSecretSet 写某条实例的凭据（{instanceId, secret}）。
// 单独一个端点而不是随配置一起提交：凭据要进密钥表，配置进设置包，两条通路不能混。
func (s *Server) handleExternalSecretSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		InstanceID string `json:"instanceId"`
		Secret     string `json:"secret"`
	}
	if err := readJSONInto(r, 64*1024, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "EXTERNAL_SECRET_INVALID", "message": "凭据请求体无效",
		}, nil)
		return
	}
	id := strings.TrimSpace(body.InstanceID)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok": false, "code": "EXTERNAL_NO_ID", "message": "缺少实例 id",
		}, nil)
		return
	}
	// 读出整张表、改一项、写回：与 chatProviderKeys 同一形状。
	table := s.externalSecretTable()
	table[id] = strings.TrimSpace(body.Secret)
	blob, err := json.Marshal(table)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "code": "EXTERNAL_SECRET_INVALID", "message": "凭据序列化失败",
		}, nil)
		return
	}
	if err := s.applySecretRefs(map[string]string{"setting:" + externalSecretsKey: string(blob)}, false); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"ok": false, "code": "EXTERNAL_SECRET_FAILED", "message": "凭据保存失败：" + err.Error(),
		}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
}

// handleWeChatLoginStart 发起微信实例的扫码登录，返回二维码 data URL。
func (s *Server) handleWeChatLoginStart(w http.ResponseWriter, r *http.Request) {
	if s.external == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "EXTERNAL_UNAVAILABLE", "message": "外部接口未装配",
		}, nil)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	login, err := s.external.StartWeChatLogin(id, s.loadExternalConfig())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "code": "WECHAT_LOGIN_FAILED", "message": login.Detail,
		}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "login": login}, nil)
}

// handleWeChatLoginStatus 回某条微信实例的扫码进度。
func (s *Server) handleWeChatLoginStatus(w http.ResponseWriter, r *http.Request) {
	if s.external == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "EXTERNAL_UNAVAILABLE", "message": "外部接口未装配",
		}, nil)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "login": s.external.WeChatLogin(id)}, nil)
}

// handleWeChatLoginCancel 取消某条微信实例的扫码轮询。
func (s *Server) handleWeChatLoginCancel(w http.ResponseWriter, r *http.Request) {
	if s.external != nil {
		s.external.CancelWeChatLogin(strings.TrimSpace(r.URL.Query().Get("id")))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
}

// handleWeChatLogout 退出微信登录（清凭据）。
func (s *Server) handleWeChatLogout(w http.ResponseWriter, r *http.Request) {
	if s.external != nil {
		s.external.LogoutWeChat(strings.TrimSpace(r.URL.Query().Get("id")))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
}

// handleQQLoginStart 发起 QQ 实例的扫码创建机器人（走 q.qq.com 门户的 lite 接口）。
func (s *Server) handleQQLoginStart(w http.ResponseWriter, r *http.Request) {
	if s.external == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "EXTERNAL_UNAVAILABLE", "message": "外部接口未装配",
		}, nil)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	login, err := s.external.StartQQLogin(id, s.loadExternalConfig())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "code": "QQ_LOGIN_FAILED", "message": login.Detail,
		}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "login": login}, nil)
}

// handleQQLoginStatus 回某条 QQ 实例的扫码进度。
func (s *Server) handleQQLoginStatus(w http.ResponseWriter, r *http.Request) {
	if s.external == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "code": "EXTERNAL_UNAVAILABLE", "message": "外部接口未装配",
		}, nil)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "login": s.external.QQLogin(id)}, nil)
}

// handleQQLoginCancel 取消某条 QQ 实例的扫码轮询。
func (s *Server) handleQQLoginCancel(w http.ResponseWriter, r *http.Request) {
	if s.external != nil {
		s.external.CancelQQLogin(strings.TrimSpace(r.URL.Query().Get("id")))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
}

// stopExternal 在进程退出时断开：连接是长连接，不收尾会留下半死的连接。
func (s *Server) stopExternal() {
	if s.external != nil {
		s.external.StopAll()
	}
}
