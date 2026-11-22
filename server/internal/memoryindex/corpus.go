package memoryindex

// 向量索引重建编排（M6）：原本在页面侧（memory-vectors.js 的 ensureMemoryVectorIndex）。
// 语料来自「六类目记忆 + 会话原文」，两者服务端都是权威；嵌入调用走 relay 的内部出口。
// 页面只需发一次「重建」指令，不再把整份语料与全部向量搬来搬去。
//
// 与页面侧保持同口径的关键点：
//   - 条目 id / 文本形状必须逐字一致（diary:<conv>|<date>、<kind>:<fnv>、msg:<conv>:<id>），
//     否则老索引会被整体判为"全部变了"，白付一次全量嵌入；
//   - 语料顺序即裁剪优先级（记忆条目在前、对话按时间从新到旧）；
//   - 指纹带格式与切词版本（int8q1 / kw2）。

import (
	"encoding/base64"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

func parseInLocation(layout, value string) (int64, error) {
	ts, err := time.ParseInLocation(layout, value, time.Local)
	if err != nil {
		return 0, err
	}
	return ts.UnixMilli(), nil
}

// CorpusItem 是一条待嵌入的语料。
type CorpusItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	ConvID string `json:"convId,omitempty"`
	Title  string `json:"title,omitempty"`
	Date   string `json:"date,omitempty"`
	Role   string `json:"role,omitempty"`
	// Content 只对 diary 有意义（页面按它取日记正文）。
	Content string `json:"content,omitempty"`
}

// ConversationMessage 是会话里参与索引的一条消息（页面只把需要的字段传上来）。
type ConversationMessage struct {
	ID        string `json:"id,omitempty"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
	Hidden    bool   `json:"hidden,omitempty"`
}

// Conversation 是一条会话（标题 + 消息序列）。
type Conversation struct {
	ID       string                `json:"id"`
	Title    string                `json:"title,omitempty"`
	Messages []ConversationMessage `json:"messages"`
}

const (
	// 与前端 MEMORY_VECTOR_MAX_ITEMS / MEMORY_VECTOR_BATCH 同值。
	corpusMaxItems = 3000
	embedBatchSize = 32
)

// BuildCorpus 按前端 memoryVectorBuildCorpus 的同口径构造语料：
// 记忆条目（日记 → promise/preference/motivation/pivotal_memory → plan）在前，
// 会话原文按时间从新到旧，最后整体截断到 corpusMaxItems。
func BuildCorpus(core Core, conversations []Conversation, speaker string) []CorpusItem {
	items := make([]CorpusItem, 0, 256)
	items = append(items, memoryCorpusItems(core)...)
	items = append(items, messageCorpusItems(conversations, speaker)...)
	if len(items) > corpusMaxItems {
		items = items[:corpusMaxItems]
	}
	return items
}

func memoryCorpusItems(core Core) []CorpusItem {
	out := []CorpusItem{}
	push := func(item CorpusItem) {
		body := collapseSpace(item.Text)
		if body == "" {
			return
		}
		item.Text = body
		out = append(out, item)
	}
	for _, entry := range core.Diary {
		essences := strings.Join(entry.Essences, " ")
		push(CorpusItem{
			ID:      "diary:" + entry.ConversationID + "|" + entry.Date,
			Kind:    "diary",
			Text:    entry.Content + " " + essences,
			ConvID:  entry.ConversationID,
			Date:    entry.Date,
			Title:   entry.ConversationTitle,
			Content: entry.Content,
		})
	}
	for _, kind := range []string{"promise", "preference", "motivation", "pivotal_memory"} {
		var list []string
		switch kind {
		case "promise":
			list = core.Promise
		case "preference":
			list = core.Preference
		case "motivation":
			list = core.Motivation
		case "pivotal_memory":
			list = core.PivotalMemory
		}
		for _, text := range list {
			push(CorpusItem{ID: kind + ":" + contentHash(text), Kind: kind, Text: text})
		}
	}
	for _, plan := range core.Plan {
		body := plan.Date
		if plan.Content != "" {
			if body != "" {
				body += " · " + plan.Content
			} else {
				body = plan.Content
			}
		}
		push(CorpusItem{ID: "plan:" + contentHash(body), Kind: "plan", Text: body, Date: plan.Date})
	}
	return out
}

func messageCorpusItems(conversations []Conversation, speaker string) []CorpusItem {
	type dated struct {
		item CorpusItem
		ts   int64
	}
	collected := []dated{}
	for _, conv := range conversations {
		title := conv.Title
		for index, msg := range conv.Messages {
			if msg.Hidden {
				continue
			}
			if msg.Role != "user" && msg.Role != "ai" && msg.Role != "assistant" {
				continue
			}
			body := collapseSpace(msg.Text)
			if body == "" {
				continue
			}
			who := speaker
			if msg.Role == "user" {
				who = "用户"
			}
			if who == "" {
				who = "伊蕾娜"
			}
			prefix := ""
			if title != "" {
				prefix = "[" + title + "] "
			}
			// 消息自带稳定 id：用下标时删/改一条会让其后所有 id 偏移，整段会话都要重新嵌入。
			suffix := strconv.Itoa(index)
			if msg.ID != "" {
				suffix = msg.ID
			}
			collected = append(collected, dated{
				item: CorpusItem{
					ID:     "msg:" + conv.ID + ":" + suffix,
					Kind:   "msg",
					Text:   prefix + who + "：" + body,
					ConvID: conv.ID,
					Title:  title,
					Role:   msg.Role,
					Date:   msg.Timestamp,
				},
				ts: parseLooseTime(msg.Timestamp),
			})
		}
	}
	// 会话原文按时间从新到旧（时间解析不了排后面，保持原顺序）。
	sort.SliceStable(collected, func(i, j int) bool { return collected[i].ts > collected[j].ts })
	out := make([]CorpusItem, 0, len(collected))
	for _, entry := range collected {
		out = append(out, entry.item)
	}
	return out
}

// collapseSpace 与前端 `String(x).replace(/\s+/g, ' ').trim()` 同义。
func collapseSpace(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	pendingSpace := false
	started := false
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x00A0 {
			pendingSpace = true
			continue
		}
		if pendingSpace && started {
			b.WriteByte(' ')
		}
		pendingSpace = false
		started = true
		b.WriteRune(r)
	}
	return b.String()
}

// parseLooseTime 只用于「新→旧」排序：认 ISO 与常见的本地时间串，认不出返回 0。
func parseLooseTime(raw string) int64 {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006/01/02 15:04:05",
		"2006-01-02",
	} {
		if ts, err := parseInLocation(layout, text); err == nil {
			return ts
		}
	}
	// 形如 "17:35" 的纯时刻：按今天算，只求相对顺序稳定。
	if len(text) == 5 && text[2] == ':' {
		hour, err1 := strconv.Atoi(text[:2])
		minute, err2 := strconv.Atoi(text[3:])
		if err1 == nil && err2 == nil {
			return int64(hour*3600 + minute*60)
		}
	}
	return 0
}

// QuantizeInt8 与前端 memoryVectorQuantize 同口径：先 L2 归一，再 round(x*127) 夹到 [-127,127]，
// 存为 value+128。返回的字节序列就是 vectors 表的 vec 列。
func QuantizeInt8(vector []float64) []byte {
	norm := 0.0
	for _, v := range vector {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	out := make([]byte, len(vector))
	for i, v := range vector {
		value := 0.0
		if norm > 0 {
			value = v / norm
		}
		fixed := int(math.Round(value * 127))
		if fixed > 127 {
			fixed = 127
		}
		if fixed < -127 {
			fixed = -127
		}
		out[i] = byte(fixed + 128)
	}
	return out
}

// QuantizeBase64 是 QuantizeInt8 的 base64 形态（vectors 表 / HTTP 都用它）。
func QuantizeBase64(vector []float64) string {
	return base64.StdEncoding.EncodeToString(QuantizeInt8(vector))
}
