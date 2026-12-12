package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBodyStoreLogAndGet(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenBodyLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := s.Log("key1", "hermes", "p/m", []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`), 1<<20)
	if id == "" {
		t.Fatal("expected a body id")
	}
	body, ok := s.Get(id)
	if !ok {
		t.Fatal("body not found")
	}
	if !strings.Contains(string(body), `"messages"`) {
		t.Fatalf("body missing messages: %s", body)
	}
	if !strings.Contains(string(body), `"role":"user"`) {
		t.Fatalf("body missing content: %s", body)
	}
	// unknown id
	if _, ok := s.Get("nope"); ok {
		t.Fatal("unknown id should not be found")
	}
}

func TestBodyStoreRedactKeys(t *testing.T) {
	body := []byte(`{"model":"m","api_key":"sk-secret","messages":[{"role":"user","content":"hi"}],"authorization":"Bearer xyz"}`)
	redacted := RedactKeys(body)
	if strings.Contains(string(redacted), "sk-secret") || strings.Contains(string(redacted), "Bearer xyz") {
		t.Fatalf("secrets not redacted: %s", redacted)
	}
	if !strings.Contains(string(redacted), "[REDACTED]") {
		t.Fatalf("expected [REDACTED]: %s", redacted)
	}
	if !strings.Contains(string(redacted), `"content":"hi"`) {
		t.Fatalf("non-secret content should be kept: %s", redacted)
	}
}

func TestBodyStoreRetain(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenBodyLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := time.Now().AddDate(0, 0, -10)
	s.mu.Lock()
	rec := BodyRecord{ID: "old1", TS: old, KeyID: "k", Combo: "c", Body: []byte("old")}
	b, _ := json.Marshal(rec)
	s.f.Write(append(b, '\n'))
	s.mu.Unlock()
	id := s.Log("k", "c", "", []byte("new"), 1<<20)
	if err := s.Retain(7); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get(id); !ok {
		t.Fatal("recent body should be retained")
	}
	if _, ok := s.Get("old1"); ok {
		t.Fatal("old body should be removed")
	}
}
