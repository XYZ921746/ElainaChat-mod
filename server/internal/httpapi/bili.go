package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const biliUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

var biliBVPattern = regexp.MustCompile(`/video/(BV[0-9A-Za-z]{10})`)

type biliViewDetailResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		View struct {
			BVID  string `json:"bvid"`
			AID   int64  `json:"aid"`
			CID   int64  `json:"cid"`
			Title string `json:"title"`
			Desc  string `json:"desc"`
			Owner struct {
				Name string `json:"name"`
			} `json:"owner"`
			Pages []struct {
				Part string `json:"part"`
			} `json:"pages"`
		} `json:"View"`
		Tags []struct {
			Name string `json:"tag_name"`
		} `json:"Tags"`
	} `json:"data"`
}

type biliPlayerResponse struct {
	Code int `json:"code"`
	Data struct {
		Subtitle struct {
			Subtitles []struct {
				Lan         string `json:"lan"`
				LanDoc      string `json:"lan_doc"`
				SubtitleURL string `json:"subtitle_url"`
			} `json:"subtitles"`
		} `json:"subtitle"`
	} `json:"data"`
}

type biliReplyResponse struct {
	Code int `json:"code"`
	Data struct {
		Replies []struct {
			Content struct {
				Message string `json:"message"`
			} `json:"content"`
		} `json:"replies"`
	} `json:"data"`
}

func biliClip(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}

// biliGet 只读请求 B 站公开页面 / API；不携带用户 Cookie，也没有任何写操作。
func biliGet(rawURL string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", biliUserAgent)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

func biliSearchBVIDs(topic string, limit int) ([]string, error) {
	searchURL := "https://search.bilibili.com/all?keyword=" + url.QueryEscape(topic)
	body, err := biliGet(searchURL)
	if err != nil {
		return nil, err
	}
	matches := biliBVPattern.FindAllStringSubmatch(string(body), -1)
	seen := map[string]bool{}
	out := make([]string, 0, limit)
	for _, match := range matches {
		if len(match) < 2 || seen[match[1]] {
			continue
		}
		seen[match[1]] = true
		out = append(out, match[1])
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

type biliRecommendResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Item []struct {
			BVID string `json:"bvid"`
			Goto string `json:"goto"`
			URI  string `json:"uri"`
		} `json:"item"`
	} `json:"data"`
}

// biliRecommendBVIDs 取首页推荐流的视频；不登录时拿到的是通用推荐，登录后可接 Cookie 做个性化。
func biliRecommendBVIDs(limit int) ([]string, error) {
	fresh := 1 + rand.Intn(8)
	raw, err := biliGet(fmt.Sprintf(
		"https://api.bilibili.com/x/web-interface/index/top/feed/rcmd?ps=12&fresh_type=3&fresh_idx=%d", fresh))
	if err != nil {
		return nil, err
	}
	var payload biliRecommendResponse
	if json.Unmarshal(raw, &payload) != nil || payload.Code != 0 {
		return nil, fmt.Errorf("推荐接口返回异常：%s", firstNonEmpty(payload.Message, "未知错误"))
	}
	seen := map[string]bool{}
	out := make([]string, 0, limit)
	for _, item := range payload.Data.Item {
		bvid := strings.TrimSpace(item.BVID)
		if bvid == "" || seen[bvid] || (item.Goto != "" && item.Goto != "av") {
			continue
		}
		seen[bvid] = true
		out = append(out, bvid)
		if len(out) >= limit {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("首页推荐里没有解析到视频")
	}
	return out, nil
}

func biliFetchSubtitle(bvid string, cid int64) (string, string) {
	if cid <= 0 {
		return "", ""
	}
	raw, err := biliGet("https://api.bilibili.com/x/player/v2?bvid=" + url.QueryEscape(bvid) + "&cid=" + fmt.Sprint(cid))
	if err != nil {
		return "", ""
	}
	var player biliPlayerResponse
	if json.Unmarshal(raw, &player) != nil || player.Code != 0 {
		return "", ""
	}
	var picked *struct {
		Lan         string `json:"lan"`
		LanDoc      string `json:"lan_doc"`
		SubtitleURL string `json:"subtitle_url"`
	}
	for i := range player.Data.Subtitle.Subtitles {
		sub := &player.Data.Subtitle.Subtitles[i]
		if strings.Contains(strings.ToLower(sub.Lan), "zh") {
			picked = sub
			break
		}
	}
	if picked == nil && len(player.Data.Subtitle.Subtitles) > 0 {
		picked = &player.Data.Subtitle.Subtitles[0]
	}
	if picked == nil || strings.TrimSpace(picked.SubtitleURL) == "" {
		return "", ""
	}
	subURL := strings.TrimSpace(picked.SubtitleURL)
	if strings.HasPrefix(subURL, "//") {
		subURL = "https:" + subURL
	}
	raw, err = biliGet(subURL)
	if err != nil {
		return "", ""
	}
	var payload struct {
		Body []struct {
			Content string `json:"content"`
		} `json:"body"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return "", ""
	}
	lines := make([]string, 0, len(payload.Body))
	for _, line := range payload.Body {
		if text := strings.TrimSpace(line.Content); text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, " "), picked.LanDoc
}

func biliFetchComments(aid int64) string {
	if aid <= 0 {
		return ""
	}
	raw, err := biliGet("https://api.bilibili.com/x/v2/reply?type=1&oid=" + fmt.Sprint(aid) + "&sort=1&ps=20&pn=1")
	if err != nil {
		return ""
	}
	var reply biliReplyResponse
	if json.Unmarshal(raw, &reply) != nil || reply.Code != 0 {
		return ""
	}
	lines := make([]string, 0, len(reply.Data.Replies))
	for _, item := range reply.Data.Replies {
		if text := strings.TrimSpace(item.Content.Message); len(text) > 4 {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

type biliLearningItem struct {
	Title    string   `json:"title"`
	URL      string   `json:"url"`
	Owner    string   `json:"owner"`
	Desc     string   `json:"desc"`
	Tags     []string `json:"tags"`
	Pages    []string `json:"pages"`
	Subtitle string   `json:"subtitle"`
	Comments string   `json:"comments"`
}

// handleAgentBili 是网瘾鱼模式的只读入口：服务端直接请求 B 站搜索页 / 公开 API。
// 不启动浏览器、不登录、不发评论 / 点赞 / 投币 / 收藏 / 私信。
func (s *Server) handleAgentBili(w http.ResponseWriter, r *http.Request) {
	body, err := readJSON(r, 64*1024)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "code": "BILI_BAD_REQUEST", "message": "请求体无效"}, nil)
		return
	}
	accessParam, _ := body["access"].(string)
	if accessParam == "" {
		accessParam, _ = body["permission"].(string)
	}
	access := s.mcpAccess(accessParam)
	if !isLocal(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": "BILI_LOCAL_ONLY", "message": "网瘾鱼模式只对本机开放"}, nil)
		return
	}
	if access == "off" {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": "AGENT_DISABLED", "message": "AI 的电脑操作已在设置里关闭"}, nil)
		return
	}
	if !s.browserEnabledByUser() {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": "BILI_DISABLED", "message": "网瘾鱼模式没有打开"}, nil)
		return
	}
	topic := strings.TrimSpace(textOf(body["topic"]))
	source := strings.ToLower(strings.TrimSpace(textOf(body["source"])))
	useHome := source == "home" || topic == ""
	limit := 2
	if n, ok := body["limit"].(float64); ok && n >= 1 {
		limit = int(n)
	}
	if limit > 3 {
		limit = 3
	}

	var bvids []string
	label := topic
	if useHome {
		label = "首页推荐"
		bvids, err = biliRecommendBVIDs(limit)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "code": "BILI_RECOMMEND_FAILED", "message": "首页推荐获取失败：" + err.Error()}, nil)
			return
		}
	} else {
		bvids, err = biliSearchBVIDs(topic, limit)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "code": "BILI_SEARCH_FAILED", "message": "B 站搜索页打不开：" + err.Error()}, nil)
			return
		}
	}
	if len(bvids) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "code": "BILI_NO_RESULTS", "message": "没有解析到视频"}, nil)
		return
	}

	var out strings.Builder
	materials := make([]biliLearningItem, 0, limit)
	fmt.Fprintf(&out, "【B 站学习素材】\n主题：%s\n\n", label)
	read := 0
	for index, bvid := range bvids {
		if read > 0 && out.Len() > 14000 {
			break
		}
		raw, err := biliGet("https://api.bilibili.com/x/web-interface/view/detail?bvid=" + url.QueryEscape(bvid))
		if err != nil {
			continue
		}
		var detail biliViewDetailResponse
		if json.Unmarshal(raw, &detail) != nil || detail.Code != 0 {
			continue
		}
		view := detail.Data.View
		title := strings.TrimSpace(view.Title)
		if title == "" {
			continue
		}
		videoURL := "https://www.bilibili.com/video/" + bvid
		desc := strings.TrimSpace(view.Desc)
		fmt.Fprintf(&out, "%d. %s\n   BV：%s\n   作者：%s\n   链接：%s\n",
			index+1, title, bvid, strings.TrimSpace(view.Owner.Name), videoURL)
		if desc != "" {
			fmt.Fprintf(&out, "   简介：%s\n", biliClip(strings.ReplaceAll(desc, "\n", " "), 1500))
		}
		var tags []string
		for _, tag := range detail.Data.Tags {
			if name := strings.TrimSpace(tag.Name); name != "" {
				tags = append(tags, name)
			}
			if len(tags) >= 15 {
				break
			}
		}
		if len(tags) > 0 {
			fmt.Fprintf(&out, "   标签：%s\n", strings.Join(tags, " / "))
		}
		var pages []string
		for _, part := range view.Pages {
			if name := strings.TrimSpace(part.Part); name != "" && name != title {
				pages = append(pages, name)
			}
			if len(pages) >= 16 {
				break
			}
		}
		if len(pages) > 0 {
			fmt.Fprintf(&out, "   分 P：%s\n", biliClip(strings.Join(pages, " / "), 1600))
		}
		subtitle, subLang := biliFetchSubtitle(bvid, view.CID)
		comments := ""
		if subtitle != "" {
			fmt.Fprintf(&out, "   字幕（%s）：%s\n", firstNonEmpty(subLang, "自动"), biliClip(subtitle, 5000))
		} else if comments = biliFetchComments(view.AID); comments != "" {
			fmt.Fprintf(&out, "   公开评论摘录：%s\n", biliClip(strings.ReplaceAll(comments, "\n", " "), 2400))
		}
		materials = append(materials, biliLearningItem{
			Title:    title,
			URL:      videoURL,
			Owner:    strings.TrimSpace(view.Owner.Name),
			Desc:     biliClip(strings.ReplaceAll(desc, "\n", " "), 900),
			Tags:     tags,
			Pages:    pages,
			Subtitle: biliClip(subtitle, 2400),
			Comments: biliClip(strings.ReplaceAll(comments, "\n", " "), 1200),
		})
		out.WriteString("\n")
		read++
		time.Sleep(150 * time.Millisecond)
	}
	if read == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "code": "BILI_READ_FAILED", "message": "搜到了视频，但公开资料都没能读出来"}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "text": out.String(), "items": materials}, nil)
}
