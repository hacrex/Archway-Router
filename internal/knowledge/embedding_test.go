package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEmbeddingPolicy(t *testing.T) {
	for _, x := range []struct {
		p, e, m, mode string
		allow         bool
	}{
		{"openai", "https://api.example.com", "m", "cloud", false},
		{"openai", "http://127.0.0.1:1234", "m", "cloud", true},
		{"openai", "http://192.168.1.1:1234", "m", "local", false},
		{"openai", "http://localhost:1234", "m", "local", false},
		{"ollama", "http://127.0.0.1:11434", "m:cloud", "local", false},
		{"ollama", "http://127.0.0.1:11434", "m", "local", true},
		{"openai", "https://api.example.com/v1?secret=x", "m", "cloud", true},
	} {
		if _, err := NewEmbedder(x.p, x.e, x.m, x.mode, "", x.allow); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
	if _, err := NewEmbedder("openai", "https://api.example.com/v1", "m", "cloud", "token", true); err != nil {
		t.Fatal(err)
	}
}
func TestOllamaEmbeddings(t *testing.T) {
	var remote atomic.Bool
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			fmt.Fprint(w, `{"models":[{"name":"embed:latest"}]}`)
		case "/api/show":
			if remote.Load() {
				fmt.Fprint(w, `{"remote_host":"https://remote.example"}`)
			} else {
				fmt.Fprint(w, `{}`)
			}
		case "/api/embed":
			calls.Add(1)
			var payload struct {
				Input    []string
				Model    string
				Truncate *bool
			}
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Truncate == nil || *payload.Truncate || len(payload.Input) != 2 {
				t.Error("bad payload")
			}
			fmt.Fprint(w, `{"embeddings":[[3,4],[0,2]]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	e, err := NewEmbedder("ollama", server.URL, "embed", "local", "", false)
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.Embed(context.Background(), []string{"a", "b"})
	if err != nil || len(v) != 2 || math.Abs(float64(v[0][0])-0.6) > 1e-6 {
		t.Fatal(v, err)
	}
	remote.Store(true)
	if _, err = e.Embed(context.Background(), []string{"private", "text"}); err == nil || calls.Load() != 1 {
		t.Fatal("remote model received text", err)
	}
}
func TestCompatibleEmbeddingResponse(t *testing.T) {
	var state atomic.Value
	state.Store(`{"data":[{"index":1,"embedding":[0,2]},{"index":0,"embedding":[2,0]}]}`)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong endpoint/token")
		}
		fmt.Fprint(w, state.Load().(string))
	}))
	defer up.Close()
	e, err := NewEmbedder("openai", up.URL+"/v1", "embed", "local", "fixture-token", false)
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.Embed(context.Background(), []string{"a", "b"})
	if err != nil || v[0][0] != 1 || v[1][1] != 1 {
		t.Fatal(v, err)
	}
	for _, body := range []string{`{"data":[{"index":0,"embedding":[1]},{"index":0,"embedding":[1]}]}`, `{"data":[{"embedding":[1]},{"index":1,"embedding":[1]}]}`, `{"data":[{"index":0,"embedding":[0]},{"index":1,"embedding":[1]}]}`, `{"data":[{"index":0,"embedding":[1,2]},{"index":1,"embedding":[1]}]}`, strings.Repeat("x", maxEmbeddingResponse+1)} {
		state.Store(body)
		if _, err = e.Embed(context.Background(), []string{"a", "b"}); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = e.Embed(ctx, []string{"a"}); err == nil {
		t.Fatal("ignored cancellation")
	}
}
func TestEmbeddingRedirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	e, _ := NewEmbedder("openai", redirect.URL, "m", "local", "", false)
	if _, err := e.Embed(context.Background(), []string{"private"}); err == nil || hits.Load() != 0 {
		t.Fatal("redirect followed")
	}
}
