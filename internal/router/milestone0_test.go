package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
)

func TestStalledResponseDoesNotFallbackAfterFirstByte(t *testing.T) {
	a, _ := fake(t, func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	})
	b, hits := fake(t, ok("fallback"))
	cfg := cfgFor("priority", []config.Provider{{Name: "a", BaseURL: a.URL}, {Name: "b", BaseURL: b.URL}}, config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	cfg.ResponseIdleTimeoutSec = 1
	r := New(cfg, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := r.Dispatch(ctx, "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(out.Resp.Body)
	out.Resp.Body.Close()
	if string(got) != "first" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("body=%q error=%v", got, err)
	}
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Fatalf("fallback after output: %d", n)
	}
	if n := r.prov("a").Limiter.Inflight(); n != 0 {
		t.Fatalf("slot leaked: %d", n)
	}
}

func TestStalledErrorBodyFallsBack(t *testing.T) {
	a, _ := fake(t, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(500)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	})
	b, _ := fake(t, ok("fallback"))
	cfg := cfgFor("priority", []config.Provider{{Name: "a", BaseURL: a.URL}, {Name: "b", BaseURL: b.URL}}, config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	r := newRouter(cfg, newClock())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := r.Dispatch(ctx, "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if out.Target.Provider != "b" {
		t.Fatalf("target=%s", out.Target)
	}
	body(t, out)
}

func TestQuotaLimitsDuringReload(t *testing.T) {
	q := NewQuota(1, 2, nil)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			q.SetLimits(i, int64(i))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			q.Limits()
			q.Exhausted()
		}
	}()
	wg.Wait()
}

func TestAliasTrimmingAndAutoMetadata(t *testing.T) {
	cfg := cfgFor("priority", []config.Provider{{Name: "a", BaseURL: "http://127.0.0.1:1"}}, config.Target{Provider: "a", Model: "m", Tags: "coding", ReasoningEffort: "high"})
	cfg.Combos[0].TrimTokens = 17
	cfg.Aliases = map[string]string{"alias": "c"}
	r := newRouter(cfg, newClock())
	if n, ok := r.TrimTokens("alias"); !ok || n != 17 {
		t.Fatalf("trim=%d %v", n, ok)
	}
	c, ok := r.Resolve("auto/coding")
	if !ok || len(c.Targets) != 1 || c.Targets[0].Tags != "coding" || c.Targets[0].ReasoningEffort != "high" {
		t.Fatalf("auto combo=%+v", c)
	}
}
