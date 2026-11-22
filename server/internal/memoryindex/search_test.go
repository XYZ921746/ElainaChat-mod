package memoryindex

import (
	"encoding/base64"
	"errors"
	"math"
	"testing"
)

// quantized 按前端 memoryVectorQuantize 的落盘形状造向量：值 v 存为 v+128。
func quantized(values ...int) string {
	raw := make([]byte, len(values))
	for i, v := range values {
		raw[i] = byte(v + 128)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func seedBucket(t *testing.T, s *Store, fingerprint string, dims int, items []Vector) {
	t.Helper()
	if _, err := s.Upsert(Batch{Fingerprint: fingerprint, Dims: dims, Items: items}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
}

func TestSearchCosineOrderAndTopK(t *testing.T) {
	s, _ := newTestStore(t)
	seedBucket(t, s, "fp", 2, []Vector{
		{ID: "a", Hash: "h", Vec: quantized(127, 0)},
		{ID: "b", Hash: "h", Vec: quantized(0, 127)},
		{ID: "c", Hash: "h", Vec: quantized(-127, 0)},
	})
	query, err := base64.StdEncoding.DecodeString(quantized(127, 0))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	hits, err := s.Search("fp", query, 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("topK 截断失败：%d 条", len(hits))
	}
	if hits[0].ID != "a" || math.Abs(hits[0].Score-1) > 1e-9 {
		t.Fatalf("首条应为 a 且分数 1，得到 %s %v", hits[0].ID, hits[0].Score)
	}
	if hits[1].ID != "b" || math.Abs(hits[1].Score) > 1e-9 {
		t.Fatalf("次条应为 b 且分数 0，得到 %s %v", hits[1].ID, hits[1].Score)
	}
}

func TestSearchMatchesReferenceCosine(t *testing.T) {
	s, _ := newTestStore(t)
	vectors := map[string][]int{
		"x": {10, -20, 30, 40},
		"y": {-5, 5, 100, 0},
		"z": {0, 0, 0, 0},
	}
	items := make([]Vector, 0, len(vectors))
	for id, values := range vectors {
		items = append(items, Vector{ID: id, Hash: "h", Vec: quantized(values...)})
	}
	seedBucket(t, s, "fp", 4, items)
	queryValues := []int{70, -10, -3, 5}
	query, _ := base64.StdEncoding.DecodeString(quantized(queryValues...))
	hits, err := s.Search("fp", query, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != len(vectors) {
		t.Fatalf("命中数 %d，期望 %d", len(hits), len(vectors))
	}
	scores := map[string]float64{}
	for _, hit := range hits {
		scores[hit.ID] = hit.Score
	}
	for id, values := range vectors {
		want := referenceCosine(queryValues, values)
		if math.Abs(scores[id]-want) > 1e-9 {
			t.Fatalf("%s 分数 %v，参考实现 %v", id, scores[id], want)
		}
	}
	if scores["z"] != 0 {
		t.Fatalf("零范数应得 0 分，得到 %v", scores["z"])
	}
}

func referenceCosine(a, b []int) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		av, bv := float64(a[i]), float64(b[i])
		dot += av * bv
		na += av * av
		nb += bv * bv
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func TestSearchEmptyAndUnreadyBucket(t *testing.T) {
	s, _ := newTestStore(t)
	query, _ := base64.StdEncoding.DecodeString(quantized(1, 0))
	hits, err := s.Search("missing", query, 5)
	if err != nil || len(hits) != 0 {
		t.Fatalf("未知指纹应返回空：%v %v", hits, err)
	}
	// begin 之后未 commit 的桶是半成品，读出为空（与 Load 同语义）。
	if _, err := s.Begin("fp", 2); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	hits, err = s.Search("fp", query, 5)
	if err != nil || len(hits) != 0 {
		t.Fatalf("未 commit 的桶应返回空：%v %v", hits, err)
	}
}

func TestSearchDimsMismatch(t *testing.T) {
	s, _ := newTestStore(t)
	seedBucket(t, s, "fp", 4, []Vector{{ID: "a", Hash: "h", Vec: quantized(1, 0, 0, 0)}})
	query, _ := base64.StdEncoding.DecodeString(quantized(1, 0))
	if _, err := s.Search("fp", query, 5); !errors.Is(err, ErrBadDims) {
		t.Fatalf("维度不一致应返回 ErrBadDims，得到 %v", err)
	}
}

func TestSearchClampsTopK(t *testing.T) {
	s, _ := newTestStore(t)
	items := []Vector{
		{ID: "a", Hash: "h", Vec: quantized(1, 0)},
		{ID: "b", Hash: "h", Vec: quantized(0, 1)},
	}
	seedBucket(t, s, "fp", 2, items)
	query, _ := base64.StdEncoding.DecodeString(quantized(1, 0))
	hits, err := s.Search("fp", query, 0)
	if err != nil || len(hits) != 1 {
		t.Fatalf("topK<=0 应收敛为 1：%v %v", hits, err)
	}
	hits, err = s.Search("fp", query, 9999)
	if err != nil || len(hits) != 2 {
		t.Fatalf("topK 超上限应截到实际条数：%v %v", hits, err)
	}
}
