package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
)

type EvaluationCase struct {
	Query    string   `json:"query"`
	Relevant []string `json:"relevant_document_ids"`
}
type EvaluationResult struct {
	Mode       string  `json:"mode"`
	Cases      int     `json:"cases"`
	K          int     `json:"k"`
	MeanRecall float64 `json:"mean_document_recall_at_k"`
	MRR        float64 `json:"mean_reciprocal_rank"`
	HitRate    float64 `json:"hit_rate_at_k"`
}

// ReadEvaluation reads an explicit local, bounded regular JSON fixture, not
// document paths from a remote source. Labels refer to existing document IDs.
func ReadEvaluation(ctx context.Context, path string) ([]EvaluationCase, error) {
	const max = 256 << 10
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > max {
		return nil, errors.New("evaluation fixture must be a regular non-symlink JSON file up to 256 KiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(before, st) {
		return nil, errors.New("evaluation fixture changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(contextReader{ctx, f}, max+1))
	if err != nil || len(raw) > max {
		return nil, errors.New("evaluation fixture too large or unreadable")
	}
	var cases []EvaluationCase
	if json.Unmarshal(raw, &cases) != nil || len(cases) < 1 || len(cases) > 50 {
		return nil, errors.New("evaluation requires 1–50 labeled queries")
	}
	return cases, nil
}

// EvaluateLexical evaluates ranked source chunks against explicit relevant
// document labels. It performs no provider calls and returns aggregate metrics.
func (s *Store) EvaluateLexical(ctx context.Context, cases []EvaluationCase, k int) (EvaluationResult, error) {
	out := EvaluationResult{Mode: "lexical", Cases: len(cases), K: k}
	if k < 1 || k > 20 || len(cases) < 1 || len(cases) > 50 {
		return out, errors.New("invalid evaluation case count or k")
	}
	ids, err := s.ids()
	if err != nil {
		return out, err
	}
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	for _, c := range cases {
		if !validText(c.Query) || len(c.Query) > 8192 || len(c.Relevant) < 1 || len(c.Relevant) > 100 {
			return out, errors.New("invalid evaluation case")
		}
		expected := map[string]bool{}
		for _, id := range c.Relevant {
			if !known[id] || expected[id] {
				return out, errors.New("unknown or duplicate evaluation document label")
			}
			expected[id] = true
		}
		got, err := s.LexicalSearch(ctx, c.Query, k)
		if err != nil {
			return out, err
		}
		found := map[string]bool{}
		first := 0
		for i, h := range got.Hits {
			if expected[h.DocumentID] {
				found[h.DocumentID] = true
				if first == 0 {
					first = i + 1
				}
			}
		}
		out.MeanRecall += float64(len(found)) / float64(len(expected))
		if first > 0 {
			out.HitRate++
			out.MRR += 1 / float64(first)
		}
	}
	n := float64(len(cases))
	out.MeanRecall /= n
	out.HitRate /= n
	out.MRR /= n
	return out, nil
}
