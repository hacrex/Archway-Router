package localruntime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestLlamaCPPAdapter(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer local-test" {
			t.Error("missing runtime token")
		}
		if r.Method != "GET" {
			t.Error("unexpected mutation")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"local-model"}]}`)
		case "/health":
			fmt.Fprint(w, `{"status":"ok"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer up.Close()
	a, err := Open(LlamaCPP, up.URL, "local-test")
	if err != nil {
		t.Fatal(err)
	}
	v := a.Inspect(context.Background())
	if v.State != "ready" || v.Runtime != LlamaCPP || len(v.Catalog) != 1 || v.Capabilities.RunningKnown || v.Capabilities.InstalledKnown || v.OfflineVerified {
		t.Fatal(v)
	}
	if err = a.SetLoaded(context.Background(), "local-model", true); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	svc := NewService(a, true)
	defer svc.Close()
	if _, err = svc.Start("pull", "local-model", true); !errors.Is(err, ErrPolicy) {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
func TestLMStudioNativeAndFallback(t *testing.T) {
	var state atomic.Value
	state.Store("native")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := state.Load().(string)
		if r.URL.Path == "/api/v1/models" {
			switch mode {
			case "native":
				fmt.Fprint(w, `{"models":[{"key":"publisher/m","size_bytes":1234,"format":"gguf","architecture":"llama","quantization":{"name":"Q4"},"loaded_instances":[{"id":"instance-1"}]}]}`)
			case "fallback":
				w.WriteHeader(404)
			case "bad":
				fmt.Fprint(w, `{"models":[{"key":"m"}]}`)
			default:
				w.WriteHeader(401)
			}
		} else if r.URL.Path == "/v1/models" && mode == "fallback" {
			fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
		} else {
			t.Errorf("unexpected request %s in %s", r.URL.Path, mode)
		}
	}))
	defer up.Close()
	a, _ := Open(LMStudio, up.URL, "")
	v := a.Inspect(context.Background())
	if v.State != "ready" || len(v.Installed) != 1 || len(v.Running) != 1 || v.Running[0].Name != "instance-1" || !v.Capabilities.RunningKnown || v.Installed[0].Size != 1234 {
		t.Fatal(v)
	}
	state.Store("fallback")
	v = a.Inspect(context.Background())
	if v.State != "ready" || len(v.Catalog) != 1 || v.Capabilities.RunningKnown || len(v.Running) != 0 {
		t.Fatal(v)
	}
	for _, m := range []string{"bad", "auth"} {
		state.Store(m)
		if v = a.Inspect(context.Background()); v.State != "unavailable" {
			t.Fatal(v)
		}
	}
}
func TestAdapterGuards(t *testing.T) {
	for _, kind := range []string{Ollama, LlamaCPP, LMStudio} {
		if _, err := Open(kind, "http://example.com:1234", ""); err == nil {
			t.Fatal(kind)
		}
	}
	if _, err := Open("unknown", "", ""); err == nil {
		t.Fatal("unknown runtime")
	}
	if _, err := Open(Ollama, "", "token"); err == nil {
		t.Fatal("accepted unsupported token")
	}
	if _, err := Open(LMStudio, "", "token\r\n"); err == nil {
		t.Fatal("accepted invalid token")
	}
}
