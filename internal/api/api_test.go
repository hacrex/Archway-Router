package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

type env struct {
	api   *Server
	srv   *httptest.Server
	token string
	st    *store.JSONL
	keys  *auth.Keys
}

func setup(t *testing.T, upstream http.HandlerFunc) *env {
	t.Helper()
	return setupWith(t, upstream, nil)
}

func setupPriced(t *testing.T, upstream http.HandlerFunc) *env {
	t.Helper()
	return setupWith(t, upstream, map[string]config.Price{"p/real-model": {In: 1, Out: 2}})
}

func setupWith(t *testing.T, upstream http.HandlerFunc, pricing map[string]config.Price) *env {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	return setupWithConfig(t, &config.Config{
		Retries: 1, FirstByteTimeoutSec: 5,
		Breaker:   config.Breaker{Threshold: 3, CooldownSec: 30},
		Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}},
		Pricing:   pricing,
		Combos:    []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "real-model"}}}},
	})
}

// setupWithConfig serves an arbitrary config, so tests can add anthropic-type
// providers, extra combos or pricing without duplicating the harness.
func setupWithConfig(t *testing.T, cfg *config.Config) *env {
	t.Helper()
	cfg.ApplyDefaults()
	dir := t.TempDir()
	ks, err := auth.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := ks.Create("test", nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenJSONL(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{
		Router: router.New(cfg, router.Options{Sleep: func(time.Duration) {}}),
		Keys:   ks, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return &env{api: s, srv: hs, token: token, st: st, keys: ks}
}

func (e *env) post(t *testing.T, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestAuthRequired(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	for _, tok := range []string{"", "lr-wrong"} {
		resp := e.post(t, tok, `{"model":"hermes"}`)
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("token %q: status %d, want 401", tok, resp.StatusCode)
		}
	}
	resp, _ := http.Get(e.srv.URL + "/v1/models")
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("/v1/models without key: %d", resp.StatusCode)
	}
}

func TestRevokedKeyRejected(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	list, _ := e.keys.List()
	if err := e.keys.Revoke(list[0].ID); err != nil {
		t.Fatal(err)
	}
	resp := e.post(t, e.token, `{"model":"hermes"}`)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("revoked key got %d", resp.StatusCode)
	}
}

func TestProxyNonStreamAndLog(t *testing.T) {
	var upstreamAuthSeen string
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamAuthSeen = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"model":"real-model"`) {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"content":"hello"}}]}`))
	})
	resp := e.post(t, e.token, `{"model":"hermes","messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "hello") {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if resp.Header.Get("X-Archway-Target") != "p/real-model" {
		t.Fatalf("target header = %q", resp.Header.Get("X-Archway-Target"))
	}
	if strings.Contains(upstreamAuthSeen, e.token) {
		t.Fatal("client key must never be forwarded upstream")
	}
	recs, _ := e.st.Recent(10)
	if len(recs) != 1 || recs[0].Status != 200 || recs[0].Target != "p/real-model" || recs[0].KeyID == "" {
		t.Fatalf("log = %+v", recs)
	}
}

func TestStreamingIsFlushedIncrementally(t *testing.T) {
	release := make(chan struct{})
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: one\n\n"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte("data: two\n\ndata: [DONE]\n\n"))
	})
	resp := e.post(t, e.token, `{"model":"hermes","stream":true}`)
	defer resp.Body.Close()
	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf) // must arrive before the upstream finishes
	if err != nil || !strings.Contains(string(buf[:n]), "one") {
		t.Fatalf("first chunk not delivered early: %q %v", buf[:n], err)
	}
	close(release)
	rest, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("rest = %q", rest)
	}
}

func TestFallbackInvisibleToClient(t *testing.T) {
	calls := 0
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(500) // first attempt fails, retry succeeds
			return
		}
		w.Write([]byte(`{"ok":true}`))
	})
	resp := e.post(t, e.token, `{"model":"hermes"}`)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("client saw %d; retry should have hidden the 500", resp.StatusCode)
	}
}

func TestAllUpstreamsDownGives503OpenAIError(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	resp := e.post(t, e.token, `{"model":"hermes"}`)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 503 || !strings.Contains(string(b), `"error"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestBadRequests(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	for body, want := range map[string]int{
		`not json`:            400,
		`{"messages":[]}`:     400,
		`{"model":"missing"}`: 404,
	} {
		resp := e.post(t, e.token, body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s -> %d, want %d", body, resp.StatusCode, want)
		}
	}
}

func TestModelsListsCombos(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), `"hermes"`) {
		t.Fatalf("models = %s", b)
	}
}

func TestComboRestrictedKey(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	tok, _, _ := e.keys.Create("limited", []string{"other"})
	resp := e.post(t, tok, `{"model":"hermes"}`)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("restricted key got %d, want 403", resp.StatusCode)
	}
}
