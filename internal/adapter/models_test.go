package adapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestNativeModelListingPagination(t *testing.T) {
	t.Run("anthropic", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "secret" || r.Header.Get("anthropic-version") == "" {
				t.Errorf("bad request %s", r.URL.Path)
			}
			switch r.URL.Query().Get("after_id") {
			case "":
				io.WriteString(w, `{"data":[{"id":"z","display_name":"Z","max_input_tokens":100,"max_tokens":20}],"has_more":true,"last_id":"z"}`)
			case "z":
				io.WriteString(w, `{"data":[{"id":"a"},{"id":"z"}],"has_more":false}`)
			default:
				t.Error("bad cursor")
			}
		}))
		defer s.Close()
		m, e := NewAnthropic().ListModels(context.Background(), s.URL, "secret")
		if e != nil || len(m) != 2 || m[0].ID != "a" || m[1].MaxInputTokens != 100 || m[1].MaxOutputTokens != 20 {
			t.Fatalf("%+v %v", m, e)
		}
	})
	t.Run("gemini", func(t *testing.T) {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1beta/models" || r.Header.Get("Authorization") != "Bearer secret" {
				t.Errorf("bad request %s", r.URL.Path)
			}
			switch r.URL.Query().Get("pageToken") {
			case "":
				io.WriteString(w, `{"models":[{"name":"models/z","inputTokenLimit":100,"outputTokenLimit":20,"supportedGenerationMethods":["generateContent"]}],"nextPageToken":"next&safe"}`)
			case "next&safe":
				io.WriteString(w, `{"models":[{"name":"models/a"}]}`)
			default:
				t.Error("bad cursor")
			}
		}))
		defer s.Close()
		m, e := NewGemini().ListModels(context.Background(), s.URL, "secret")
		if e != nil || len(m) != 2 || m[0].ID != "a" || m[1].MaxOutputTokens != 20 || len(m[1].GenerationMethods) != 1 {
			t.Fatalf("%+v %v", m, e)
		}
		h := authHeaders(KindGemini, "https://generativelanguage.googleapis.com", "key")
		if h.Get("x-goog-api-key") != "key" || h.Get("Authorization") != "" {
			t.Fatal("official Gemini auth wrong")
		}
	})
}
func TestListingRedirectAndRepeatedCursor(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/v1beta/models" {
			io.WriteString(w, `{"models":[],"nextPageToken":"same"}`)
			return
		}
		http.Redirect(w, r, "/other", 302)
	}))
	defer s.Close()
	if _, err := NewOpenAI().ListModels(context.Background(), s.URL, "key"); err == nil || hits.Load() != 1 {
		t.Fatalf("redirect: %v hits %d", err, hits.Load())
	}
	if _, err := NewGemini().ListModels(context.Background(), s.URL, "key"); err == nil || hits.Load() != 3 {
		t.Fatalf("pagination: %v hits %d", err, hits.Load())
	}
}
