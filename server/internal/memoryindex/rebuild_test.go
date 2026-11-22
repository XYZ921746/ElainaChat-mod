package memoryindex

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeEmbed 按文本长度生成确定性向量，便于断言「谁被嵌入了几次」。
func fakeEmbed(calls *int, dims int) EmbedFunc {
	return func(ctx context.Context, texts []string) ([][]float64, int, error) {
		*calls++
		vectors := make([][]float64, len(texts))
		for i, text := range texts {
			vec := make([]float64, dims)
			for j := 0; j < dims; j++ {
				vec[j] = float64(len(text)+j) / 10
			}
			vectors[i] = vec
		}
		return vectors, dims, nil
	}
}

func TestBuildCorpusShapes(t *testing.T) {
	core := Core{
		Diary: []DiaryEntry{{
			ConversationID: "c1", Date: "2026-11-20", Content: "今天去了面包店",
			Essences: []string{"面包"}, ConversationTitle: "旅行",
		}},
		Promise: []string{"我会回来"},
		Plan:    []PlanEntry{{Date: "明天", Content: "去看海"}},
	}
	conversations := []Conversation{{
		ID: "c1", Title: "旅行",
		Messages: []ConversationMessage{
			{ID: "m1", Role: "user", Text: "  你好  世界 ", Timestamp: "2026-11-20 10:00:00"},
			{ID: "m2", Role: "ai", Text: "回应", Timestamp: "2026-11-20 10:01:00"},
			{ID: "m3", Role: "user", Text: "", Timestamp: "2026-11-20 10:02:00"},
			{ID: "m4", Role: "system", Text: "不该进索引", Timestamp: "2026-11-20 10:03:00"},
			{ID: "m5", Role: "user", Text: "隐藏的", Timestamp: "2026-11-20 10:04:00", Hidden: true},
		},
	}}
	items := BuildCorpus(core, conversations, "伊蕾娜")

	byID := map[string]CorpusItem{}
	for _, item := range items {
		byID[item.ID] = item
	}
	diary, ok := byID["diary:c1|2026-11-20"]
	if !ok {
		t.Fatalf("日记 id 不对：%v", keysOf(byID))
	}
	if diary.Kind != "diary" || diary.Content != "今天去了面包店" || diary.Title != "旅行" {
		t.Fatalf("日记字段不对：%+v", diary)
	}
	if !strings.Contains(diary.Text, "面包") {
		t.Fatalf("日记文本应含 essences：%q", diary.Text)
	}
	if _, ok := byID["promise:"+contentHash("我会回来")]; !ok {
		t.Fatalf("promise id 应是 kind:fnv：%v", keysOf(byID))
	}
	plan := byID["plan:"+contentHash("明天 · 去看海")]
	if plan.Kind != "plan" || plan.Date != "明天" {
		t.Fatalf("plan 字段不对：%+v", plan)
	}

	// 消息：空白折叠、角色过滤、隐藏跳过、id 用消息自带 id。
	if _, ok := byID["msg:c1:m1"]; !ok {
		t.Fatalf("消息 id 不对：%v", keysOf(byID))
	}
	msg := byID["msg:c1:m1"]
	if msg.Text != "[旅行] 用户：你好 世界" {
		t.Fatalf("消息文本不对：%q", msg.Text)
	}
	ai := byID["msg:c1:m2"]
	if !strings.Contains(ai.Text, "伊蕾娜：") {
		t.Fatalf("AI 说话人不对：%q", ai.Text)
	}
	for id := range byID {
		if id == "msg:c1:m3" || id == "msg:c1:m4" || id == "msg:c1:m5" {
			t.Fatalf("空文本/非对话角色/隐藏消息不该进索引：%s", id)
		}
	}
}

func TestBuildCorpusOrdersMessagesNewestFirst(t *testing.T) {
	conversations := []Conversation{{
		ID: "c1",
		Messages: []ConversationMessage{
			{ID: "old", Role: "user", Text: "早", Timestamp: "2026-11-01 10:00:00"},
			{ID: "new", Role: "user", Text: "晚", Timestamp: "2026-11-20 10:00:00"},
			{ID: "mid", Role: "user", Text: "中", Timestamp: "2026-11-10 10:00:00"},
		},
	}}
	items := BuildCorpus(Core{}, conversations, "伊蕾娜")
	// 记忆条目在前（这里没有），消息按时间从新到旧。
	want := []string{"msg:c1:new", "msg:c1:mid", "msg:c1:old"}
	if len(items) != 3 {
		t.Fatalf("条数不对：%d", len(items))
	}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("第 %d 条应是 %s，实际 %s", i, id, items[i].ID)
		}
	}
}

func TestQuantizeInt8(t *testing.T) {
	// 单位向量量化后应可逆出相同方向：正的仍为正，且范数归一。
	bytes := QuantizeInt8([]float64{3, 4})
	if len(bytes) != 2 {
		t.Fatalf("长度不对：%d", len(bytes))
	}
	if bytes[0] <= 128 || bytes[1] <= 128 {
		t.Fatalf("正分量应大于 128：%v", bytes)
	}
	// 零向量：全部落在 128（0 分），不 panic。
	zero := QuantizeInt8([]float64{0, 0})
	for _, b := range zero {
		if b != 128 {
			t.Fatalf("零向量应量化为 128：%v", zero)
		}
	}
}

func TestRebuildFullThenIncremental(t *testing.T) {
	s, _ := newTestStore(t)
	calls := 0
	corpus := []CorpusItem{
		{ID: "a", Kind: "promise", Text: "甲"},
		{ID: "b", Kind: "promise", Text: "乙"},
	}
	first, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: corpus, Embed: fakeEmbed(&calls, 4),
	})
	if err != nil {
		t.Fatalf("首次重建失败：%v", err)
	}
	if first.Embedded != 2 || first.Dims != 4 || !first.Ready || calls != 1 {
		t.Fatalf("首次重建结果不对：%+v（calls=%d）", first, calls)
	}

	// 桶已 ready 且语料没变：不付嵌入费。
	again, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: corpus, Embed: fakeEmbed(&calls, 4),
	})
	if err != nil {
		t.Fatalf("二次重建失败：%v", err)
	}
	if !again.Reused || again.Embedded != 0 || calls != 1 {
		t.Fatalf("无变化时应复用：%+v（calls=%d）", again, calls)
	}

	// 改一条、删一条：只嵌入变化的那条。
	changed := []CorpusItem{
		{ID: "a", Kind: "promise", Text: "甲（改）"},
		{ID: "c", Kind: "promise", Text: "丙"},
	}
	third, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: changed, Embed: fakeEmbed(&calls, 4),
	})
	if err != nil {
		t.Fatalf("增量重建失败：%v", err)
	}
	if third.Embedded != 2 || third.Deleted != 1 || calls != 2 {
		t.Fatalf("增量结果不对：%+v（calls=%d）", third, calls)
	}
	// 旧 id b 应被删掉。
	index, err := s.Load("fp")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := index.Items["b"]; exists {
		t.Fatal("消失的条目应被删除")
	}
	if _, exists := index.Items["c"]; !exists {
		t.Fatal("新增的条目应写入")
	}
}

func TestRebuildEmptyCorpusClearsBucket(t *testing.T) {
	s, _ := newTestStore(t)
	calls := 0
	if _, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: []CorpusItem{{ID: "a", Kind: "promise", Text: "甲"}},
		Embed: fakeEmbed(&calls, 4),
	}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: nil, Embed: fakeEmbed(&calls, 4),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 1 || !result.Ready {
		t.Fatalf("空语料应清空桶：%+v", result)
	}
	index, _ := s.Load("fp")
	if len(index.Items) != 0 {
		t.Fatalf("桶应已清空：%v", index.Items)
	}
}

func TestRebuildNewFingerprintBuildsFreshBucket(t *testing.T) {
	// 换嵌入模型时指纹会变（指纹含模型名与格式版本），所以是「新桶从零建」，
	// 旧桶留在库里但不再被查询使用（Reset 由换模型的那条路径负责）。
	s, _ := newTestStore(t)
	calls := 0
	if _, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp-old", Corpus: []CorpusItem{{ID: "a", Kind: "promise", Text: "甲"}},
		Embed: fakeEmbed(&calls, 4),
	}); err != nil {
		t.Fatal(err)
	}
	result, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp-new", Corpus: []CorpusItem{{ID: "a", Kind: "promise", Text: "甲"}},
		Embed: fakeEmbed(&calls, 8),
	})
	if err != nil {
		t.Fatalf("新指纹应能独立建桶：%v", err)
	}
	if result.Dims != 8 || result.Embedded != 1 {
		t.Fatalf("新桶维度/条数不对：%+v", result)
	}
	index, _ := s.Load("fp-new")
	if index.Dims != 8 || len(index.Items) != 1 {
		t.Fatalf("新桶内容不对：%+v", index)
	}
}

func TestRebuildEmbedErrorPropagates(t *testing.T) {
	s, _ := newTestStore(t)
	calls := 0
	boom := func(ctx context.Context, texts []string) ([][]float64, int, error) {
		return nil, 0, errors.New("上游 429")
	}
	_, err := s.Rebuild(context.Background(), RebuildRequest{
		Fingerprint: "fp", Corpus: []CorpusItem{{ID: "a", Kind: "promise", Text: "甲"}}, Embed: boom,
	})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("嵌入失败应上抛：%v", err)
	}
	_ = calls
	// 失败后桶不该 ready（半成品不能被当成完整索引）。
	status, _ := s.Status("fp")
	if status.Ready && status.Count > 0 {
		t.Fatalf("失败的重建不该留下 ready 的桶：%+v", status)
	}
}

func keysOf(m map[string]CorpusItem) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
