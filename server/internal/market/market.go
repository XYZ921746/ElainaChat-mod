// Package market 拉取并缓存插件商店索引，供「插件市场」页。
//
// 为什么在服务端：浏览器直连 GitHub Pages / jsDelivr 在国内经常被墙或超时，页面侧 8 秒超时
// 一到就报「没有可用的商店源」，用户看到的其实是网络问题而不是商店问题。服务端能带 UA、
// 逐个源兜底、缓存结果，并在拉取失败时把上一次成功的索引继续发出去。
//
// 只做拉取与形状校验：分类筛选、搜索、卡片渲染、安装全在页面（那些是 UI 决策）。
package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"elainachat/server/internal/logx"
	"elainachat/server/internal/security"
)

const (
	defaultTTL     = 10 * time.Minute
	defaultTimeout = 8 * time.Second
	maxBody        = 4 << 20
)

// 内置索引源（按顺序兜底：Pages → jsDelivr 镜像）。与页面侧原本的常量一致 ——
// cdn.jsdelivr.net 在部分网络被重置，gcore / testingcf 能落到包，索引清单也必须与包同源。
var builtinSources = []string{
	"https://xyz921746.github.io/web/store/index.json",
	"https://cdn.jsdelivr.net/gh/XYZ921746/web@main/store/index.json",
	"https://gcore.jsdelivr.net/gh/XYZ921746/web@main/store/index.json",
	"https://testingcf.jsdelivr.net/gh/XYZ921746/web@main/store/index.json",
}

// 自动收录索引与人工索引分开：前者由 topic 扫描 CI 生成，可能暂时为空或尚未发布。
// 它拉取失败时只走 DEBUG 日志，主索引照常返回。
var builtinCommunitySources = []string{
	"https://xyz921746.github.io/web/store/community.json",
	"https://cdn.jsdelivr.net/gh/XYZ921746/web@main/store/community.json",
	"https://gcore.jsdelivr.net/gh/XYZ921746/web@main/store/community.json",
	"https://testingcf.jsdelivr.net/gh/XYZ921746/web@main/store/community.json",
}

// Result 是 /api/market/index 的 body。
// 索引原文整体透传在 Raw 里：条目字段由页面解释（A24 的字段表会随商店演进），
// 服务端只保证"拿到的是合法 JSON 且有 plugins 数组"，不在这里固化字段结构。
type Result struct {
	OK        bool            `json:"ok"`
	Source    string          `json:"source,omitempty"`
	Cached    bool            `json:"cached,omitempty"`
	CheckedAt int64           `json:"checkedAt"`
	Count     int             `json:"count"`
	Raw       json.RawMessage `json:"raw,omitempty"`
	Message   string          `json:"message,omitempty"`
}

// Service 带 TTL 缓存：过期前复用上次结果，过期后重新拉取。
// 没有单飞（single-flight）：并发请求在冷启动时可能各拉一次，代价是一次多余的网络往返，换取实现简单。
type Service struct {
	TTL     time.Duration
	Timeout time.Duration
	UA      string
	// Sources 覆盖内置源（测试注入用）。
	Sources []string
	// CommunitySources 覆盖内置自动收录源（测试/自建源注入用）。
	// 自动收录条目只在没有自定义主索引时合并，自定义源由用户自己负责。
	CommunitySources []string
	Client           *http.Client
	// Log 可为 nil（测试）：商店源的成败只在服务端日志可见 —— 页面只在打开商店/检查更新时
	// 发一次请求，拉取失败不说，用户看到的就是"商店一直是旧的"，排查没有起点。
	Log *logx.Logger

	mu            sync.Mutex
	cached        *Result
	successLogged bool
	// warm 在第一次按需拉取成功后关闭：后台定时刷新等这个信号再启动，
	// 应用启动时就不会替「从不打开商店」的用户访问商店源。
	warm     chan struct{}
	warmOnce sync.Once
}

func New(log *logx.Logger) *Service {
	s := &Service{UA: "ElainaChat-Mod/market", Log: log, warm: make(chan struct{})}
	if raw := strings.TrimSpace(os.Getenv("ELAINA_MARKET_COMMUNITY")); raw != "" {
		s.CommunitySources = splitSources(raw)
	}
	return s
}

func splitSources(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Infof("Market", format, args...)
	}
}

// 源级失败明细走 DEBUG：网络不稳或某个源被 hosts 拦掉时，每个 TTL 都会全量失败一次，
// 逐次记 WARN 会让默认日志（INFO 及以上）被同一条错误铺满。默认只留成功，
// 排障时把日志级别调到 DEBUG 仍能看到每个源的失败原因。
func (s *Service) logDebugf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Debugf("Market", format, args...)
	}
}

// 成功只记一次：后台每 TTL 主动刷新，逐次记成功会在日志里铺成一条重复的时间线。
func (s *Service) logSuccessOnce(format string, args ...any) {
	s.mu.Lock()
	first := !s.successLogged
	s.successLogged = true
	s.mu.Unlock()
	if first {
		s.logf(format, args...)
	}
}

func (s *Service) ttl() time.Duration {
	if s.TTL > 0 {
		return s.TTL
	}
	return defaultTTL
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return defaultTimeout
}

func (s *Service) sources() []string {
	if len(s.Sources) > 0 {
		return s.Sources
	}
	return builtinSources
}

func (s *Service) client(allowInternal bool) *http.Client {
	if s.Client != nil {
		return s.Client
	}
	dialer := &net.Dialer{Timeout: s.timeout()}
	return &http.Client{
		Timeout: s.timeout(),
		// 3xx 不跟随：Location 是上游可控的，跟随它会绕开入口对自定义源的前置校验
		//（与 /api/relay 同口径）。索引源直出 200，不依赖重定向。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// 不吃环境代理：代理会把请求转发到它自己解析的地址，绕开对内网/元数据的判定。
		Transport: &http.Transport{
			Proxy: nil,
			// 每个请求都新建一个 Transport，空闲连接没有共享池可回收：必须到期自清，
			// 否则每次拉取都会把 socket 句柄与读 goroutine 永久钉在各自的池里
			//（与 relay.newClient 同一成因，见那边的注释）。
			IdleConnTimeout: 30 * time.Second,
			// 拨号期逐 IP 复检：入口 ValidateTarget 与真实拨号之间域名可以换 IP
			//（DNS rebinding 的 TOCTOU），只在入口查一次挡不住。与 /api/relay 的
			// newClient 同口径：元数据地址任何来源都拒，内网地址仅放行来源放行时放行。
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				var lastErr error
				for _, ip := range ips {
					if security.IsMetadataAddress(ip.IP.String()) {
						return nil, fmt.Errorf("目标解析到云元数据地址 %s（已拒绝）", ip.IP)
					}
					if !allowInternal && security.IsInternalAddress(ip.IP.String()) {
						return nil, fmt.Errorf("目标解析到内网地址 %s（已拒绝）", ip.IP)
					}
					conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
					if err == nil {
						return conn, nil
					}
					lastErr = err
				}
				if lastErr == nil {
					lastErr = fmt.Errorf("域名没有解析到任何地址")
				}
				return nil, lastErr
			},
		},
	}
}

// Get 返回缓存或新拉取的结果。拉取全失败时沿用上一次成功结果（标记 cached），
// 完全没有历史才回 ok:false —— 页面据此显示"暂时取不到商店源"，而不是"商店里没有插件"。
// allowInternal 与 /api/relay 同口径：本机与局域网来源放行内网目标，其余来源在拨号期
// 按解析出的 IP 再判一次（防 DNS rebinding 的 TOCTOU）。
func (s *Service) Get(ctx context.Context, customSource string, allowInternal bool) Result {
	custom := strings.TrimSpace(customSource)
	s.mu.Lock()
	// 自定义源不进共享缓存：它可能随时被改，缓存住会让用户改完地址仍看到旧清单。
	if custom == "" && s.cached != nil && time.Since(time.UnixMilli(s.cached.CheckedAt)) < s.ttl() {
		cached := *s.cached
		cached.Cached = true
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	result := s.fetch(ctx, custom, allowInternal)

	s.mu.Lock()
	defer s.mu.Unlock()
	if result.OK {
		if custom == "" {
			s.cached = &result
			s.markWarm()
		}
		return result
	}
	if custom == "" && s.cached != nil {
		stale := *s.cached
		stale.Cached = true
		stale.Message = "本次拉取失败，显示的是上次成功的结果：" + result.Message
		return stale
	}
	return result
}

// markWarm 只在按需拉取成功后放行后台刷新。自定义源成功不放行：
// 后台刷的是内置公网源，没验证过它们可用就把用户拖进定时请求没有意义。
func (s *Service) markWarm() {
	s.warmOnce.Do(func() {
		if s.warm != nil {
			close(s.warm)
		}
	})
}

// StartBackground 先等第一次按需拉取成功，再启动定时刷新：
// 应用启动不访问商店源；用户打开商店或插件页检查更新时才拉，成功一次后每 TTL 预热，
// 后续打开商店就是热的。拉取全失败时不会启动 —— 下次请求重试，不在后台反复打不可用的源。
func (s *Service) StartBackground(ctx context.Context) {
	if s.warm == nil {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-s.warm:
		}
		ticker := time.NewTicker(s.ttl())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.fetch(ctx, "", false)
			}
		}
	}()
}

func (s *Service) fetch(ctx context.Context, custom string, allowInternal bool) Result {
	checkedAt := time.Now().UnixMilli()
	started := time.Now()
	candidates := s.sources()
	if custom != "" {
		candidates = append([]string{custom}, candidates...)
	}
	var lastErr string
	for _, source := range candidates {
		raw, count, err := s.fetchOne(ctx, source, allowInternal)
		if err != nil {
			// 每个源的失败都要留痕：四个源全超时和"某个源被墙"在界面上是同一句话，
			// 排查时只能靠这条日志分辨是源的问题还是网络的问题（默认级别隐藏，见 logDebugf）。
			s.logDebugf("索引源失败 %s：%v", source, err)
			lastErr = err.Error()
			continue
		}
		s.logSuccessOnce("索引拉取成功 %s：%d 个插件（%dms）", source, count, time.Since(started).Milliseconds())
		if custom == "" {
			community, ccount, cerr := s.fetchCommunity(ctx, allowInternal)
			if cerr != nil {
				s.logDebugf("社区索引不可用：%v", cerr)
			} else if ccount > 0 {
				if merged, mcount, merr := MergeCommunity(raw, community); merr == nil {
					s.logDebugf("社区索引合并：主索引 %d + 自动收录 %d = %d", count, ccount, mcount)
					raw, count = merged, mcount
				} else {
					s.logDebugf("社区索引合并失败：%v", merr)
				}
			}
		}
		return Result{OK: true, Source: source, CheckedAt: checkedAt, Count: count, Raw: raw}
	}
	s.logDebugf("全部 %d 个索引源失败：%s", len(candidates), lastErr)
	return Result{OK: false, CheckedAt: checkedAt, Message: "所有商店源都拉取失败：" + lastErr}
}

func (s *Service) fetchOne(ctx context.Context, source string, allowInternal bool) (json.RawMessage, int, error) {
	raw, count, err := s.readIndex(ctx, source, allowInternal)
	if err != nil {
		return nil, 0, err
	}
	// 空列表算失败：商店索引里没有插件，多半是拉到了错误页或半截文件，
	// 用它覆盖上一次成功清单会让用户的"可更新"全部消失。
	if count == 0 {
		return nil, 0, &sourceError{"索引里没有插件"}
	}
	return raw, count, nil
}

// fetchCommunity 拉自动收录索引；空列表是合法状态（还没有作者打 topic），
// 所有源失败也只记 DEBUG，由调用方继续用主索引。
func (s *Service) fetchCommunity(ctx context.Context, allowInternal bool) (json.RawMessage, int, error) {
	var lastErr error
	for _, source := range s.communitySources() {
		raw, count, err := s.readIndex(ctx, source, allowInternal)
		if err != nil {
			s.logDebugf("社区索引源失败 %s：%v", source, err)
			lastErr = err
			continue
		}
		if count > 0 {
			s.logDebugf("社区索引拉取成功 %s：%d 个自动收录条目", source, count)
		}
		return raw, count, nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的社区索引源")
	}
	return nil, 0, lastErr
}

func (s *Service) communitySources() []string {
	if len(s.CommunitySources) > 0 {
		return s.CommunitySources
	}
	return builtinCommunitySources
}

func (s *Service) readIndex(ctx context.Context, source string, allowInternal bool) (json.RawMessage, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, source, nil)
	if err != nil {
		return nil, 0, err
	}
	if s.UA != "" {
		req.Header.Set("User-Agent", s.UA)
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := s.client(allowInternal).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, &sourceError{"HTTP " + itoa(resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, 0, err
	}
	if len(body) > maxBody {
		return nil, 0, &sourceError{"索引过大（超过 " + itoa(maxBody>>20) + "MB）"}
	}
	var probe struct {
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil, 0, &sourceError{"索引不是合法 JSON"}
	}
	return json.RawMessage(body), len(probe.Plugins), nil
}

// MergeCommunity 把自动收录索引合并进主索引：主索引优先，按 id 去重。
// 只替换 plugins 字段，主索引的 baseUrl 等字段原样保留；社区索引为空或没有新增时返回原样。
func MergeCommunity(main, community json.RawMessage) (json.RawMessage, int, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(main, &doc); err != nil {
		return nil, 0, err
	}
	var mainPlugins []json.RawMessage
	if raw, ok := doc["plugins"]; ok {
		if err := json.Unmarshal(raw, &mainPlugins); err != nil {
			return nil, 0, err
		}
	}
	var extra []json.RawMessage
	if len(community) > 0 {
		var cdoc struct {
			Plugins []json.RawMessage `json:"plugins"`
		}
		if err := json.Unmarshal(community, &cdoc); err == nil {
			seen := make(map[string]bool, len(mainPlugins))
			for _, p := range mainPlugins {
				if id := pluginID(p); id != "" {
					seen[id] = true
				}
			}
			for _, p := range cdoc.Plugins {
				id := pluginID(p)
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				extra = append(extra, p)
			}
		}
	}
	if len(extra) == 0 {
		return main, len(mainPlugins), nil
	}
	merged := make([]json.RawMessage, 0, len(mainPlugins)+len(extra))
	merged = append(merged, mainPlugins...)
	merged = append(merged, extra...)
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, 0, err
	}
	doc["plugins"] = raw
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, 0, err
	}
	return out, len(merged), nil
}

func pluginID(raw json.RawMessage) string {
	var p struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return ""
	}
	return strings.TrimSpace(p.ID)
}

type sourceError struct{ msg string }

func (e *sourceError) Error() string { return e.msg }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
