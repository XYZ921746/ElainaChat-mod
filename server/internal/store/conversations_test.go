package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 会话增量同步的核心回归：两台设备各自新建对话，谁都不该把对方的删掉。
// 这是实测到的真实数据丢失路径（整份数组覆盖 → 后写者把对方条目移进回收站）。
func TestMergeConversationsKeepsOtherDeviceEntries(t *testing.T) {
	s := New(t.TempDir(), nil)

	// 设备 A 新建 conv-a
	if _, err := s.MergeConversations(ConversationChange{
		Upserts: []json.RawMessage{json.RawMessage(`{"id":"conv-a","title":"A 的对话","messages":[]}`)},
	}); err != nil {
		t.Fatalf("A 写入失败：%v", err)
	}

	// 设备 B 的缓存里只有 conv-b（它没同步到 A 的），提交自己的增量
	result, err := s.MergeConversations(ConversationChange{
		Upserts: []json.RawMessage{json.RawMessage(`{"id":"conv-b","title":"B 的对话","messages":[]}`)},
	})
	if err != nil {
		t.Fatalf("B 写入失败：%v", err)
	}

	ids := result.Order
	if len(ids) != 2 || !containsStr(ids, "conv-a") || !containsStr(ids, "conv-b") {
		t.Fatalf("两条会话都应保留，实际 %v", ids)
	}

	// 关键回归：B 再写一次（模拟普通操作触发的自动保存），A 的条目必须还在
	if _, err := s.MergeConversations(ConversationChange{
		Upserts: []json.RawMessage{json.RawMessage(`{"id":"conv-b","title":"B 的对话（改名）","messages":[]}`)},
	}); err != nil {
		t.Fatalf("B 二次写入失败：%v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(got[ConversationKey]), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("A 的对话不该被 B 的第二次写入删掉，实际只剩 %d 条：%s", len(list), got[ConversationKey])
	}
}

// 同一段对话两边各追加一条消息：两条都必须留下（消息按 id 取并集）。
func TestMergeConversationsUnionsMessages(t *testing.T) {
	s := New(t.TempDir(), nil)
	base := `{"id":"shared","title":"共享","updatedAt":"2026-01-01T00:00:00.000Z","messages":[{"id":"m0","role":"user","text":"起点"}]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(base)}}); err != nil {
		t.Fatal(err)
	}

	// 两台设备基于同一基线各自追加
	a := `{"id":"shared","title":"共享","updatedAt":"2026-01-01T00:01:00.000Z","messages":[{"id":"m0","role":"user","text":"起点"},{"id":"m-a","role":"user","text":"A 说的话"}]}`
	b := `{"id":"shared","title":"共享","updatedAt":"2026-01-01T00:02:00.000Z","messages":[{"id":"m0","role":"user","text":"起点"},{"id":"m-b","role":"user","text":"B 说的话"}]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(a)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(b)}}); err != nil {
		t.Fatal(err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Messages []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(got[ConversationKey]), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("应只有一个会话，实际 %d", len(list))
	}
	var ids []string
	for _, m := range list[0].Messages {
		ids = append(ids, m.ID)
	}
	for _, want := range []string{"m0", "m-a", "m-b"} {
		if !containsStr(ids, want) {
			t.Fatalf("消息 %s 丢了，实际 %v", want, ids)
		}
	}
}

// 同一 id 的消息取正文更长的那份：流式回复单调增长，短的是更早的中间态。
func TestMergeConversationsKeepsLongerMessageText(t *testing.T) {
	s := New(t.TempDir(), nil)
	short := `{"id":"c1","messages":[{"id":"m1","role":"assistant","text":"你好"}]}`
	long := `{"id":"c1","messages":[{"id":"m1","role":"assistant","text":"你好，我是伊蕾娜。"}]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(short)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(long)}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Load()
	if !containsText(got[ConversationKey], "我是伊蕾娜") {
		t.Fatalf("应保留更长的那份正文：%s", got[ConversationKey])
	}

	// 反向再来一次：先长后短，短的不该覆盖长的
	s2 := New(t.TempDir(), nil)
	if _, err := s2.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(long)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(short)}}); err != nil {
		t.Fatal(err)
	}
	got2, _ := s2.Load()
	if !containsText(got2[ConversationKey], "我是伊蕾娜") {
		t.Fatalf("短正文不该覆盖长正文：%s", got2[ConversationKey])
	}
}

// 显式删除必须生效，且不能误删同一次提交里的其它条目。
func TestMergeConversationsDeletesOnlyExplicitIDs(t *testing.T) {
	s := New(t.TempDir(), nil)
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{
		json.RawMessage(`{"id":"keep","messages":[]}`),
		json.RawMessage(`{"id":"gone","messages":[]}`),
	}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.MergeConversations(ConversationChange{Deletes: []string{"gone"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Order) != 1 || result.Order[0] != "keep" {
		t.Fatalf("只应剩 keep，实际 %v", result.Order)
	}
	if !containsStr(result.Deleted, "gone") {
		t.Fatalf("删除应回传 gone，实际 %v", result.Deleted)
	}
}

// 同一次提交里既 upsert 又 delete 同一个 id：删除优先（用户点了删除，
// 随后那次自动保存的残留快照不该把它复活）。
func TestMergeConversationsDeleteWinsOverUpsert(t *testing.T) {
	s := New(t.TempDir(), nil)
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(`{"id":"c1","messages":[]}`)}}); err != nil {
		t.Fatal(err)
	}
	result, err := s.MergeConversations(ConversationChange{
		Upserts: []json.RawMessage{json.RawMessage(`{"id":"c1","title":"复活尝试","messages":[]}`)},
		Deletes: []string{"c1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if containsStr(result.Order, "c1") {
		t.Fatalf("删除应优先于同批 upsert，实际 %v", result.Order)
	}
}

// order 里没有的条目（别的设备新建的）必须追加在后面，而不是被丢弃。
func TestMergeConversationsOrderKeepsUnknownEntries(t *testing.T) {
	s := New(t.TempDir(), nil)
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{
		json.RawMessage(`{"id":"a","messages":[]}`),
		json.RawMessage(`{"id":"b","messages":[]}`),
		json.RawMessage(`{"id":"c","messages":[]}`),
	}}); err != nil {
		t.Fatal(err)
	}
	// 客户端只知道 a 和 c，给了自己的顺序
	result, err := s.MergeConversations(ConversationChange{Order: []string{"c", "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Order) != 3 {
		t.Fatalf("b 不该被丢，实际 %v", result.Order)
	}
	if result.Order[0] != "c" || result.Order[1] != "a" || result.Order[2] != "b" {
		t.Fatalf("已知条目按 order、未知条目追加在后，实际 %v", result.Order)
	}
}

// 没有实质变化的重复提交不写盘、不广播（Changed=false）。
func TestMergeConversationsNoChangeSkipsWrite(t *testing.T) {
	s := New(t.TempDir(), nil)
	raw := json.RawMessage(`{"id":"c1","title":"标题","messages":[]}`)
	first, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{raw}})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Changed {
		t.Fatal("首次写入应算变化")
	}
	second, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{raw}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Changed {
		t.Fatalf("同一份内容重复提交不该算变化：applied=%v", second.Applied)
	}
	if len(second.Applied) != 0 {
		t.Fatalf("重复提交不该有 applied：%v", second.Applied)
	}
}

// 缓存与磁盘必须一致：合并后 Load 读到的就是合并后的值。
func TestMergeConversationsCacheMatchesDisk(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, nil)
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(`{"id":"c1","messages":[]}`)}}); err != nil {
		t.Fatal(err)
	}
	// 换一个 Store 实例读同一目录：走的是真正的磁盘路径，不是进程内缓存
	reopened := New(dir, nil)
	got, err := reopened.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !containsText(got[ConversationKey], `"c1"`) {
		t.Fatalf("磁盘上没有会话：%q", got[ConversationKey])
	}
}

// 非法条目被拒收并回传原因，但不影响同批合法条目落盘。
func TestMergeConversationsRejectsBadEntryKeepsGood(t *testing.T) {
	s := New(t.TempDir(), nil)
	result, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{
		json.RawMessage(`"不是对象"`),
		json.RawMessage(`{"id":"good","messages":[]}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rejected) != 1 {
		t.Fatalf("应有 1 条被拒收，实际 %v", result.Rejected)
	}
	if !containsStr(result.Order, "good") {
		t.Fatalf("合法条目应落盘，实际 %v", result.Order)
	}
}

// 与整表写入（POST /api/store）共存：整表写会覆盖，增量写仍在其后正常合并。
func TestMergeConversationsCoexistsWithWholeArrayWrite(t *testing.T) {
	s := New(t.TempDir(), nil)
	whole := `[{"id":"c1","title":"整表写入","messages":[]}]`
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &whole}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(`{"id":"c2","messages":[]}`)}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Load()
	var list []map[string]any
	if err := json.Unmarshal([]byte(got[ConversationKey]), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("整表写入后增量应能并入，实际 %d 条：%s", len(list), got[ConversationKey])
	}
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func containsText(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}

// 墓碑：别的设备删过的会话，不能被这台设备的一次旧提交复活。
func TestMergeConversationsTombstoneBlocksResurrection(t *testing.T) {
	s := New(t.TempDir(), nil)
	base := `{"id":"c1","title":"要删的","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(base)}}); err != nil {
		t.Fatal(err)
	}

	// 墓碑写在条目之后：删除意图生效
	tomb := int64(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).UnixMilli())
	result, err := s.MergeConversations(ConversationChange{Tombstones: map[string]int64{"c1": tomb}})
	if err != nil {
		t.Fatal(err)
	}
	if containsStr(result.Order, "c1") {
		t.Fatalf("墓碑应删掉 c1，实际 %v", result.Order)
	}

	// 一台还没同步到的设备拿旧快照提交：不得复活
	result, err = s.MergeConversations(ConversationChange{
		Upserts:    []json.RawMessage{json.RawMessage(base)},
		Tombstones: map[string]int64{"c1": tomb},
	})
	if err != nil {
		t.Fatal(err)
	}
	if containsStr(result.Order, "c1") {
		t.Fatalf("旧提交不得复活已删会话，实际 %v", result.Order)
	}
}

// 墓碑早于条目 updatedAt（删完又被编辑过）：编辑优先，不删。
func TestMergeConversationsOldTombstoneKeepsEditedConversation(t *testing.T) {
	s := New(t.TempDir(), nil)
	base := `{"id":"c1","title":"旧","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(base)}}); err != nil {
		t.Fatal(err)
	}
	// 先记录一条更早的墓碑，再用更新的内容提交
	oldTomb := int64(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC).UnixMilli())
	edited := `{"id":"c1","title":"删完又被编辑","updatedAt":"2026-02-01T00:00:00.000Z","messages":[]}`
	result, err := s.MergeConversations(ConversationChange{
		Upserts:    []json.RawMessage{json.RawMessage(edited)},
		Tombstones: map[string]int64{"c1": oldTomb},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !containsStr(result.Order, "c1") {
		t.Fatalf("墓碑早于 updatedAt 时不应删，实际 %v", result.Order)
	}
	got, _ := s.Load()
	if !containsText(got[ConversationKey], "删完又被编辑") {
		t.Fatalf("更新后的内容应保留：%s", got[ConversationKey])
	}
}

// 整表写（旧客户端 / APK）必须走同一内核：不在本次提交里的会话不能被删掉。
func TestMergeAndSaveWholeArrayKeepsUnseenEntries(t *testing.T) {
	s := New(t.TempDir(), nil)
	a := JSONArray(t, `{"id":"conv-a","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}`)
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &a}); err != nil {
		t.Fatal(err)
	}

	// 另一台设备只知道自己那条，整表提交
	b := JSONArray(t, `{"id":"conv-b","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}`)
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &b}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Load()
	var list []map[string]any
	if err := json.Unmarshal([]byte(got[ConversationKey]), &list); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, StringField(item, "id"))
	}
	if !containsStr(ids, "conv-a") || !containsStr(ids, "conv-b") {
		t.Fatalf("整表写也应保留未提交的条目，实际 %v", ids)
	}
}

// 整表写 + 墓碑：删除必须由墓碑表达，不能靠「不在提交里」。
func TestMergeAndSaveWholeArrayDeletesByTombstone(t *testing.T) {
	s := New(t.TempDir(), nil)
	both := JSONArray(t, `{"id":"keep","messages":[]}`, `{"id":"gone","messages":[]}`)
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &both}); err != nil {
		t.Fatal(err)
	}
	// 只提交 keep，同时给 gone 一条墓碑。
	// 时间戳必须相对「现在」：墓碑有 30 天 TTL（过期即清，否则会永久挡住备份恢复），
	// 写死一个绝对日期会让这条用例随着日历推移自己失效。
	onlyKeep := JSONArray(t, `{"id":"keep","messages":[]}`)
	tomb := fmt.Sprintf(`{"gone": %d}`, time.Now().Add(-time.Hour).UnixMilli())
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &onlyKeep, ConvTombstoneKey: &tomb}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Load()
	if containsText(got[ConversationKey], `"gone"`) {
		t.Fatalf("墓碑应删掉 gone：%s", got[ConversationKey])
	}
	if !containsText(got[ConversationKey], `"keep"`) {
		t.Fatalf("keep 应保留：%s", got[ConversationKey])
	}
}

// 墓碑单位必须是毫秒：纳秒会让「墓碑不早于条目」恒真，把全部会话删光。
func TestParseConversationTombstonesUsesMillis(t *testing.T) {
	got := parseConversationTombstones(`{"c1": 1767225600000}`)
	if got["c1"] != 1767225600000 {
		t.Fatalf("墓碑应保持毫秒，实际 %d", got["c1"])
	}
	// 与 convEntry 的口径对齐：同一天的时间比较必须成立
	fields := map[string]json.RawMessage{"updatedAt": json.RawMessage(`"2026-01-01T00:00:00.000Z"`)}
	if convUpdatedAtMillis(fields) != 1767225600000 {
		t.Fatalf("updatedAt 解析口径应与墓碑一致，实际 %d", convUpdatedAtMillis(fields))
	}
}

// 测试辅助：把若干 JSON 对象拼成数组串；JSONArray 失败即 fail。
func JSONArray(t *testing.T, items ...string) string {
	t.Helper()
	var out []json.RawMessage
	for _, item := range items {
		if !json.Valid([]byte(item)) {
			t.Fatalf("非法 JSON：%s", item)
		}
		out = append(out, json.RawMessage(item))
	}
	text, err := marshalCompact(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// StringField 取对象里的字符串字段，用于断言。
func StringField(item map[string]any, key string) string {
	if v, ok := item[key].(string); ok {
		return v
	}
	return ""
}

// updatedAt 必须按解析后的时刻比，不能比字符串。
// ISO8601 的字符串序只在「同为 UTC 且小数位一致」时才等于时间序：
// 2026-11-27T09:00:00+08:00（=01:00Z）字符串更大，但实际早于 2026-11-27T02:00:00Z。
// 按字符串比会让服务端的旧值盖掉客户端的新编辑 —— 用户表现为「改了标题又被改回去」。
func TestMergeConversationComparesUpdatedAtAsTime(t *testing.T) {
	server := parseConvFieldsForTest(t, `{"id":"conv-x","title":"旧标题","updatedAt":"2026-11-27T09:00:00+08:00"}`)
	incoming := parseConvFieldsForTest(t, `{"id":"conv-x","title":"新标题","updatedAt":"2026-11-27T02:00:00Z"}`)
	merged := mergeConversation(server, incoming)
	if got := jsonStringValue(merged["title"]); got != "新标题" {
		t.Fatalf("应保留更晚的那份（客户端 02:00Z 晚于服务端 01:00Z），实际 %q", got)
	}

	// 反方向：服务端更晚时不能被旧提交盖回去。
	server2 := parseConvFieldsForTest(t, `{"id":"conv-y","title":"服务端新","updatedAt":"2026-11-27T02:00:00Z"}`)
	incoming2 := parseConvFieldsForTest(t, `{"id":"conv-y","title":"客户端旧","updatedAt":"2026-11-27T09:00:00+08:00"}`)
	merged2 := mergeConversation(server2, incoming2)
	if got := jsonStringValue(merged2["title"]); got != "服务端新" {
		t.Fatalf("服务端更晚时应保留服务端值，实际 %q", got)
	}
}

// parseConvFieldsForTest 把一条会话 JSON 解成字段表（测试专用）。
func parseConvFieldsForTest(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatalf("用例夹具不是合法 JSON 对象：%v", err)
	}
	return fields
}

// 显式删除必须落墓碑：否则一台离线设备（或旧客户端整表写）的下一次提交会把它复活
// ——「删除只在本机生效」是用户最难理解、也最容易丢数据的一类故障。
func TestExplicitDeleteRecordsTombstone(t *testing.T) {
	s := New(t.TempDir(), nil)
	base := `{"id":"conv-del","title":"要删的","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}`
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(base)}}); err != nil {
		t.Fatal(err)
	}

	// 用户点删除：只发 deletes，不带墓碑键。
	if _, err := s.MergeConversations(ConversationChange{Deletes: []string{"conv-del"}}); err != nil {
		t.Fatal(err)
	}

	// 墓碑必须已经落盘（不是只在内存里）：换一个 Store 实例读同一目录。
	reopened := New(s.dataDir, nil)
	got, err := reopened.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !containsStr([]string{got[ConvTombstoneKey]}, "") {
		// 仅为可读性：下面才是真断言
	}
	var tombs map[string]int64
	if err := json.Unmarshal([]byte(got[ConvTombstoneKey]), &tombs); err != nil {
		t.Fatalf("墓碑键应是 JSON 对象：%q", got[ConvTombstoneKey])
	}
	if _, ok := tombs["conv-del"]; !ok {
		t.Fatalf("显式删除应留下墓碑，实际 %v", tombs)
	}

	// 另一台设备拿旧副本整表写：不得复活。
	whole := `[{"id":"conv-del","title":"旧副本","updatedAt":"2026-01-01T00:00:00.000Z","messages":[]}]`
	if _, err := reopened.MergeAndSave(map[string]*string{ConversationKey: &whole}); err != nil {
		t.Fatal(err)
	}
	after, err := reopened.Load()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(after[ConversationKey], "conv-del") {
		t.Fatalf("已删会话被旧副本整表写复活了：%s", after[ConversationKey])
	}
}

// 墓碑 TTL：过期墓碑被清掉，不再永久挡住「从备份恢复一条很久以前删掉的会话」。
// 30 天与前端 CONV_TOMBSTONE_TTL_MS 同量级，够覆盖任何设备的离线期。
func TestTombstoneTTLPrunesExpired(t *testing.T) {
	s := New(t.TempDir(), nil)
	fresh := time.Now().Add(-time.Hour).UnixMilli()
	stale := time.Now().Add(-40 * 24 * time.Hour).UnixMilli()
	both := fmt.Sprintf(`{"fresh": %d, "stale": %d}`, fresh, stale)
	if _, err := s.MergeAndSave(map[string]*string{ConvTombstoneKey: &both}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var tombs map[string]int64
	if err := json.Unmarshal([]byte(got[ConvTombstoneKey]), &tombs); err != nil {
		t.Fatalf("墓碑键应是 JSON 对象：%q", got[ConvTombstoneKey])
	}
	if _, ok := tombs["fresh"]; !ok {
		t.Errorf("30 天内的墓碑应保留：%v", tombs)
	}
	if _, ok := tombs["stale"]; ok {
		t.Errorf("超过 30 天的墓碑应清掉（否则永久挡住备份恢复）：%v", tombs)
	}
}

// 两台设备各记各的墓碑：整键覆盖会让一方的写入抹掉另一方刚记下的，
// 后果正是「删掉的对话又回来」。按 id 取并集。
func TestTombstoneKeyMergesAcrossDevices(t *testing.T) {
	s := New(t.TempDir(), nil)
	a := fmt.Sprintf(`{"conv-a": %d}`, time.Now().Add(-time.Hour).UnixMilli())
	b := fmt.Sprintf(`{"conv-b": %d}`, time.Now().Add(-2*time.Hour).UnixMilli())
	if _, err := s.MergeAndSave(map[string]*string{ConvTombstoneKey: &a}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeAndSave(map[string]*string{ConvTombstoneKey: &b}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	var tombs map[string]int64
	if err := json.Unmarshal([]byte(got[ConvTombstoneKey]), &tombs); err != nil {
		t.Fatal(err)
	}
	if _, ok := tombs["conv-a"]; !ok {
		t.Errorf("先记的墓碑不该被后一次整键覆盖抹掉：%v", tombs)
	}
	if _, ok := tombs["conv-b"]; !ok {
		t.Errorf("后记的墓碑应写入：%v", tombs)
	}
}

// 客户端时钟比服务端快时，会话的 updatedAt 落在「未来」。
// 墓碑若用服务端 time.Now() 记，就比被删条目旧 —— 挡不住另一台设备的旧副本（删掉的对话自己回来）。
// 用户是在看到那个状态之后才删的，所以墓碑取 max(now, 条目 updatedAt) 总是正确的。
func TestTombstoneSurvivesClockSkew(t *testing.T) {
	s := New(t.TempDir(), nil)
	future := time.Now().Add(10 * time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	conv := fmt.Sprintf(`{"id":"conv-skew","title":"x","updatedAt":%q,"messages":[]}`, future)
	if _, err := s.MergeConversations(ConversationChange{Upserts: []json.RawMessage{json.RawMessage(conv)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MergeConversations(ConversationChange{Deletes: []string{"conv-skew"}}); err != nil {
		t.Fatal(err)
	}
	// 另一台设备拿旧副本整表写：不能复活。
	whole := "[" + conv + "]"
	if _, err := s.MergeAndSave(map[string]*string{ConversationKey: &whole}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got[ConversationKey], "conv-skew") {
		t.Fatalf("时钟偏移下删除被旧副本复活了：%s", got[ConversationKey])
	}
}
