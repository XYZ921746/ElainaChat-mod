package memoryindex

import (
	"database/sql"
	"math"
	"sort"
	"strings"
)

// VectorHit 是一次向量召回的命中。Score 与前端 int8 余弦同量纲（[-1, 1]）。
type VectorHit struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

const maxSearchTopK = 256

// Search 在指定指纹的桶内算 int8 余弦并取前 topK 条。
// 公式必须与前端 memoryVectorCosineInt8 保持一致：向量按 x/‖x‖*127 量化后存为 b+128，
// 算分时先减 128 还原；零范数按 0 分处理。排序用稳定排序，与浏览器 Array.sort 一致，
// 同分时保持按 id 读取的顺序，召回结果在迁移前后可比。
func (s *Store) Search(fingerprint string, query []byte, topK int) ([]VectorHit, error) {
	if !s.available() {
		return nil, sql.ErrConnDone
	}
	fp := strings.TrimSpace(fingerprint)
	if err := validateFingerprint(fp); err != nil {
		return nil, err
	}
	if len(query) == 0 || len(query) > maxDims {
		return nil, ErrBadDims
	}
	if topK <= 0 {
		topK = 1
	}
	if topK > maxSearchTopK {
		topK = maxSearchTopK
	}
	bucket, ok, err := readBucket(s.dbHandle(), fp)
	if err != nil {
		return nil, err
	}
	// 没建过桶就没有可召回的向量；ready=0 是构建中的半成品，与 Load 一样按空桶回答，
	// 不让页面把半截索引当成完整召回。
	if !ok || !bucket.Ready {
		return []VectorHit{}, nil
	}
	if bucket.Dims != len(query) {
		return nil, ErrBadDims
	}
	rows, err := s.dbHandle().Query(`SELECT id, vec FROM vectors WHERE fingerprint = ? ORDER BY id`, fp)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := make([]VectorHit, 0, 256)
	for rows.Next() {
		var id string
		var vec []byte
		if err := rows.Scan(&id, &vec); err != nil {
			return nil, err
		}
		// 同桶混入不同长度的行只可能是外部写入或中途换模型；跳过而不是算错分。
		if len(vec) != bucket.Dims {
			continue
		}
		hits = append(hits, VectorHit{ID: id, Score: cosineInt8(query, vec)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > topK {
		hits = hits[:topK]
	}
	return hits, nil
}

func cosineInt8(a, b []byte) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		av := float64(int(a[i]) - 128)
		bv := float64(int(b[i]) - 128)
		dot += av * bv
		na += av * av
		nb += bv * bv
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
