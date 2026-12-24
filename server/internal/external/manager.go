package external

import (
	"errors"
	"sort"
	"sync"
)

// Manager 是 httpapi 唯一打交道的入口：它按「实例」管理三个平台的引擎。
//
// 为什么按实例而不是按平台：同一个平台可以加任意多条（两个 OneBot 实现、两个微信号、
// 两个 QQ 官方机器人），各自独立开关、独立状态、独立凭据。所以这里持有一张
// instanceID → 引擎 的表，Apply 时按 id 增删启停，而不是「一个平台一个引擎」。
type Manager struct {
	log     Logger
	model   ModelFunc
	secrets SecretStore
	history *historyStore
	table   secretTable

	// onPersist 在扫码登录改写了实例字段后回调，把新值写回设置包。
	// 不写回的话，登录拿到的 AppID / bot_token 只活在内存里：重启后这条实例又变回「未配置」。
	onPersist func(Instance)

	mu      sync.Mutex
	engines map[string]*engineEntry
}

// errUnknownInstance 表示扫码登录时找不到对应实例。
var errUnknownInstance = errors.New("这条接口不存在")

// engineEntry 是一条实例对应的引擎。三个平台各用各的实现，用字段区分。
type engineEntry struct {
	id       string
	platform string
	onebot   *OneBotEngine
	wechat   *WeChatEngine
	qq       *QQEngine
}

// Status 返回这条实例的状态。
func (e *engineEntry) Status() Status {
	switch {
	case e.onebot != nil:
		return e.onebot.Status()
	case e.wechat != nil:
		return e.wechat.Status()
	case e.qq != nil:
		return e.qq.Status()
	}
	return Status{State: StateStopped}
}

// Stop 停掉这条实例。
func (e *engineEntry) Stop() {
	if e.onebot != nil {
		e.onebot.Stop()
	}
	if e.wechat != nil {
		e.wechat.Stop()
	}
	if e.qq != nil {
		e.qq.Stop()
	}
}

// CancelLogin 取消这条实例上仍在进行的扫码轮询。
// 删除实例、切换平台或整体停机时必须调用：登录轮询还在跑时，扫码确认会写回
// 已被删除的实例配置（见 httpapi 的 persistExternalInstance），把实例“复活”。
func (e *engineEntry) CancelLogin() {
	if e.wechat != nil {
		e.wechat.cancelLogin()
	}
	if e.qq != nil {
		e.qq.cancelLogin()
	}
}

// New 建一个 Manager。model 为空时消息只记日志、不回复；secrets 为 nil 时微信/QQ 无法登录
// （它们需要写凭据），OneBot 不受影响。
func New(log Logger, model ModelFunc, secrets SecretStore) *Manager {
	h := newHistoryStore()
	return &Manager{
		log:     log,
		model:   model,
		secrets: secrets,
		history: h,
		table:   secretTable{store: secrets},
		engines: make(map[string]*engineEntry),
	}
}

// Apply 按整份配置同步引擎：新增的起、删掉的停、平台变了的重建。
func (m *Manager) Apply(cfg Config) {
	cfg = cfg.Normalize()
	want := make(map[string]Instance, len(cfg.Instances))
	for _, inst := range cfg.Instances {
		want[inst.ID] = inst
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// 删掉配置里已不存在的实例。
	for id, entry := range m.engines {
		if _, ok := want[id]; !ok {
			entry.CancelLogin()
			entry.Stop()
			delete(m.engines, id)
			// 实例被删了：它的凭据也一并清掉（删接口意味着不再要这个机器人）。
			_ = m.table.clear(id)
		}
	}
	// 新增或更新。
	for id, inst := range want {
		entry := m.engines[id]
		if entry == nil || entry.platform != inst.Platform {
			if entry != nil {
				entry.CancelLogin()
				entry.Stop()
			}
			entry = m.newEntry(inst)
			m.engines[id] = entry
		}
		m.startEntry(entry, inst, cfg)
	}
}

// SetPersist 注入「实例字段变了就写回设置包」的回调。
// 扫码登录会改写 AppID / BaseURL / Enabled，这些值必须落盘，否则重启即丢。
func (m *Manager) SetPersist(fn func(Instance)) {
	m.mu.Lock()
	m.onPersist = fn
	m.mu.Unlock()
}

// persist 通知外部把实例的新字段写回配置。回调为空时静默跳过（测试里常这么用）。
func (m *Manager) persist(inst Instance) {
	m.mu.Lock()
	fn := m.onPersist
	m.mu.Unlock()
	if fn != nil {
		fn(inst)
	}
}

// newEntry 按平台建引擎。调用方持 m.mu。
func (m *Manager) newEntry(inst Instance) *engineEntry {
	entry := &engineEntry{id: inst.ID, platform: inst.Platform}
	switch inst.Platform {
	case PlatformOneBotV11:
		entry.onebot = newOneBotEngine(m.log, m.model, m.history, m.secrets)
	case PlatformWeChat:
		entry.wechat = newWeChatEngine(m.log, m.model, m.history, m.secrets)
		entry.wechat.onPersist = m.persist
	case PlatformQQ:
		entry.qq = newQQEngine(m.log, m.model, m.history, m.secrets)
		entry.qq.onPersist = m.persist
	}
	return entry
}

// startEntry 按实例配置启动引擎。调用方持 m.mu。
func (m *Manager) startEntry(entry *engineEntry, inst Instance, shared Config) {
	switch {
	case entry.onebot != nil:
		entry.onebot.Start(inst, shared)
	case entry.wechat != nil:
		entry.wechat.Start(inst, shared)
	case entry.qq != nil:
		entry.qq.Start(inst, shared)
	}
}

// StopAll 停掉全部实例（进程退出 / 用户手动断开全部）。
func (m *Manager) StopAll() {
	m.mu.Lock()
	entries := make([]*engineEntry, 0, len(m.engines))
	for _, e := range m.engines {
		entries = append(entries, e)
	}
	m.mu.Unlock()
	for _, e := range entries {
		e.CancelLogin()
		e.Stop()
	}
}

// Status 返回单条实例状态。
func (m *Manager) Status(id string) Status {
	m.mu.Lock()
	entry := m.engines[id]
	m.mu.Unlock()
	if entry == nil {
		return Status{State: StateStopped, Detail: "未启动"}
	}
	return entry.Status()
}

// Statuses 返回全部实例的状态表，键为实例 id。
func (m *Manager) Statuses() map[string]Status {
	m.mu.Lock()
	entries := make(map[string]*engineEntry, len(m.engines))
	for id, e := range m.engines {
		entries[id] = e
	}
	m.mu.Unlock()
	out := make(map[string]Status, len(entries))
	for id, e := range entries {
		out[id] = e.Status()
	}
	return out
}

// Stop 停掉指定实例。
func (m *Manager) Stop(id string) {
	m.mu.Lock()
	entry := m.engines[id]
	m.mu.Unlock()
	if entry != nil {
		entry.CancelLogin()
		entry.Stop()
	}
}

// entry 取一条实例的引擎（扫码登录要用）。没有则返回 nil。
func (m *Manager) entry(id string) *engineEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.engines[id]
}

// WeChatLogin 返回微信实例的扫码进度。
func (m *Manager) WeChatLogin(id string) LoginState {
	if e := m.entry(id); e != nil && e.wechat != nil {
		return e.wechat.Login()
	}
	return LoginState{State: "idle"}
}

// StartWeChatLogin 发起微信扫码登录。
func (m *Manager) StartWeChatLogin(id string, shared Config) (LoginState, error) {
	e := m.entry(id)
	if e == nil || e.wechat == nil {
		return LoginState{State: "error", Detail: errUnknownInstance.Error()}, errUnknownInstance
	}
	return e.wechat.StartLogin(shared)
}

// CancelWeChatLogin 取消微信扫码轮询。
func (m *Manager) CancelWeChatLogin(id string) {
	if e := m.entry(id); e != nil && e.wechat != nil {
		e.wechat.cancelLogin()
	}
}

// LogoutWeChat 退出微信登录（清凭据）。
func (m *Manager) LogoutWeChat(id string) {
	if e := m.entry(id); e != nil && e.wechat != nil {
		e.wechat.Logout()
	}
}

// QQLogin 返回 QQ 实例的扫码进度。
func (m *Manager) QQLogin(id string) LoginState {
	if e := m.entry(id); e != nil && e.qq != nil {
		return e.qq.Login()
	}
	return LoginState{State: "idle"}
}

// StartQQLogin 发起 QQ 扫码创建机器人。
func (m *Manager) StartQQLogin(id string, shared Config) (LoginState, error) {
	e := m.entry(id)
	if e == nil || e.qq == nil {
		return LoginState{State: "error", Detail: errUnknownInstance.Error()}, errUnknownInstance
	}
	return e.qq.StartLogin(shared)
}

// CancelQQLogin 取消 QQ 扫码轮询。
func (m *Manager) CancelQQLogin(id string) {
	if e := m.entry(id); e != nil && e.qq != nil {
		e.qq.cancelLogin()
	}
}

// AllLogins 返回全部实例的扫码进度（键为实例 id），供状态接口一次带回。
func (m *Manager) AllLogins() map[string]LoginState {
	m.mu.Lock()
	entries := make(map[string]*engineEntry, len(m.engines))
	for id, e := range m.engines {
		entries[id] = e
	}
	m.mu.Unlock()
	out := make(map[string]LoginState, len(entries))
	for id, e := range entries {
		switch {
		case e.wechat != nil:
			out[id] = e.wechat.Login()
		case e.qq != nil:
			out[id] = e.qq.Login()
		}
	}
	return out
}

// InstanceIDs 返回当前引擎表里的实例 id（已排序，便于测试与日志）。
func (m *Manager) InstanceIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.engines))
	for id := range m.engines {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
