package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example/archway/internal/knowledge"
)

func TestKnowledgeCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	file := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(file, []byte("hello private workspace\n"), 0600); err != nil {
		t.Fatal(err)
	}
	key, _ := knowledge.NewKey()
	var out, stderr bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return runKnowledge(context.Background(), args, &out, &stderr, key)
	}
	if err := run("init", "-store", dir); err != nil {
		t.Fatal(err)
	}
	if err := run("ingest", "-store", dir, "-file", file); err != nil {
		t.Fatal(err)
	}
	var m knowledge.Metadata
	if err := json.Unmarshal(out.Bytes(), &m); err != nil || m.ID == "" {
		t.Fatal(err)
	}
	if err := run("list", "-store", dir); err != nil || !strings.Contains(out.String(), m.ID) || strings.Contains(out.String(), "hello private workspace") {
		t.Fatal(out.String(), err)
	}
	if err := run("chunks", "-store", dir, "-id", m.ID); err != nil || !strings.Contains(out.String(), "hello private workspace") {
		t.Fatal(out.String(), err)
	}
	if err := run("delete", "-store", dir, "-id", m.ID); err == nil {
		t.Fatal("delete without confirmation")
	}
	if err := run("delete", "-store", dir, "-id", m.ID, "-confirm"); err != nil {
		t.Fatal(err)
	}
	if err := run("list", "-store", dir); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatal(out.String(), err)
	}
}

func TestKnowledgeEmbeddingCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	file := filepath.Join(t.TempDir(), "doc.txt")
	if err := os.WriteFile(file, []byte("apple policy"), 0600); err != nil {
		t.Fatal(err)
	}
	key, _ := knowledge.NewKey()
	var out, stderr bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return runKnowledge(context.Background(), args, &out, &stderr, key)
	}
	if err := run("init", "-store", dir); err != nil {
		t.Fatal(err)
	}
	if err := run("ingest", "-store", dir, "-file", file); err != nil {
		t.Fatal(err)
	}
	var m knowledge.Metadata
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Error(r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential")
		}
		fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
	}))
	defer srv.Close()
	t.Setenv("ARCHWAY_EMBEDDING_API_KEY", "not-for-local")
	if err := run("index", "-store", dir, "-id", m.ID, "-provider", "openai", "-endpoint", srv.URL, "-model", "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := run("search", "-store", dir, "-provider", "openai", "-endpoint", srv.URL, "-model", "fixture", "-query", "apple"); err != nil || !strings.Contains(out.String(), "apple policy") {
		t.Fatal(out.String(), err)
	}
	if err := run("search", "-store", dir, "-provider", "openai", "-endpoint", "https://api.example.com", "-model", "fixture", "-execution", "cloud", "-query", "private"); err == nil {
		t.Fatal("cloud consent not required")
	}
	if err := run("delete-index", "-store", dir, "-id", m.ID); err == nil {
		t.Fatal("index deletion without confirmation")
	}
	if err := run("delete-index", "-store", dir, "-id", m.ID, "-confirm"); err != nil {
		t.Fatal(err)
	}
}
