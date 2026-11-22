package httpapi

// 记忆向量索引重建端点（M6）：页面只发「重建」，服务端读记忆库与会话、构建语料、
// 调嵌入、增量写入 vectors 桶。之前这套编排在页面侧，每次都要把整份语料与全部向量搬来搬去。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"elainachat/server/internal/memoryindex"
	"elainachat/server/internal/relay"
	"elainachat/server/internal/store"
)

const rebuildBodyMax = 8 << 20

type rebuildRequest struct {
	Fingerprint string `json:"fingerprint"`
	// Speaker 是角色名（会话原文里 AI 的说话人标签）。
	Speaker string `json:"speaker"`
	// Embed 是嵌入服务配置：与 /api/provider/embeddings 同形状（baseUrl / model / key / keyRef）。
	Embed struct {
		BaseURL string `json:"baseUrl"`
		Model   string `json:"model"`
		Key     string `json:"key"`
		KeyRef  string `json:"keyRef"`
	} `json:"embed"`
}

func (s *Server) handleMemoryIndexRebuild(w http.ResponseWriter, r *http.Request) {
	if s.memory == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "available": false, "message": "记忆索引不可用",
		}, nil)
		return
	}
	if s.relay == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok": false, "available": false, "message": "嵌入服务不可用",
		}, nil)
		return
	}
	var body rebuildRequest
	if err := readJSONInto(r, rebuildBodyMax, &body); err != nil {
		code := http.StatusBadRequest
		message := err.Error()
		if err == errBodyTooLarge {
			code = http.StatusRequestEntityTooLarge
			message = "重建请求体过大"
		}
		writeJSON(w, code, map[string]any{"ok": false, "message": message}, nil)
		return
	}
	fingerprint := strings.TrimSpace(body.Fingerprint)
	if fingerprint == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "message": "缺少 fingerprint"}, nil)
		return
	}
	// 同一时刻只放一个重建进来：重建同步占用最长 10 分钟并持全量语料内存，
	// 并发请求直接拒绝，而不是各自把嵌入费用与内存再付一遍。
	if !s.rebuildMu.TryLock() {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok": false, "fingerprint": fingerprint, "message": "已有一个索引重建在进行，请等它结束再试",
		}, nil)
		return
	}
	defer s.rebuildMu.Unlock()

	core, err := s.memory.Core()
	if err != nil {
		writeMemoryError(w, err)
		return
	}
	speaker := strings.TrimSpace(body.Speaker)
	if speaker == "" {
		speaker = "伊蕾娜"
	}
	// 会话正文的权威在 store：服务端自己读，页面不再上传整份对话（大对话几百条消息，
	// 每次重建都传一遍纯属浪费，也让两端看到的内容可能不一致）。
	conversations, err := s.loadConversationsForIndex()
	if err != nil {
		s.log.Warnf("Memory", "读取会话失败（本次只索引记忆条目）：%v", err)
		conversations = nil
	}
	corpus := memoryindex.BuildCorpus(core, conversations, speaker)

	embedCfg := body.Embed
	embed := func(ctx context.Context, texts []string) ([][]float64, int, error) {
		result, err := s.relay.Embed(ctx, relay.EmbedRequest{
			BaseURL:    embedCfg.BaseURL,
			Model:      embedCfg.Model,
			Key:        embedCfg.Key,
			KeyRef:     embedCfg.KeyRef,
			Input:      texts,
			RemoteAddr: r.RemoteAddr,
		})
		if err != nil {
			return nil, 0, err
		}
		return result.Embeddings, result.Dims, nil
	}

	// 重建可能嵌入上千条，用比普通请求宽得多的超时（不是"卡死"，是真的在跑）。
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	result, err := s.memory.Rebuild(ctx, memoryindex.RebuildRequest{
		Fingerprint: fingerprint,
		Corpus:      corpus,
		Embed:       embed,
	})
	if err != nil {
		s.log.Warnf("Memory", "向量索引重建失败（%s）：%v", fingerprint, err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"ok": false, "fingerprint": fingerprint, "message": "索引重建失败：" + err.Error(),
		}, nil)
		return
	}
	s.log.Infof("Memory", "向量索引重建完成：%s（语料 %d，嵌入 %d，删除 %d，维度 %d）",
		fingerprint, result.Total, result.Embedded, result.Deleted, result.Dims)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "result": result,
	}, nil)
}

// loadConversationsForIndex 从 store 读会话并转成索引需要的形状。
// 只取 id / title / 消息的 role/text/timestamp/hidden —— 索引不需要其它字段。
func (s *Server) loadConversationsForIndex() ([]memoryindex.Conversation, error) {
	values, err := s.store.Load()
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(values[store.ConversationKey])
	if raw == "" {
		return nil, nil
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	out := make([]memoryindex.Conversation, 0, len(list))
	for _, item := range list {
		if item == nil {
			continue
		}
		conv := memoryindex.Conversation{
			ID:    textOf(item["id"]),
			Title: textOf(item["title"]),
		}
		messages, _ := item["messages"].([]any)
		conv.Messages = make([]memoryindex.ConversationMessage, 0, len(messages))
		for _, rawMsg := range messages {
			msg, ok := rawMsg.(map[string]any)
			if !ok {
				continue
			}
			hidden, _ := msg["hidden"].(bool)
			conv.Messages = append(conv.Messages, memoryindex.ConversationMessage{
				ID:        textOf(msg["id"]),
				Role:      textOf(msg["role"]),
				Text:      textOf(msg["text"]),
				Timestamp: textOf(msg["timestamp"]),
				Hidden:    hidden,
			})
		}
		if conv.ID == "" {
			continue
		}
		out = append(out, conv)
	}
	return out, nil
}

func textOf(raw any) string {
	if text, ok := raw.(string); ok {
		return text
	}
	return ""
}
