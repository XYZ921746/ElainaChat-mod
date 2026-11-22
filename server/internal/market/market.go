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
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"elainachat/server/internal/logx"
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

// Service 带 TTL 缓存；并发请求共用一次拉取。
type Service struct {
	TTL     time.Duration
	Timeout time.Duration
	UA      string
	// Sources 覆盖内置源（测试注入用）。
	Sources []string
	Client  *http.Client
	// Log 可为 nil（测试）：后台预拉取成败只在服务端日志可见 —— 页面请求只在"恰好打开市场"
	// 时才发生，预拉取失败不说，用户看到的就是"商店一直是旧的"，排查没有起点。
	Log *logx.Logger

	mu     sync.Mutex
	cached *Result
}

func New(log *logx.Logger) *Service {
	return &Service{UA: "ElainaChat-Mod/market", Log: log}
}

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Infof("Market", format, args...)
	}
}

func (s *Service) logWarnf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Warnf("Market", format, args...)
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

func (s *Service) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{
		Timeout: s.timeout(),
		// 3xx 不跟随：Location 是上游可控的，跟随它会绕开入口对自定义源的前置校验
		//（与 /api/relay 同口径）。索引源直出 200，不依赖重定向。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// 不吃环境代理：代理会把请求转发到它自己解析的地址，绕开对内网/元数据的判定。
		Transport: &http.Transport{Proxy: nil},
	}
}

// Get 返回缓存或新拉取的结果。拉取全失败时沿用上一次成功结果（标记 cached），
// 完全没有历史才回 ok:false —— 页面据此显示"暂时取不到商店源"，而不是"商店里没有插件"。
func (s *Service) Get(ctx context.Context, customSource string) Result {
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

	result := s.fetch(ctx, custom)

	s.mu.Lock()
	defer s.mu.Unlock()
	if result.OK {
		if custom == "" {
			s.cached = &result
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

// StartBackground 起一个定时拉取的协程：缓存过期前主动刷新，用户打开市场时就是热的。
func (s *Service) StartBackground(ctx context.Context) {
	go func() {
		_ = s.fetch(ctx, "")
		ticker := time.NewTicker(s.ttl())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.fetch(ctx, "")
			}
		}
	}()
}

func (s *Service) fetch(ctx context.Context, custom string) Result {
	checkedAt := time.Now().UnixMilli()
	started := time.Now()
	candidates := s.sources()
	if custom != "" {
		candidates = append([]string{custom}, candidates...)
	}
	var lastErr string
	for _, source := range candidates {
		raw, count, err := s.fetchOne(ctx, source)
		if err != nil {
			// 每个源的失败都要留痕：四个源全超时和"某个源被墙"在界面上是同一句话，
			// 排查时只能靠这条日志分辨是源的问题还是网络的问题。
			s.logWarnf("索引源失败 %s：%v", source, err)
			lastErr = err.Error()
			continue
		}
		s.logf("索引拉取成功 %s：%d 个插件（%dms）", source, count, time.Since(started).Milliseconds())
		return Result{OK: true, Source: source, CheckedAt: checkedAt, Count: count, Raw: raw}
	}
	s.logWarnf("全部 %d 个索引源失败：%s", len(candidates), lastErr)
	return Result{OK: false, CheckedAt: checkedAt, Message: "所有商店源都拉取失败：" + lastErr}
}

func (s *Service) fetchOne(ctx context.Context, source string) (json.RawMessage, int, error) {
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
	resp, err := s.client().Do(req)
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
	// 空列表算失败：商店索引里没有插件，多半是拉到了错误页或半截文件，
	// 用它覆盖上一次成功清单会让用户的"可更新"全部消失。
	if len(probe.Plugins) == 0 {
		return nil, 0, &sourceError{"索引里没有插件"}
	}
	return json.RawMessage(body), len(probe.Plugins), nil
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
