package api

import (
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNetworkPolicyClientErrorsAndNoBodyLog(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"sensitive provider diagnostic"}}`)
	}))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{Providers: []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: up.URL}, {Name: "blocked", Type: "openai", Execution: "cloud", BaseURL: up.URL}}, Combos: []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "m"}}}}})
	bs, err := store.OpenBodyLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	e.api.Bodies = bs
	token, _, err := e.keys.CreateScoped("private", nil, nil, "local_only")
	if err != nil {
		t.Fatal(err)
	}
	resp := e.post(t, token, `{"model":"blocked/m"}`)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || !strings.Contains(string(b), "network_policy_denied") || hits.Load() != 0 {
		t.Fatalf("%d %s hits %d", resp.StatusCode, b, hits.Load())
	}
	key, ok := e.keys.Authenticate(token)
	if !ok {
		t.Fatal("key auth failed")
	}
	if id := e.api.logBody(key, "hermes", []byte(`{"messages":["secret"]}`)); id != "" {
		t.Fatal("protected prompt logged")
	}
	resp = e.post(t, token, `{"model":"hermes"}`)
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || strings.Contains(string(b), "sensitive") || hits.Load() != 1 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s hits %d", resp.StatusCode, b, hits.Load())
	}
}
