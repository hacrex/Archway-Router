package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/example/archway/internal/config"
)

func TestCapabilityEndpointAndRejection(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); io.WriteString(w, `{}`) }))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}}, Combos: []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "m"}}}}, ModelCapabilities: map[string]config.ModelCapabilities{"p/m": {Features: map[string]string{"vision": config.Unsupported}}}})
	restricted, _, err := e.keys.Create("restricted", []string{"hermes"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		token, model string
		want         int
	}{{"", "hermes", 401}, {restricted, "p/m", 403}, {restricted, "hermes", 200}, {e.token, "missing", 404}} {
		req, _ := http.NewRequest("GET", e.srv.URL+"/v1/archway/capabilities?model="+tt.model, nil)
		if tt.token != "" {
			req.Header.Set("Authorization", "Bearer "+tt.token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tt.want {
			t.Fatalf("%s: %d %s", tt.model, resp.StatusCode, b)
		}
		if tt.want == 200 && (!strings.Contains(string(b), `"vision":"unsupported"`) || strings.Contains(string(b), up.URL)) {
			t.Fatalf("unexpected body %s", b)
		}
	}
	resp := e.post(t, e.token, `{"model":"hermes","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"x"}}]}]}`)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), "unsupported_capability") || hits.Load() != 0 {
		t.Fatalf("%d %s hits %d", resp.StatusCode, b, hits.Load())
	}
}
func TestCachedUsageDoesNotSettleStrictHold(t *testing.T) {
	u := usageTap{}
	u.Write([]byte(`{"usage":{"prompt_tokens":4,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":3}}}`))
	in, out := u.Result()
	if in != 4 || out != 2 || u.Complete(false) {
		t.Fatalf("usage %d %d, complete=%v", in, out, u.Complete(false))
	}
}

func TestChatRequireLocalPolicy(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{Providers: []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: up.URL}}, Combos: []config.Combo{{Name: "m", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "model"}}}}})
	scoped, _, err := e.keys.CreateScoped("local", nil, nil, "local_only")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{e.token, 403}, {scoped, 200}} {
		req, _ := http.NewRequest("POST", e.srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"test"}]}`))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Archway-Require-Local", "1")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("got %d want %d", res.StatusCode, tc.want)
		}
	}
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
}
