package adapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelsParsesSortsAndStripsGeminiPrefix(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"data":[{"id":"models/gemini-b"},{"id":"zeta"},{"id":"alpha"},{"id":""}]}`)
	}))
	defer srv.Close()
	ids, err := NewOpenAI().Models(context.Background(), srv.URL+"/v1/", "k")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ids, ",") != "alpha,gemini-b,zeta" || auth != "Bearer k" {
		t.Fatalf("ids=%v auth=%q", ids, auth)
	}
}

func TestModelsErrors(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer bad.Close()
	if _, err := NewOpenAI().Models(context.Background(), bad.URL, "k"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("%v", err)
	}
	junk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") }))
	defer junk.Close()
	if _, err := NewOpenAI().Models(context.Background(), junk.URL, ""); err == nil {
		t.Fatal("non-JSON should error")
	}
}
