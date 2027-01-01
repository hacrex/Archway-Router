package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/config"
)

func strictEnv(t *testing.T, handlers []http.HandlerFunc, prices map[string]config.Price, limit float64) *env {
	t.Helper()
	cfg := &config.Config{StrictBudget: true, Pricing: prices, Retries: 1, FirstByteTimeoutSec: 2, ResponseIdleTimeoutSec: 2}
	combo := config.Combo{Name: "hermes", Strategy: "priority"}
	for i, h := range handlers {
		name := string(rune('a' + i))
		up := httptest.NewServer(h)
		t.Cleanup(up.Close)
		cfg.Providers = append(cfg.Providers, config.Provider{Name: name, BaseURL: up.URL})
		combo.Targets = append(combo.Targets, config.Target{Provider: name, Model: "m"})
	}
	cfg.Combos = []config.Combo{combo}
	e := setupWithConfig(t, cfg)
	l, err := budget.OpenLedger(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	e.api.Budget = &budget.Guard{Ledger: l, Store: e.st, Daily: limit}
	return e
}

var strictPrice = config.Price{In: 1, Out: 1, MaxInputTokens: 500000, MaxOutputTokens: 500000}

func TestStrictConcurrentHTTPAdmission(t *testing.T) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	var hits atomic.Int32
	e := strictEnv(t, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(entered)
		}
		<-unblock
		io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":500000,"completion_tokens":500000}}`)
	}}, map[string]config.Price{"a/m": strictPrice}, 1)
	var once sync.Once
	defer once.Do(func() { close(unblock) })
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest("POST", e.srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"hermes"}`))
		req.Header.Set("Authorization", "Bearer "+e.token)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first request never reached provider")
	}
	res := e.post(t, e.token, `{"model":"hermes"}`)
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 402 || hits.Load() != 1 {
		t.Fatalf("status=%d hits=%d", res.StatusCode, hits.Load())
	}
	once.Do(func() { close(unblock) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestStrictRetryChargesAndKnownFreeFallback(t *testing.T) {
	var paid, unknown, free atomic.Int32
	e := strictEnv(t, []http.HandlerFunc{
		func(w http.ResponseWriter, r *http.Request) { paid.Add(1); w.WriteHeader(500) },
		func(w http.ResponseWriter, r *http.Request) { unknown.Add(1); w.WriteHeader(200) },
		func(w http.ResponseWriter, r *http.Request) {
			free.Add(1)
			io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":3}}`)
		},
	}, map[string]config.Price{"a/m": strictPrice, "c/m": {Free: true}}, 1)
	res := e.post(t, e.token, `{"model":"hermes"}`)
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || paid.Load() != 1 || unknown.Load() != 0 || free.Load() != 1 {
		t.Fatalf("status %d hits %d/%d/%d", res.StatusCode, paid.Load(), unknown.Load(), free.Load())
	}
	if d, _ := e.api.Budget.Spend(); d != 1 {
		t.Fatalf("failed attempt hold lost: %v", d)
	}
}
func TestStrictAllInferenceEndpoints(t *testing.T) {
	for _, tc := range []struct {
		path, request, response string
		want                    float64
	}{
		{"/v1/chat/completions", `{"model":"hermes"}`, `{"choices":[],"usage":{"prompt_tokens":100000,"completion_tokens":100000}}`, 0.2},
		{"/v1/responses", `{"model":"hermes","input":"x"}`, `{"output":[],"usage":{"input_tokens":100000,"output_tokens":100000}}`, 0.2},
		{"/v1/embeddings", `{"model":"hermes","input":"x"}`, `{"data":[],"usage":{"prompt_tokens":100000}}`, 0.1},
		{"/v1/messages", `{"model":"hermes","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`, `{"id":"x","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100000,"completion_tokens":100000}}`, 0.2},
	} {
		t.Run(tc.path, func(t *testing.T) {
			e := strictEnv(t, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.response) }}, map[string]config.Price{"a/m": strictPrice}, 1)
			res := e.postPath(t, tc.path, tc.request)
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatalf("status=%d", res.StatusCode)
			}
			// Handler can finish the durable settlement just after the client sees EOF.
			deadline := time.Now().Add(time.Second)
			for {
				d, _ := e.api.Budget.Spend()
				if d >= tc.want && d <= tc.want+1e-9 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("settled spend=%v expected=%v", d, tc.want)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
func TestStrictIncompleteStreamKeepsReservation(t *testing.T) {
	e := strictEnv(t, []http.HandlerFunc{func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\n")
	}}, map[string]config.Price{"a/m": strictPrice}, 1)
	res := e.post(t, e.token, `{"model":"hermes","stream":true}`)
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if d, _ := e.api.Budget.Spend(); d != 1 {
		t.Fatalf("incomplete stream released hold: %v", d)
	}
}
