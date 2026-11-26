package memoryindex

// 索引重建编排（M6 主体）：读旧桶 → 与语料 diff → 分批嵌入 → 写回桶 → commit。
// 页面只发「重建」，服务端完成其余全部工作；嵌入由调用方注入（relay 的内部出口），
// memoryindex 包不依赖 relay，便于单测。

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// EmbedFunc 是一次嵌入调用：输入若干文本，返回等长的向量与维度。
type EmbedFunc func(ctx context.Context, texts []string) (vectors [][]float64, dims int, err error)

// RebuildRequest 是一次重建所需的全部输入。
type RebuildRequest struct {
	Fingerprint string
	Corpus      []CorpusItem
	Embed       EmbedFunc
	// BatchSize 为 0 时用默认值（与前端 MEMORY_VECTOR_BATCH 同值）。
	BatchSize int
}

// RebuildResult 是一次重建的结果。
type RebuildResult struct {
	Fingerprint string `json:"fingerprint"`
	Dims        int    `json:"dims"`
	// Total 是语料条数；Embedded 是本次真正付了嵌入费的条数（增量）。
	Total    int `json:"total"`
	Embedded int `json:"embedded"`
	Deleted  int `json:"deleted"`
	// Trimmed 是因体积/成本上限被丢弃的条数。
	Trimmed int  `json:"trimmed"`
	Ready   bool `json:"ready"`
	// Reused 表示本轮没有任何变化（直接 commit 或桶本来就 ready）。
	Reused bool `json:"reused"`
}

// Rebuild 重建指定指纹的向量桶。
//
// 语义与前端 ensureMemoryVectorIndex 对齐：
//   - 桶不存在或不 ready：走 begin → 全量 upsert → commit；
//   - 桶已 ready：只嵌入新增/变更条目，删除消失的条目，然后 commit（桶本来就 ready，commit 幂等）；
//   - 维度与桶不一致：整桶重建（旧向量算不出有意义的分）。
func (s *Store) Rebuild(ctx context.Context, req RebuildRequest) (RebuildResult, error) {
	result := RebuildResult{Fingerprint: strings.TrimSpace(req.Fingerprint), Total: len(req.Corpus)}
	if err := validateFingerprint(result.Fingerprint); err != nil {
		return result, err
	}
	if len(req.Corpus) == 0 {
		// 空语料：清空该桶（否则旧向量会永远留在召回里）。
		deleted, err := s.Reset(result.Fingerprint)
		result.Deleted = deleted
		result.Ready = true
		return result, err
	}
	batchSize := req.BatchSize
	if batchSize <= 0 {
		batchSize = embedBatchSize
	}

	bucket, hasBucket, err := readBucket(s.dbHandle(), result.Fingerprint)
	if err != nil {
		return result, err
	}
	existing := map[string]string{} // id → hash
	// ready 桶的增量写入要带桶自己的 buildId：Upsert 会校验「桶有 buildId 时必须一致」，
	// 不带就会被判为旧 build（409）。这里记下来复用。
	readyBuildID := ""
	if hasBucket && bucket.Ready {
		index, err := s.Load(result.Fingerprint)
		if err != nil {
			return result, err
		}
		result.Dims = index.Dims
		readyBuildID = bucket.BuildID
		for id, item := range index.Items {
			existing[id] = item.H
		}
	}

	// 语料去重（同 id 以先出现的为准，与前端 Map.set 同语义）。
	seen := map[string]bool{}
	corpus := make([]CorpusItem, 0, len(req.Corpus))
	for _, item := range req.Corpus {
		if item.ID == "" || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		corpus = append(corpus, item)
	}
	if len(corpus) > corpusMaxItems {
		result.Trimmed = len(corpus) - corpusMaxItems
		corpus = corpus[:corpusMaxItems]
	}

	// diff：hash 变了或没有向量 → 待嵌入；语料里没有的 → 待删除。
	pending := make([]CorpusItem, 0, len(corpus))
	hashes := make(map[string]string, len(corpus))
	for _, item := range corpus {
		hash := contentHash(item.Text)
		hashes[item.ID] = hash
		if existing[item.ID] != hash {
			pending = append(pending, item)
		}
	}
	toDelete := make([]string, 0, len(existing))
	for id := range existing {
		if _, keep := hashes[id]; !keep {
			toDelete = append(toDelete, id)
		}
	}
	sort.Strings(toDelete)

	// 桶已 ready 且没有任何变化：无需重建。此时不探测维度 —— 探测本身就是一次嵌入调用，
	// 「文本没变但换了模型」由指纹变化覆盖（指纹带模型名与格式版本，换模型必然换桶）。
	if len(pending) == 0 && len(toDelete) == 0 && result.Dims > 0 {
		result.Reused = true
		result.Ready = true
		result.Embedded = 0
		return result, nil
	}

	// 只有「桶不存在 / 不 ready」才需要 begin，而且必须等到第一批嵌入拿到维度之后：
	// begin 要求声明桶维度，维度未知时调用会被拒（ErrBadDims）。
	needsBuild := !hasBucket || !bucket.Ready
	buildID := readyBuildID

	written := 0
	for offset := 0; offset < len(pending); offset += batchSize {
		end := offset + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[offset:end]
		texts := make([]string, len(batch))
		for i, item := range batch {
			texts[i] = item.Text
		}
		vectors, dims, err := req.Embed(ctx, texts)
		if err != nil {
			return result, fmt.Errorf("嵌入失败（第 %d 批）：%w", offset/batchSize+1, err)
		}
		if len(vectors) != len(batch) {
			return result, fmt.Errorf("嵌入返回 %d 条，输入 %d 条", len(vectors), len(batch))
		}
		if dims <= 0 {
			return result, fmt.Errorf("嵌入返回了空维度")
		}
		if result.Dims > 0 && result.Dims != dims {
			// 换了嵌入模型：旧向量与新向量不同维度，必须整桶重建（旧桶作废）。
			if err := s.rebuildFromScratch(ctx, result.Fingerprint, corpus, hashes, req.Embed, batchSize); err != nil {
				return result, err
			}
			index, loadErr := s.Load(result.Fingerprint)
			if loadErr != nil {
				return result, loadErr
			}
			result.Dims = index.Dims
			result.Embedded = len(corpus)
			result.Deleted = len(existing)
			result.Ready = true
			return result, nil
		}
		result.Dims = dims
		// 维度要到第一批才拿到：这时才可能 begin（begin 必须声明桶维度）。
		if needsBuild && buildID == "" {
			buildID, err = s.Begin(result.Fingerprint, dims)
			if err != nil {
				return result, err
			}
		}
		items := make([]Vector, 0, len(batch))
		for i, item := range batch {
			if len(vectors[i]) != dims {
				return result, fmt.Errorf("第 %d 条向量维度 %d，与 %d 不一致", i+1, len(vectors[i]), dims)
			}
			items = append(items, Vector{
				ID: item.ID, Hash: hashes[item.ID], Vec: QuantizeBase64(vectors[i]),
			})
		}
		n, err := s.Upsert(Batch{
			Fingerprint: result.Fingerprint, Dims: dims, BuildID: buildID, Items: items,
		})
		if err != nil {
			return result, err
		}
		written += n
	}
	result.Embedded = written

	if len(toDelete) > 0 {
		for offset := 0; offset < len(toDelete); offset += maxBatchItems {
			end := offset + maxBatchItems
			if end > len(toDelete) {
				end = len(toDelete)
			}
			deleted, err := s.Delete(result.Fingerprint, toDelete[offset:end])
			if err != nil {
				return result, err
			}
			result.Deleted += deleted
		}
	}

	if buildID != "" {
		if err := s.Commit(result.Fingerprint, buildID); err != nil {
			return result, err
		}
	}
	result.Ready = true
	return result, nil
}

// rebuildFromScratch 在维度变化时整桶重建：begin 清空旧行 → 全量嵌入写入 → commit。
func (s *Store) rebuildFromScratch(ctx context.Context, fingerprint string, corpus []CorpusItem, hashes map[string]string, embed EmbedFunc, batchSize int) error {
	var buildID string
	written := 0
	for offset := 0; offset < len(corpus); offset += batchSize {
		end := offset + batchSize
		if end > len(corpus) {
			end = len(corpus)
		}
		batch := corpus[offset:end]
		texts := make([]string, len(batch))
		for i, item := range batch {
			texts[i] = item.Text
		}
		vectors, dims, err := embed(ctx, texts)
		if err != nil {
			return fmt.Errorf("整桶重建嵌入失败：%w", err)
		}
		if len(vectors) != len(batch) || dims <= 0 {
			return fmt.Errorf("整桶重建的嵌入结果不合法")
		}
		if buildID == "" {
			if buildID, err = s.Begin(fingerprint, dims); err != nil {
				return err
			}
		}
		items := make([]Vector, 0, len(batch))
		for i, item := range batch {
			items = append(items, Vector{ID: item.ID, Hash: hashes[item.ID], Vec: QuantizeBase64(vectors[i])})
		}
		n, err := s.Upsert(Batch{Fingerprint: fingerprint, Dims: dims, BuildID: buildID, Items: items})
		if err != nil {
			return err
		}
		written += n
	}
	_ = written
	if buildID == "" {
		return nil
	}
	return s.Commit(fingerprint, buildID)
}
