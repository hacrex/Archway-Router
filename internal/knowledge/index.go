package knowledge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const MaxIndexedChunks = 512
const MaxSearchVectors = 4096
const chunkProfile = "unicode-1200-overlap-160-v1"

type IndexInfo struct {
	DocumentID  string            `json:"document_id"`
	Identity    EmbeddingIdentity `json:"identity"`
	Dimensions  int               `json:"dimensions"`
	ChunkCount  int               `json:"chunk_count"`
	DocumentSHA string            `json:"document_sha256"`
	Profile     string            `json:"chunk_profile"`
}
type vectorRecord struct {
	IndexInfo
	Vectors []byte `json:"vectors"`
}
type SearchHit struct {
	Chunk
	Score float64 `json:"score"`
}
type SearchResult struct {
	Identity         EmbeddingIdentity `json:"identity"`
	Mode             string            `json:"mode,omitempty"`
	ScannedDocuments int               `json:"scanned_documents,omitempty"`
	IndexedDocuments int               `json:"indexed_documents"`
	SkippedDocuments int               `json:"skipped_documents"`
	Hits             []SearchHit       `json:"hits"`
}

func validIdentity(i EmbeddingIdentity) bool {
	return (i.Provider == "ollama" || i.Provider == "openai") && i.Endpoint != "" && len(i.Endpoint) <= 2048 && i.Model != "" && len(i.Model) <= 200 && (i.Execution == "local" || i.Execution == "cloud")
}
func (s *Store) readIndex(d Document) (vectorRecord, error) {
	raw, err := s.read(d.ID + ".vec")
	if err != nil {
		return vectorRecord{}, err
	}
	var v vectorRecord
	if json.Unmarshal(raw, &v) != nil || !validIdentity(v.Identity) || v.DocumentID != d.ID || v.DocumentSHA != d.SHA256 || v.Profile != chunkProfile || v.ChunkCount != d.ChunkCount || v.ChunkCount < 1 || v.ChunkCount > MaxIndexedChunks || v.Dimensions < 1 || v.Dimensions > MaxEmbeddingDimensions || len(v.Vectors) != v.ChunkCount*v.Dimensions*4 {
		return vectorRecord{}, errors.New("invalid or stale knowledge index")
	}
	for at := 0; at < len(v.Vectors); {
		var norm float64
		for j := 0; j < v.Dimensions; j++ {
			x := float64(math.Float32frombits(binary.LittleEndian.Uint32(v.Vectors[at : at+4])))
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return vectorRecord{}, errors.New("invalid vector in index")
			}
			norm += x * x
			at += 4
		}
		if math.Abs(norm-1) > 0.001 {
			return vectorRecord{}, errors.New("invalid vector norm in index")
		}
	}
	return v, nil
}

// Index builds one complete document index. The old index survives any
// embedding/validation error; only a fully built encrypted record replaces it.
func (s *Store) Index(ctx context.Context, id string, e Embedder, rebuild bool) (IndexInfo, error) {
	d, err := s.Get(id)
	if err != nil {
		return IndexInfo{}, err
	}
	identity := e.Identity()
	if !validIdentity(identity) {
		return IndexInfo{}, errors.New("invalid embedding identity")
	}
	chunks := Chunks(d)
	if len(chunks) > MaxIndexedChunks {
		return IndexInfo{}, errors.New("document exceeds 512-chunk embedding limit")
	}
	for _, c := range chunks {
		if strings.TrimSpace(c.Text) == "" {
			return IndexInfo{}, errors.New("document contains whitespace-only chunk; trim excessive blank regions before ingestion")
		}
	}
	_, err = s.readIndex(d)
	if err == nil && !rebuild {
		return IndexInfo{}, errors.New("index already exists; specify -rebuild to replace it")
	}
	if err != nil && !os.IsNotExist(err) {
		return IndexInfo{}, err
	}
	v := vectorRecord{IndexInfo: IndexInfo{DocumentID: id, Identity: identity, ChunkCount: len(chunks), DocumentSHA: d.SHA256, Profile: chunkProfile}}
	for i := 0; i < len(chunks); i += EmbeddingBatch {
		if err := ctx.Err(); err != nil {
			return IndexInfo{}, err
		}
		end := min(i+EmbeddingBatch, len(chunks))
		inputs := make([]string, end-i)
		for j, c := range chunks[i:end] {
			inputs[j] = c.Text
		}
		// Whitespace-only chunks can occur in documents with large blank regions.
		// Fail rather than silently replace source content or omit citation ranges.
		vs, err := e.Embed(ctx, inputs)
		if err != nil {
			return IndexInfo{}, err
		}
		if len(vs) != len(inputs) {
			return IndexInfo{}, errors.New("embedding count mismatch")
		}
		vs, err = normalize(vs)
		if err != nil {
			return IndexInfo{}, err
		}
		for _, x := range vs {
			if v.Dimensions == 0 {
				v.Dimensions = len(x)
			}
			if len(x) != v.Dimensions {
				return IndexInfo{}, errors.New("embedding dimensions changed during indexing")
			}
			for _, f := range x {
				v.Vectors = binary.LittleEndian.AppendUint32(v.Vectors, math.Float32bits(f))
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return IndexInfo{}, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return IndexInfo{}, err
	}
	if err = s.writeRecord(id+".vec", raw, rebuild); err != nil {
		return IndexInfo{}, err
	}
	return v.IndexInfo, nil
}
func (s *Store) Indexes() ([]IndexInfo, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	out := []IndexInfo{}
	for _, id := range ids {
		d, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		v, err := s.readIndex(d)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v.IndexInfo)
	}
	return out, nil
}
func (s *Store) DeleteIndex(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	return s.removeIndex(id)
}
func (s *Store) removeIndex(id string) error {
	p := filepath.Join(s.dir, id+".vec")
	st, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("invalid vector record")
	}
	if err = os.Remove(p); err != nil {
		return err
	}
	return syncStoreDir(s.dir)
}

// Search is exact cosine ranking over matching, authenticated index records.
// It validates index identity and dimensions before sending the query.
func (s *Store) Search(ctx context.Context, e Embedder, query string, limit int) (SearchResult, error) {
	return s.search(ctx, e, query, limit, false)
}
func (s *Store) HybridSearch(ctx context.Context, e Embedder, query string, limit int) (SearchResult, error) {
	return s.search(ctx, e, query, limit, true)
}
func (s *Store) search(ctx context.Context, e Embedder, query string, limit int, hybrid bool) (SearchResult, error) {
	out := SearchResult{Identity: e.Identity(), Hits: []SearchHit{}}
	var lexical []SearchHit
	if hybrid {
		out.Mode = "hybrid_rrf"
	}
	rankingLimit := limit
	if hybrid {
		rankingLimit = 20
	}
	terms := queryTerms(query)
	if !validIdentity(out.Identity) || limit < 1 || limit > 20 || len(query) > 8192 || !validText(query) || strings.TrimSpace(query) == "" {
		return out, errors.New("invalid semantic search query or limit")
	}
	ids, err := s.ids()
	if err != nil {
		return out, err
	}
	records := []vectorRecord{}
	total, dim := 0, 0
	for _, id := range ids {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		d, err := s.Get(id)
		if err != nil {
			return out, err
		}
		v, err := s.readIndex(d)
		if os.IsNotExist(err) {
			out.SkippedDocuments++
			continue
		}
		if err != nil {
			return out, err
		}
		if v.Identity != out.Identity {
			out.SkippedDocuments++
			continue
		}
		if dim == 0 {
			dim = v.Dimensions
		}
		if dim != v.Dimensions {
			return out, errors.New("matching indexes have inconsistent dimensions; rebuild")
		}
		total += v.ChunkCount
		if total > MaxSearchVectors {
			return out, errors.New("search exceeds 4096-vector limit")
		}
		records = append(records, v)
	}
	if len(records) == 0 {
		return out, errors.New("no matching index for selected embedding provider/model")
	}
	out.IndexedDocuments = len(records)
	q, err := e.Embed(ctx, []string{query})
	if err != nil {
		return out, err
	}
	if len(q) != 1 {
		return out, errors.New("invalid query embedding count")
	}
	q, err = normalize(q)
	if err != nil {
		return out, err
	}
	if len(q[0]) != dim {
		return out, errors.New("query dimension differs from index; rebuild")
	}
	for _, v := range records {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		d, err := s.Get(v.DocumentID)
		if err != nil {
			return out, err
		}
		chunks := Chunks(d)
		for i, c := range chunks {
			var score float64
			for j, x := range q[0] {
				at := (i*dim + j) * 4
				score += float64(x) * float64(math.Float32frombits(binary.LittleEndian.Uint32(v.Vectors[at:at+4])))
			}
			score = math.Max(-1, math.Min(1, score))
			out.Hits = append(out.Hits, SearchHit{Chunk: c, Score: score})
			sort.Slice(out.Hits, func(i, j int) bool {
				if out.Hits[i].Score == out.Hits[j].Score {
					return out.Hits[i].ID < out.Hits[j].ID
				}
				return out.Hits[i].Score > out.Hits[j].Score
			})
			if len(out.Hits) > rankingLimit {
				out.Hits = out.Hits[:rankingLimit]
			}
			if hybrid {
				if lexicalScore := keywordScore(c.Text, terms); lexicalScore > 0 {
					lexical = topHits(lexical, SearchHit{Chunk: c, Score: lexicalScore}, 20)
				}
			}
		}
	}
	if hybrid {
		out.Hits = fuseRanks(out.Hits, lexical, limit)
	}
	return out, nil
}
