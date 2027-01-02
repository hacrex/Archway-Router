package localruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEndpoint(t *testing.T) {
	for _, s := range []string{"https://127.0.0.1:11434", "http://localhost:11434", "http://192.168.1.2:11434", "http://127.0.0.1:11434/path", "http://user@127.0.0.1:11434", "http://127.0.0.1:11434?x=1", "http://127.0.0.1:0", "http://127.0.0.1:11434#x"} {
		if _, err := New(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
	for _, s := range []string{DefaultEndpoint, "http://[::1]:11434"} {
		if _, err := New(s); err != nil {
			t.Error(err)
		}
	}
}
func TestLifecycle(t *testing.T) {
	calls := make(chan string, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + " " + r.URL.Path
		switch r.URL.Path {
		case "/api/version":
			fmt.Fprint(w, `{"version":"0.12.0"}`)
		case "/api/tags", "/api/ps":
			fmt.Fprint(w, `{"models":[{"name":"qwen2.5:7b","size":123},{"name":"remote:latest","remote_model":"remote"}]}`)
		case "/api/show":
			fmt.Fprint(w, `{"details":{"format":"gguf"}}`)
		case "/api/generate":
			var data map[string]any
			if err := json.NewDecoder(r.Body).Decode(&data); err != nil || data["prompt"] != "" || data["stream"] != false {
				t.Error("invalid lifecycle request", data, err)
			}
			if data["keep_alive"] != "5m" && data["keep_alive"] != float64(0) {
				t.Error("invalid keep_alive", data)
			}
			fmt.Fprint(w, `{"done":true}`)
		case "/api/delete":
			w.WriteHeader(200)
		case "/api/pull":
			fmt.Fprintln(w, `{"status":"downloading","total":10,"completed":5}`)
			fmt.Fprintln(w, `{"status":"success"}`)
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if v, err := c.Version(ctx); err != nil || v != "0.12.0" {
		t.Fatal(v, err)
	}
	for _, running := range []bool{false, true} {
		if m, err := c.Inventory(ctx, running); err != nil || len(m) != 2 {
			t.Fatal(m, err)
		}
	}
	for _, load := range []bool{true, false} {
		if err := c.SetLoaded(ctx, "qwen2.5:7b", load); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Delete(ctx, "qwen2.5:7b"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetLoaded(ctx, "remote", true); err == nil {
		t.Fatal("remote model loaded")
	}
	n := 0
	if err := c.Pull(ctx, "qwen2.5:7b", func(p Progress) error { n++; return nil }); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	for _, name := range []string{"x:cloud", "registry.example/x", "https://host/x", "../x", "x y"} {
		if err := c.Pull(ctx, name, nil); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	close(calls)
	got := []string{}
	for call := range calls {
		got = append(got, call)
	}
	want := []string{"GET /api/version", "GET /api/tags", "GET /api/ps", "GET /api/tags", "POST /api/show", "POST /api/generate", "GET /api/tags", "POST /api/show", "POST /api/generate", "GET /api/tags", "POST /api/show", "DELETE /api/delete", "GET /api/tags", "POST /api/pull"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("calls %v", got)
	}
}
func TestFailures(t *testing.T) {
	for _, body := range []string{`{"status":"downloading"}`, `{"error":"failed"}`, "not json", strings.Repeat("x", 1<<20)} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, body) }))
		c, _ := New(srv.URL)
		if err := c.Pull(context.Background(), "model", nil); err == nil {
			t.Error("expected pull failure")
		}
		srv.Close()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	if _, err := c.Version(context.Background()); err == nil {
		t.Fatal("accepted redirect")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Version(ctx); err == nil {
		t.Fatal("ignored cancellation")
	}
}
