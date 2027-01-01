package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDetectFindsOnlyRealModelServers(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"id":"llama3.1:8b"},{"id":"qwen2.5"}]}`))
	}))
	defer good.Close()
	notJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }))
	defer notJSON.Close()
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer denied.Close()

	got := Detect(context.Background(), []Probe{
		{"good", good.URL + "/v1"}, {"html", notJSON.URL}, {"denied", denied.URL}, {"closed", "http://127.0.0.1:1"},
	})
	// the test servers serve any path, so "good" and "html" differ only by body
	if len(got) != 1 || got[0].Name != "good" || len(got[0].Models) != 2 || got[0].Models[0] != "llama3.1:8b" {
		t.Fatalf("got %+v", got)
	}
}

func TestDetectRefusesRedirect(t *testing.T) {
	hit := make(chan struct{}, 1)
	to := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}))
	defer to.Close()
	from := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to.URL, 302) }))
	defer from.Close()
	got := Detect(context.Background(), []Probe{{"redirect", from.URL}, {"not-loopback", "http://example.invalid"}})
	if len(got) != 0 || len(hit) != 0 {
		t.Fatalf("redirect followed: %+v", got)
	}
}
