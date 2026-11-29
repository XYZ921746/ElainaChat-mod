package store

// 会话的按 id 增量同步。
//
// 起因是一个实测得到的数据丢失：前端 saveConversations 发的是「整份会话数组」，
// 服务端 MergeAndSave 对这个键是纯覆盖。两台设备各自新建对话后，后写的一方
// 不知道自己缓存里没有对方的条目，于是第二次保存把对方的对话移进了回收站 ——
// 服务端日志里只有一次成功的 200，用户侧表现为「我的对话不见了」。
//
// 这里把写单位从「整份数组」换成「按 id 的增量」：客户端只提交自己改动过的会话
// 与显式删除的 id，其余条目服务端原样保留。同一会话在两台设备上都被改过时，
// 标量字段按 updatedAt 取新、消息按 id 取并集（同 id 取正文更长的一份 ——
// 流式回复是单调增长的，短的那份一定是更早的中间态）。
//
// 删除必须是显式操作，不能靠「数组里没有它」推断：本机没同步到别人新建的会话时，
// 那个 id 同样不在数组里，按删除处理就是把别人的数据删掉。

import (
	"bytes"
	"encoding/json"
	"sort"
	"time"
)

// ConversationChange 是一次会话增量提交。三个字段都可省略：
// 只提交 upserts 是最常见的形态（改了一段对话），deletes 只在真的删了对话时出现。
type ConversationChange struct {
	Upserts []json.RawMessage `json:"upserts"`
	Deletes []string          `json:"deletes"`
	Order   []string          `json:"order"`
	// Tombstones 是同步过来的删除墓碑（id → 毫秒）。与 Deletes 的区别：
	// Deletes 是「此刻用户点了删除」，无条件生效（用户就在眼前删的）；
	// 墓碑是「某台设备在某个时刻删过」，只在墓碑不早于条目 updatedAt 时才删 ——
	// 删完又被别的设备编辑过的会话，编辑优先（否则一次迟到的墓碑会吞掉新内容）。
	Tombstones map[string]int64 `json:"-"`
}

// RejectedConversation 是一条没能并入的提交，附带原因供前端提示。
// 不整批拒绝：一条坏数据不该让用户其它对话都存不上。
type RejectedConversation struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// ConversationMergeResult 是合并结果。Merged 是合并后的完整数组（canonical JSON），
// 前端拿它对齐本地状态；Upserts / Deletes 只含真正发生变化的条目，用于 SSE 广播。
type ConversationMergeResult struct {
	Merged   string                 `json:"merged"`
	Order    []string               `json:"order"`
	Applied  []string               `json:"applied"`
	Deleted  []string               `json:"deleted"`
	Rejected []RejectedConversation `json:"rejected"`
	Changed  bool                   `json:"changed"`
}

// convEntry 是解析后的一条会话：id、它的原始字段表与 updatedAt 时间戳。
// 保留字段表而不是整个 RawMessage，是为了能就地合并标量字段与消息列表；
// updatedAt 单独解析出来给墓碑比对用（「删了又回来」要靠它判断先后）。
type convEntry struct {
	id        string
	fields    map[string]json.RawMessage
	updatedAt int64 // 毫秒；0 = 没写或解析不出
}

// convUpdatedAtMillis 读 updatedAt（ISO8601 字符串）并转成毫秒；解析不了返回 0。
func convUpdatedAtMillis(fields map[string]json.RawMessage) int64 {
	text := jsonStringValue(fields["updatedAt"])
	if text == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}

// parseConvEntries 把会话数组解析成条目表，跳过结构不合法的元素。
// 与 writeCollection 的口径一致：非对象元素、解析失败的元素都不算条目。
func parseConvEntries(raw string) []convEntry {
	if raw == "" {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal([]byte(raw), &items) != nil {
		return nil
	}
	out := make([]convEntry, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		entry, ok := parseConvEntry(item)
		if !ok {
			continue
		}
		// 同一 id 只登记一次，位置取首次出现（与 writeCollection 一致）。
		if _, dup := seen[entry.id]; dup {
			continue
		}
		seen[entry.id] = struct{}{}
		out = append(out, entry)
	}
	return out
}

// parseConvEntry 解析单条会话；非对象 / 解析失败 / id 不合法都返回 false。
func parseConvEntry(item json.RawMessage) (convEntry, bool) {
	trimmed := bytes.TrimSpace(item)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return convEntry{}, false
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(trimmed, &fields) != nil {
		return convEntry{}, false
	}
	id := ensureID(fields, "conv")
	if id == "" {
		return convEntry{}, false
	}
	return convEntry{id: id, fields: fields, updatedAt: convUpdatedAtMillis(fields)}, true
}

// mergeConversations 把一次增量并进现有条目表，返回新表与统计。
// 输入表不会被修改：调用方（缓存）在写盘成功前仍持有旧值。
func mergeConversations(existing []convEntry, change ConversationChange) ([]convEntry, ConversationMergeResult) {
	result := ConversationMergeResult{Applied: []string{}, Deleted: []string{}, Rejected: []RejectedConversation{}}

	byID := make(map[string]int, len(existing))
	merged := make([]convEntry, 0, len(existing)+len(change.Upserts))
	for _, entry := range existing {
		byID[entry.id] = len(merged)
		merged = append(merged, entry)
	}

	// 删除先做：同一次提交里既 upsert 又 delete 同一个 id 时，删除优先
	// （用户点了删除，随后那次自动保存的残留快照不该把它复活）。
	deleteSet := make(map[string]struct{}, len(change.Deletes))
	for _, id := range change.Deletes {
		if !safeID.MatchString(id) {
			continue
		}
		deleteSet[id] = struct{}{}
	}
	// 墓碑：别的设备（或本设备的旧提交）留下的删除意图，只在「墓碑不早于条目 updatedAt」
	// 时才生效 —— 删完又被谁编辑过的会话，新内容优先，否则一次迟到的墓碑会把它吞掉。
	tombstoned := func(id string, updatedAt int64) bool {
		at, ok := change.Tombstones[id]
		if !ok {
			return false
		}
		return updatedAt <= 0 || at >= updatedAt
	}

	changed := false
	for _, raw := range change.Upserts {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			result.Rejected = append(result.Rejected, RejectedConversation{Reason: "条目不是 JSON 对象"})
			continue
		}
		fields := map[string]json.RawMessage{}
		if json.Unmarshal(trimmed, &fields) != nil {
			result.Rejected = append(result.Rejected, RejectedConversation{Reason: "条目解析失败"})
			continue
		}
		id := ensureID(fields, "conv")
		if !safeID.MatchString(id) {
			result.Rejected = append(result.Rejected, RejectedConversation{ID: id, Reason: "id 不合法"})
			continue
		}
		if _, doomed := deleteSet[id]; doomed {
			continue
		}
		incomingAt := convUpdatedAtMillis(fields)
		if tombstoned(id, incomingAt) {
			// 这条在别的设备上被删过，且删除不早于这次提交：不复活。
			continue
		}
		if at, exists := byID[id]; exists {
			combined := mergeConversation(merged[at].fields, fields)
			// 合并后与原文一致就不算变化：避免同一份内容反复广播、反复触发其它设备重渲染。
			if sameFields(merged[at].fields, combined) {
				continue
			}
			merged[at].fields = combined
			merged[at].updatedAt = convUpdatedAtMillis(combined)
			result.Applied = append(result.Applied, id)
			changed = true
			continue
		}
		byID[id] = len(merged)
		merged = append(merged, convEntry{id: id, fields: fields, updatedAt: incomingAt})
		result.Applied = append(result.Applied, id)
		changed = true
	}

	// 删除：显式删除与生效的墓碑一起从条目表里摘掉，位置与顺序随之收敛。
	if len(deleteSet) > 0 || len(change.Tombstones) > 0 {
		kept := merged[:0]
		for _, entry := range merged {
			_, explicit := deleteSet[entry.id]
			if explicit || tombstoned(entry.id, entry.updatedAt) {
				result.Deleted = append(result.Deleted, entry.id)
				changed = true
				continue
			}
			kept = append(kept, entry)
		}
		merged = kept
	}

	// 顺序：客户端给的 order 决定已知条目的相对位置，它不知道的条目（别的设备新建的）
	// 追加在后面而不是丢掉 —— 丢掉的正是本次要修的那个 bug。
	if len(change.Order) > 0 {
		before := convEntryIDs(merged)
		merged = reorderConversations(merged, change.Order)
		if !sameStringOrder(before, convEntryIDs(merged)) {
			// 纯拖拽排序也要落盘：不标记变化的话这次提交会被当成「无事发生」跳过，
			// 侧栏顺序就永远只在发起的那台设备上生效。
			changed = true
		}
	}

	result.Merged = marshalConvEntries(merged)
	result.Order = convEntryIDs(merged)
	result.Changed = changed || len(result.Deleted) > 0
	return merged, result
}

// reorderConversations 按 order 重排：order 里有的按 order 的相对次序排在前面，
// order 里没有的（本设备还不知道的）保持原有相对次序追加在后面。
func reorderConversations(entries []convEntry, order []string) []convEntry {
	if len(entries) == 0 {
		return entries
	}
	position := make(map[string]int, len(order))
	for i, id := range order {
		if _, exists := position[id]; !exists {
			position[id] = i
		}
	}
	out := make([]convEntry, 0, len(entries))
	known := make([]convEntry, 0, len(entries))
	unknown := make([]convEntry, 0, len(entries))
	for _, entry := range entries {
		if _, ok := position[entry.id]; ok {
			known = append(known, entry)
			continue
		}
		unknown = append(unknown, entry)
	}
	sort.SliceStable(known, func(i, j int) bool {
		return position[known[i].id] < position[known[j].id]
	})
	out = append(out, known...)
	out = append(out, unknown...)
	return out
}

// mergeConversation 合并同一 id 的两份会话。
// 标量字段（标题 / 分类 / 置顶 / 人设 / 模型…）按 updatedAt 取新的一份；
// 消息列表单独按 id 取并集，这样「两台设备同时聊同一段对话」两条消息都留得住。
func mergeConversation(server, incoming map[string]json.RawMessage) map[string]json.RawMessage {
	base, winner := server, incoming
	// 必须按解析后的时刻比，不能比字符串：ISO8601 的字符串序只在「同为 UTC 且小数位一致」时
	// 才等于时间序。带时区偏移的（2026-11-27T09:00:00+08:00 早于 2026-11-27T02:00:00Z，
	// 但字符串更大）会让旧值盖掉新编辑 —— 用户表现为「改了标题又被改回去」。
	if convUpdatedAtMillis(server) > convUpdatedAtMillis(incoming) {
		base, winner = incoming, server
	}
	out := make(map[string]json.RawMessage, len(winner)+1)
	for k, v := range base {
		out[k] = v
	}
	for k, v := range winner {
		out[k] = v
	}
	// messages 不跟随标量字段的胜负：两边各自追加过消息时，输的那份也有对方没有的条目。
	if serverMsgs, ok := server["messages"]; ok {
		if incomingMsgs, ok2 := incoming["messages"]; ok2 {
			out["messages"] = mergeMessageLists(serverMsgs, incomingMsgs)
		}
	}
	return out
}

// mergeMessageLists 按消息 id 取并集：服务端顺序在前，客户端独有的追加在后；
// 同一 id 保留正文更长的那份（流式回复单调增长，短的一定是更早的中间态）。
// 消息没有 id 时无法判重，两份都保留 —— 宁可重复显示，也不静默丢一条用户消息。
func mergeMessageLists(serverRaw, incomingRaw json.RawMessage) json.RawMessage {
	var serverList, incomingList []json.RawMessage
	serverOK := json.Unmarshal(serverRaw, &serverList) == nil
	incomingOK := json.Unmarshal(incomingRaw, &incomingList) == nil
	switch {
	case !serverOK:
		return incomingRaw
	case !incomingOK:
		return serverRaw
	}
	if len(incomingList) == 0 {
		return serverRaw
	}
	if len(serverList) == 0 {
		return incomingRaw
	}

	type slot struct {
		raw  json.RawMessage
		size int
	}
	byID := make(map[string]int, len(serverList))
	out := make([]json.RawMessage, 0, len(serverList)+len(incomingList))
	for _, raw := range serverList {
		id := messageID(raw)
		if id != "" {
			if _, dup := byID[id]; dup {
				continue
			}
			byID[id] = len(out)
		}
		out = append(out, raw)
	}
	for _, raw := range incomingList {
		id := messageID(raw)
		if id == "" {
			out = append(out, raw)
			continue
		}
		at, exists := byID[id]
		if !exists {
			byID[id] = len(out)
			out = append(out, raw)
			continue
		}
		// 同一 id：取正文更长的一份。相等时不替换，保持服务端现值（避免无谓的写盘与广播）。
		if messageTextLen(raw) > messageTextLen(out[at]) {
			out[at] = raw
		}
	}
	encoded, err := marshalCompact(out)
	if err != nil {
		return serverRaw
	}
	return encoded
}

// messageID 取消息的 id；没有或类型不对时返回空串。
func messageID(raw json.RawMessage) string {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	return jsonStringValue(fields["id"])
}

// messageTextLen 取消息正文长度，用于「同 id 取更长」的判定。非字符串按 0 处理。
func messageTextLen(raw json.RawMessage) int {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil {
		return 0
	}
	return len(jsonStringValue(fields["text"]))
}

// jsonStringValue 读一个 JSON 字符串字段，非字符串 / 缺失返回空串。
func jsonStringValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return ""
	}
	return text
}

// sameFields 判断两份字段表内容是否一致（键数 + 逐键字节比对）。
// 只在合并后做一次比较，用于跳过「内容没变」的广播。
func sameFields(a, b map[string]json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || !bytes.Equal(av, bv) {
			return false
		}
	}
	return true
}

func marshalConvEntries(entries []convEntry) string {
	items := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		encoded, err := marshalCompact(entry.fields)
		if err != nil {
			continue
		}
		items = append(items, encoded)
	}
	text, err := marshalCompact(items)
	if err != nil {
		return ""
	}
	return string(text)
}

func convEntryIDs(entries []convEntry) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.id)
	}
	return out
}

// sameStringOrder 判断两份 id 序列是否同序（用于识别「只有顺序变了」这种有效改动）。
func sameStringOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
