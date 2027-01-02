package knowledge

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeEmbedder struct {
	i     EmbeddingIdentity
	calls int
	fail  bool
	dim   int
}

func (e *fakeEmbedder) Identity() EmbeddingIdentity { return e.i }
func (e *fakeEmbedder) Embed(ctx context.Context, s []string) ([][]float32, error) {
	e.calls++
	if e.fail {
		return nil, errors.New("fixture failure")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := [][]float32{}
	for _, v := range s {
		if e.dim == 3 {
			out = append(out, []float32{1, 0, 0})
		} else if strings.Contains(v, "apple") {
			out = append(out, []float32{1, 0})
		} else {
			out = append(out, []float32{0, 1})
		}
	}
	return out, nil
}
func TestIndexAndSearch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	key, _ := NewKey()
	s, err := Open(dir, key, true)
	if err != nil {
		t.Fatal(err)
	}
	add := func(text string) Metadata {
		m, err := s.Add(Document{Metadata: Metadata{Name: "fixture.txt", Format: "text"}, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a := add("apple confidential fruit")
	b := add("banana confidential fruit")
	_ = add("unindexed")
	e := &fakeEmbedder{i: EmbeddingIdentity{"ollama", "http://127.0.0.1:11434", "fixture", "local"}}
	for _, m := range []Metadata{a, b} {
		info, err := s.Index(context.Background(), m.ID, e, false)
		if err != nil || info.Dimensions != 2 || info.ChunkCount != 1 {
			t.Fatal(info, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, a.ID+".vec"))
	if err != nil || bytes.Contains(raw, []byte("fixture")) || bytes.Contains(raw, []byte(a.SHA256)) {
		t.Fatal("unencrypted index", err)
	}
	if _, err = s.Index(context.Background(), a.ID, e, false); err == nil {
		t.Fatal("overwrote index without rebuild")
	}
	e.fail = true
	if _, err = s.Index(context.Background(), a.ID, e, true); err == nil {
		t.Fatal("failed rebuild succeeded")
	}
	after, _ := os.ReadFile(filepath.Join(dir, a.ID+".vec"))
	if !bytes.Equal(raw, after) {
		t.Fatal("failed rebuild altered index")
	}
	e.fail = false
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	result, err := s.Search(context.Background(), e, "apple", 2)
	if err != nil || len(result.Hits) != 2 || result.Hits[0].DocumentID != a.ID || result.Hits[0].Score != 1 || result.Hits[1].Score != 0 || result.SkippedDocuments != 1 || result.IndexedDocuments != 2 {
		t.Fatal(result, err)
	}
	other := &fakeEmbedder{i: EmbeddingIdentity{"ollama", "http://127.0.0.1:11434", "other", "local"}}
	if _, err = s.Search(context.Background(), other, "private query", 2); err == nil || other.calls != 0 {
		t.Fatal("query sent without matching index")
	}
	e.dim = 3
	if _, err = s.Search(context.Background(), e, "apple", 2); err == nil {
		t.Fatal("dimension mismatch accepted")
	}
	e.dim = 0
	if _, err = s.Index(context.Background(), a.ID, e, true); err != nil {
		t.Fatal("rebuild", err)
	}
	if err = s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(dir, a.ID+".vec")); !os.IsNotExist(err) {
		t.Fatal("orphan vector")
	}
	if indexes, err := s.Indexes(); err != nil || len(indexes) != 1 {
		t.Fatal(indexes, err)
	}
	if err = s.DeleteIndex(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(b.ID); err != nil {
		t.Fatal("index deletion removed document")
	}
	if indexes, err := s.Indexes(); err != nil || len(indexes) != 0 {
		t.Fatal(indexes, err)
	}
}
func TestIndexTampering(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	key, _ := NewKey()
	s, err := Open(dir, key, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m, err := s.Add(Document{Metadata: Metadata{Name: "a.txt", Format: "text"}, Text: "apple"})
	if err != nil {
		t.Fatal(err)
	}
	e := &fakeEmbedder{i: EmbeddingIdentity{"ollama", "http://127.0.0.1:11434", "m", "local"}}
	if _, err = s.Index(context.Background(), m.ID, e, false); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, m.ID+".vec")
	raw, _ := os.ReadFile(p)
	raw[len(raw)-1] ^= 1
	if err = os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	calls := e.calls
	if _, err = s.Search(context.Background(), e, "apple", 1); err == nil || e.calls != calls {
		t.Fatal("corrupt index accepted or query sent")
	}
}
