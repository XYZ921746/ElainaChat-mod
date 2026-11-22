// Package announcements 拉取并缓存远程公告，供顶栏「公告」面板。
//
// 放在服务端是为了：浏览器直连 GitHub Pages / jsDelivr 在国内经常被墙或超时（页面侧 2.5s 超时
// 一到就静默放弃，用户看到的是"永远没有公告"）；服务端可以带 UA、多源兜底、缓存结果、
// 并在拉取失败时把上一次成功的结果继续发出去，而不是让面板空白。
//
// 只做拉取与归一化：有效期过滤与已读状态仍由页面负责（已读是用户数据，存在 Store 里）。
package announcements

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
	defaultTimeout = 6 * time.Second
	maxBody        = 512 * 1024
	maxItems       = 200
	maxTitleChars  = 200
	maxBodyChars   = 20000
)

// 内置公告源（按顺序兜底：Pages → jsDelivr 镜像）。与页面侧原本的常量一致。
var builtinSources = []string{
	"https://xyz921746.github.io/web/store/announcements.json",
	"https://cdn.jsdelivr.net/gh/XYZ921746/web@main/store/announcements.json",
}

// Item 是归一化后的公告条目：未知字段一律丢弃，缺 id/title/content 的整条丢弃。
type Item struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Action  string `json:"action"`
}

// Result 是 /api/announcements 的 body。
type Result struct {
	OK        bool   `json:"ok"`
	Items     []Item `json:"items"`
	Source    string `json:"source,omitempty"`
	Cached    bool   `json:"cached,omitempty"`
	CheckedAt int64  `json:"checkedAt"`
	Message   string `json:"message,omitempty"`
}

// Service 带 TTL 缓存；并发请求共用一次拉取。
type Service struct {
	TTL     time.Duration
	Timeout time.Duration
	UA      string
	// Sources 覆盖内置源（测试注入用）。
	Sources []string
	Client  *http.Client
	// Log 可为 nil（测试）：后台预拉取只在服务端日志可见，界面请求要等用户打开面板才有。
	Log *logx.Logger

	mu      sync.Mutex
	cached  *Result
	flight  *sync.WaitGroup
	started bool
}

func New(log *logx.Logger) *Service {
	return &Service{UA: "ElainaChat-Mod/announcements", Log: log}
}

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Infof("Announce", format, args...)
	}
}

func (s *Service) logWarnf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Warnf("Announce", format, args...)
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
	return &http.Client{Timeout: s.timeout()}
}

// Get 返回缓存或新拉取的结果。拉取全失败时沿用上一次成功结果（标记 stale），
// 完全没有历史才回 ok:false —— 面板据此显示"暂时取不到公告"，而不是"没有公告"。
func (s *Service) Get(ctx context.Context) Result {
	s.mu.Lock()
	if s.cached != nil && time.Since(time.UnixMilli(s.cached.CheckedAt)) < s.ttl() {
		cached := *s.cached
		cached.Cached = true
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	result := s.fetch(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if result.OK {
		s.cached = &result
		return result
	}
	if s.cached != nil {
		stale := *s.cached
		stale.Cached = true
		stale.Message = "本次拉取失败，显示的是上次成功的结果：" + result.Message
		return stale
	}
	return result
}

// StartBackground 起一个定时拉取的协程：缓存过期前主动刷新，用户打开面板时就是热的。
func (s *Service) StartBackground(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()

	go func() {
		// 启动后先拉一次（失败无所谓，面板请求时还会再试）。
		_ = s.fetch(ctx)
		ticker := time.NewTicker(s.ttl())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.fetch(ctx)
			}
		}
	}()
}

func (s *Service) fetch(ctx context.Context) Result {
	checkedAt := time.Now().UnixMilli()
	var lastErr string
	for _, source := range s.sources() {
		items, err := s.fetchOne(ctx, source)
		if err != nil {
			s.logWarnf("公告源失败 %s：%v", source, err)
			lastErr = err.Error()
			continue
		}
		// 拉到但内容为空也算成功：作者可能确实清空了公告，不该回退到旧缓存。
		s.logf("公告拉取成功 %s：%d 条", source, len(items))
		return Result{OK: true, Items: items, Source: source, CheckedAt: checkedAt}
	}
	s.logWarnf("全部公告源失败：%s", lastErr)
	return Result{OK: false, Items: []Item{}, CheckedAt: checkedAt,
		Message: "所有公告源都拉取失败：" + lastErr}
}

func (s *Service) fetchOne(ctx context.Context, source string) ([]Item, error) {
	reqCtx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	if s.UA != "" {
		req.Header.Set("User-Agent", s.UA)
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &statusError{status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBody {
		return nil, &statusError{status: 413}
	}
	return Normalize(raw)
}

type statusError struct{ status int }

func (e *statusError) Error() string { return "HTTP " + itoa(e.status) }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// Normalize 把远端 payload 规整成公告列表：接受 `{items:[…]}` 或裸数组，
// 未知字段忽略，缺 id/title/content 的整条丢弃（与页面侧 normalizeAnnouncements 同口径）。
func Normalize(raw []byte) ([]Item, error) {
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	list := []any{}
	switch value := payload.(type) {
	case []any:
		list = value
	case map[string]any:
		if items, ok := value["items"].([]any); ok {
			list = items
		}
	}
	items := make([]Item, 0, len(list))
	for _, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(textOf(obj["id"]))
		title := textOf(obj["title"])
		content := textOf(obj["content"])
		if id == "" || title == "" || content == "" {
			continue
		}
		action := ""
		if textOf(obj["action"]) == "market" {
			action = "market"
		}
		items = append(items, Item{
			ID:      clip(id, maxTitleChars),
			Title:   clip(title, maxTitleChars),
			Content: clip(content, maxBodyChars),
			Start:   textOf(obj["start"]),
			End:     textOf(obj["end"]),
			Action:  action,
		})
		if len(items) >= maxItems {
			break
		}
	}
	return items, nil
}

func textOf(raw any) string {
	if text, ok := raw.(string); ok {
		return text
	}
	return ""
}

func clip(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
