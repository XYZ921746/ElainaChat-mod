package store

import (
	"encoding/json"
	"testing"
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
