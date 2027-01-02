// Package store persists the request log. The Store interface is the seam
// where a SQLite implementation drops in (phase 3) without touching callers.
package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Record is one request log line. It never contains headers, keys or bodies.
type Record struct {
	TS              time.Time `json:"ts"`
	KeyID           string    `json:"client_key_id"`
	Combo           string    `json:"combo"`
	Target          string    `json:"target,omitempty"`
	Status          int       `json:"status"`
	LatencyMS       int64     `json:"latency_ms"`
	Stream          bool      `json:"stream"`
	StreamOutcome   string    `json:"stream_outcome,omitempty"`
	Bytes           int64     `json:"bytes"`
	TokensIn        int64     `json:"tokens_in"`
	TokensOut       int64     `json:"tokens_out"`
	CostUSD         float64   `json:"cost_usd"`
	NetworkPolicy   string    `json:"network_policy,omitempty"`
	PolicyDenied    bool      `json:"policy_denied,omitempty"`
	LedgerManaged   bool      `json:"ledger_managed,omitempty"`
	UsageConfidence string    `json:"usage_confidence,omitempty"`
	Err             string    `json:"err,omitempty"`
	// Trail is set when more than one target was considered, e.g.
	// ["groq/m: upstream 500", "deepseek/m: ok"].
	Trail []string `json:"trail,omitempty"`
	// BodyID links this record to a stored request body in the body log.
	// Empty when body logging is off for this request.
	BodyID string `json:"body_id,omitempty"`
}

type Store interface {
	LogRequest(Record) error
	Recent(n int) ([]Record, error)
	Since(t time.Time) ([]Record, error)
	Close() error
}

// JSONL is an append-only JSON-lines request log.
type JSONL struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

func OpenJSONL(dir string) (*JSONL, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "requests.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &JSONL{path: p, f: f}, nil
}

func (s *JSONL) LogRequest(r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.f.Write(append(b, '\n'))
	return err
}

func (s *JSONL) Since(t time.Time) ([]Record, error) {
	all, err := s.Recent(0)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, r := range all {
		if !r.TS.Before(t) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *JSONL) Recent(n int) ([]Record, error) { return s.recent(n, false) }

// StrictRecent is used for legacy budget migration; corrupt history must not
// silently disappear from the enforcement view.
func (s *JSONL) StrictRecent() ([]Record, error) { return s.recent(0, true) }
func (s *JSONL) recent(n int, strict bool) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var all []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			if strict && r.TS.IsZero() {
				return nil, fmt.Errorf("legacy request record missing timestamp")
			}
			all = append(all, r)
		} else if strict {
			return nil, fmt.Errorf("invalid legacy request record")
		}
	}
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all, sc.Err()
}

func (s *JSONL) Close() error { return s.f.Close() }
