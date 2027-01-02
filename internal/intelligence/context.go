package intelligence

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/example/archway/internal/knowledge"
)

// ContextBundle contains only explicitly selected memory and local excerpts.
// Source metadata is kept locally; the model sees numbered text only.
type ContextBundle struct {
	Memory          []string
	MemoryLocalOnly bool
	Excerpts        []knowledge.SearchHit
}
type SourceRef struct {
	Number     int    `json:"number"`
	DocumentID string `json:"document_id"`
	ChunkID    string `json:"chunk_id"`
	Filename   string `json:"filename"`
	StartByte  int    `json:"start_byte"`
	EndByte    int    `json:"end_byte"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
}
type numberedExcerpt struct {
	Source int    `json:"source"`
	Text   string `json:"text"`
}

func LoadContext(ctx context.Context, s *knowledge.Store, query string, limit int, memory []string, memoryLocalOnly bool) (ContextBundle, error) {
	b := ContextBundle{Memory: append([]string(nil), memory...), MemoryLocalOnly: memoryLocalOnly}
	if s != nil {
		if limit < 1 || limit > 4 {
			return b, errors.New("context retrieval limit must be 1–4")
		}
		r, err := s.LexicalSearch(ctx, query, limit)
		if err != nil {
			return b, err
		}
		if len(r.Hits) == 0 {
			return b, errors.New("no matching knowledge context; no model requests made")
		}
		b.Excerpts = r.Hits
	}
	return b, b.validate()
}
func (b ContextBundle) validate() error {
	if len(b.Memory) > 8 || len(b.Excerpts) > 4 {
		return errors.New("context item limit exceeded")
	}
	if b.MemoryLocalOnly && len(b.Memory) == 0 {
		return errors.New("local memory policy requires explicit memory notes")
	}
	total := 0
	for _, m := range b.Memory {
		if len(m) > 512 || strings.TrimSpace(m) == "" || !utf8.ValidString(m) {
			return errors.New("invalid memory note")
		}
		total += len(m)
	}
	for _, h := range b.Excerpts {
		if strings.TrimSpace(h.Text) == "" || len(h.Text) > 4800 || !utf8.ValidString(h.Text) || h.StartByte < 0 || h.EndByte < h.StartByte || h.EndByte-h.StartByte != len(h.Text) || h.StartLine < 1 || h.EndLine < h.StartLine {
			return errors.New("invalid source excerpt")
		}
		total += len(h.Text)
	}
	if total > 16384 {
		return errors.New("context exceeds 16 KiB; reduce selected sources")
	}
	return nil
}
func (b ContextBundle) hasContext() bool { return len(b.Memory) > 0 || len(b.Excerpts) > 0 }
func (b ContextBundle) payload() ([]numberedExcerpt, []SourceRef) {
	excerpts := []numberedExcerpt{}
	refs := []SourceRef{}
	for i, h := range b.Excerpts {
		excerpts = append(excerpts, numberedExcerpt{i + 1, h.Text})
		refs = append(refs, SourceRef{i + 1, h.DocumentID, h.ID, h.Source, h.StartByte, h.EndByte, h.StartLine, h.EndLine})
	}
	return excerpts, refs
}
