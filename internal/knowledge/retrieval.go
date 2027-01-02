package knowledge

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode"
)

// Unicode word matching is deliberately deterministic and local. It is not a
// stemmer, semantic model, or language-specific tokenizer.
func words(s string) []string {
	// Marks retain combining characters used by Indic writing systems.
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
}
func queryTerms(q string) map[string]bool {
	terms := map[string]bool{}
	for _, w := range words(q) {
		if len(terms) >= 64 {
			break
		}
		if w != "" {
			terms[w] = true
		}
	}
	return terms
}
func keywordScore(text string, terms map[string]bool) float64 {
	if len(terms) == 0 {
		return 0
	}
	found := map[string]bool{}
	for _, w := range words(text) {
		if terms[w] {
			found[w] = true
		}
	}
	return float64(len(found)) / float64(len(terms))
}
func topHits(h []SearchHit, x SearchHit, limit int) []SearchHit {
	h = append(h, x)
	sort.Slice(h, func(i, j int) bool {
		if h[i].Score == h[j].Score {
			return h[i].ID < h[j].ID
		}
		return h[i].Score > h[j].Score
	})
	if len(h) > limit {
		return h[:limit]
	}
	return h
}
func fuseRanks(semantic, lexical []SearchHit, limit int) []SearchHit {
	byID := map[string]SearchHit{}
	for _, list := range [][]SearchHit{semantic, lexical} {
		for i, h := range list {
			existing, ok := byID[h.ID]
			if !ok {
				existing = h
				existing.Score = 0
			}
			existing.Score += 1 / float64(60+i+1)
			byID[h.ID] = existing
		}
	}
	out := []SearchHit{}
	for _, h := range byID {
		out = topHits(out, h, limit)
	}
	return out
}

// LexicalSearch works without an embedding server and includes unindexed
// documents; its separate bound prevents unbounded text scans.
func (s *Store) LexicalSearch(ctx context.Context, query string, limit int) (SearchResult, error) {
	out := SearchResult{Mode: "lexical", Hits: []SearchHit{}}
	if limit < 1 || limit > 20 || len(query) > 8192 || !validText(query) {
		return out, errors.New("invalid lexical query or limit")
	}
	terms := queryTerms(query)
	if len(terms) == 0 {
		return out, nil
	}
	ids, err := s.ids()
	if err != nil {
		return out, err
	}
	count := 0
	for _, id := range ids {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		d, err := s.Get(id)
		if err != nil {
			return out, err
		}
		out.ScannedDocuments++
		for _, c := range Chunks(d) {
			count++
			if count > MaxSearchVectors {
				return out, errors.New("lexical search exceeds 4096-chunk limit")
			}
			if score := keywordScore(c.Text, terms); score > 0 {
				out.Hits = topHits(out.Hits, SearchHit{Chunk: c, Score: score}, limit)
			}
		}
	}
	return out, nil
}
