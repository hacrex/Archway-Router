// Package store provides the body log: opt-in storage of redacted request
// bodies, linked to request log records by BodyID. Off by default because
// bodies can contain secrets and message content.
package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// BodyRecord is one stored request body.
type BodyRecord struct {
	ID      string    `json:"id"`
	TS      time.Time `json:"ts"`
	KeyID   string    `json:"client_key_id"`
	Combo   string    `json:"combo"`
	Target  string    `json:"target,omitempty"`
	Body    []byte    `json:"body"` // redacted request body
	MaxSize int64     `json:"-"`    // max bytes that were allowed (not stored)
}

// BodyStore stores and retrieves request bodies.
type BodyStore struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// OpenBodyLog opens (creating if needed) the body log at dir/bodies.jsonl.
// Returns nil,nil when body logging is disabled (path == "").
func OpenBodyLog(dir string) (*BodyStore, error) {
	if dir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, "bodies.jsonl")
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &BodyStore{path: p, f: f}, nil
}

// Log stores a redacted body and returns its ID. No-op when the store is nil.
func (s *BodyStore) Log(keyID, combo, target string, body []byte, maxBytes int64) string {
	if s == nil {
		return ""
	}
	id := randID()
	rec := BodyRecord{ID: id, TS: time.Now().UTC(), KeyID: keyID, Combo: combo, Target: target, Body: body, MaxSize: maxBytes}
	b, err := json.Marshal(rec)
	if err != nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.f.Write(append(b, '\n')); err != nil {
		return ""
	}
	return id
}

// Get returns the stored body by ID, or (nil, false) when not found.
func (s *BodyStore) Get(id string) ([]byte, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.f.Sync(); err != nil {
		return nil, false
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var rec BodyRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec.ID == id {
			return rec.Body, true
		}
	}
	return nil, false
}

// Close closes the body log file.
func (s *BodyStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Close()
}

// Retain removes bodies older than maxDays. No-op when the store is nil.
func (s *BodyStore) Retain(maxDays int) error {
	if s == nil || maxDays <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.f.Sync(); err != nil {
		return err
	}
	f, err := os.Open(s.path)
	if err != nil {
		return err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -maxDays)
	var keep []BodyRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var rec BodyRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec.TS.After(cutoff) {
			keep = append(keep, rec)
		}
	}
	if err := sc.Err(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	// Rewrite the file with only the retained records.
	if err := s.f.Close(); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	tf, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		return err
	}
	for _, rec := range keep {
		b, err := json.Marshal(rec)
		if err != nil {
			tf.Close()
			os.Remove(tmp)
			s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			return err
		}
		if _, err := tf.Write(append(b, '\n')); err != nil {
			tf.Close()
			os.Remove(tmp)
			s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			return err
		}
	}
	if err := tf.Close(); err != nil {
		os.Remove(tmp)
		s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp)
		s.f, _ = os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		return err
	}
	f2, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	s.f = f2
	return nil
}

// RedactKeys replaces values whose keys look like secrets with [REDACTED].
// It recurses into objects and arrays. Exported so callers can redact before
// storing.
func RedactKeys(b []byte) []byte {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return marshalJSON(redactValue(v))
}

var secretKeyRe = regexp.MustCompile(`(?i)(api.?key|authorization|secret|token|password|passwd|cookie|credential|private.?key)`)

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if secretKeyRe.MatchString(k) {
				out[k] = "[REDACTED]"
			} else {
				out[k] = redactValue(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactValue(val)
		}
		return out
	default:
		return v
	}
}

func marshalJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// randID returns a random hex id.
func randID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString(b[:])
	}
	return hex.EncodeToString(b)
}
