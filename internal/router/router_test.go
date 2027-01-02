package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newClock() *clock { return &clock{t: time.Unix(1_700_000_000, 0)} }

const reqBody = `{"model":"x","messages":[{"role":"user","content":"hi"}]}`

// fake returns a provider server answering with the handler and counting hits.
func fake(t *testing.T, h http.HandlerFunc) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s, &hits
}

func ok(label string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"from":%q}`, label)
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }
}

func cfgFor(strategy string, provs []config.Provider, targets ...config.Target) *config.Config {
	c := &config.Config{
		Retries: 1, FirstByteTimeoutSec: 5,
		Breaker:   config.Breaker{Threshold: 2, CooldownSec: 30},
		Providers: provs,
		Combos:    []config.Combo{{Name: "c", Strategy: strategy, Targets: targets}},
	}
	return c
}

func newRouter(c *config.Config, clk *clock) *Router {
	return New(c, Options{Now: clk.Now, Sleep: func(time.Duration) {}})
}

func body(t *testing.T, o *Outcome) string {
	t.Helper()
	defer o.Resp.Body.Close()
	b, _ := io.ReadAll(o.Resp.Body)
	return string(b)
}

func TestPriorityFallsBackOn5xx(t *testing.T) {
	a, aHits := fake(t, status(500))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())

	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	if out.Target.Provider != "b" || !strings.Contains(body(t, out), `"b"`) {
		t.Fatalf("expected fallback to b, got %v", out.Target)
	}
	if atomic.LoadInt32(aHits) == 0 {
		t.Fatal("a was never tried")
	}
}

func TestBreakerOpensThenSkipsProvider(t *testing.T) {
	a, aHits := fake(t, status(500))
	b, _ := fake(t, ok("b"))
	clk := newClock()
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), clk)

	for i := 0; i < 3; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		body(t, out)
	}
	if got := r.BreakerState("a"); got != "open" {
		t.Fatalf("breaker state = %s, want open", got)
	}
	before := atomic.LoadInt32(aHits)
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if atomic.LoadInt32(aHits) != before {
		t.Fatal("open breaker should skip provider a entirely")
	}
}

func TestBreakerHalfOpenRecovers(t *testing.T) {
	clk := newClock()
	b := NewBreaker(2, 30*time.Second, clk.Now)
	b.Failure("p")
	b.Failure("p")
	if b.Allow("p") {
		t.Fatal("should be open")
	}
	clk.Add(31 * time.Second)
	if !b.Allow("p") {
		t.Fatal("half-open should admit one probe")
	}
	if b.Allow("p") {
		t.Fatal("half-open should admit only one probe")
	}
	b.Success("p")
	if b.State("p") != "closed" || !b.Allow("p") {
		t.Fatal("success should close the breaker")
	}
	b.Failure("p")
	b.Failure("p")
	clk.Add(31 * time.Second)
	b.Allow("p")
	b.Failure("p") // failed probe reopens immediately
	if b.State("p") != "open" {
		t.Fatal("failed probe should reopen")
	}
}

func TestRateLimitedKeyFallsToNextKeyWithoutTouchingBreaker(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	a, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		k := r.Header.Get("Authorization")
		mu.Lock()
		seen = append(seen, k)
		mu.Unlock()
		if k == "Bearer key-one" {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(429)
			return
		}
		ok("a")(w, r)
	})
	t.Setenv("A_KEY_1", "key-one")
	t.Setenv("A_KEY_2", "key-two")
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, KeyEnvs: []string{"A_KEY_1", "A_KEY_2"}}},
		config.Target{Provider: "a", Model: "m"}), newClock())

	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if len(seen) != 2 || seen[1] != "Bearer key-two" {
		t.Fatalf("expected key-one then key-two, saw %v", seen)
	}
	// Key one is cooling down, so the next request goes straight to key two.
	out, _ = r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if len(seen) != 3 || seen[2] != "Bearer key-two" {
		t.Fatalf("expected key-two only, saw %v", seen)
	}
	if r.BreakerState("a") != "closed" {
		t.Fatal("429 must not count toward the breaker")
	}
}

func TestLastGoodSticksToWinner(t *testing.T) {
	var aFail atomic.Bool
	aFail.Store(true)
	a, aHits := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if aFail.Load() {
			w.WriteHeader(500)
			return
		}
		ok("a")(w, r)
	})
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("last-good",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())

	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	aFail.Store(false) // a recovers, but last-good should keep using b
	before := atomic.LoadInt32(aHits)
	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if out.Target.Provider != "b" || atomic.LoadInt32(aHits) != before {
		t.Fatalf("last-good should start with b, got %v", out.Target)
	}
}

// Phase 2 exit check: killing a provider mid-session switches targets with no
// error visible to the caller.
func TestProviderKilledMidSession(t *testing.T) {
	a, _ := fake(t, ok("a"))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())

	for i := 0; i < 3; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil || out.Target.Provider != "a" {
			t.Fatalf("pre-kill: %v %v", out, err)
		}
		body(t, out)
	}
	a.Close() // provider dies: connection refused from now on
	for i := 0; i < 5; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatalf("request %d after kill returned an error: %v", i, err)
		}
		if out.Target.Provider != "b" {
			t.Fatalf("request %d went to %v", i, out.Target)
		}
		body(t, out)
	}
}

func TestDeadStreamBeforeFirstByteFallsBack(t *testing.T) {
	a, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200) // 200 then nothing: empty stream
	})
	b, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	})
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(`{"model":"c","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if out.Target.Provider != "b" || !strings.Contains(body(t, out), "[DONE]") {
		t.Fatalf("expected stream from b, got %v", out.Target)
	}
}

func TestModelRewrittenPerTarget(t *testing.T) {
	var got string
	a, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		ok("a")(w, r)
	})
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}},
		config.Target{Provider: "a", Model: "llama-3.3-70b"}), newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(`{"model":"c","temperature":0.2,"messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if !strings.Contains(got, `"model":"llama-3.3-70b"`) || !strings.Contains(got, `"temperature":0.2`) {
		t.Fatalf("upstream body = %s", got)
	}
}

func TestNotFoundLocksModelOut(t *testing.T) {
	a, aHits := fake(t, status(404))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "gone"}, config.Target{Provider: "b", Model: "m"}), newClock())
	for i := 0; i < 3; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		body(t, out)
	}
	if n := atomic.LoadInt32(aHits); n != 1 {
		t.Fatalf("locked-out model should be hit once, got %d", n)
	}
}

func TestClientErrorPassesThrough(t *testing.T) {
	a, _ := fake(t, status(400))
	b, bHits := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if out.Resp.StatusCode != 400 || atomic.LoadInt32(bHits) != 0 {
		t.Fatal("a 400 is the caller's error and must not trigger fallback")
	}
}

func TestAllFailed(t *testing.T) {
	a, _ := fake(t, status(500))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}},
		config.Target{Provider: "a", Model: "m"}), newClock())
	_, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	var af *AllFailedError
	if !errors.As(err, &af) {
		t.Fatalf("want AllFailedError, got %v", err)
	}
}

func TestUnknownComboAndDirectTarget(t *testing.T) {
	a, _ := fake(t, ok("a"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}},
		config.Target{Provider: "a", Model: "m"}), newClock())
	if _, err := r.Dispatch(context.Background(), "nope", []byte(reqBody)); !errors.Is(err, ErrNoCombo) {
		t.Fatalf("want ErrNoCombo, got %v", err)
	}
	out, err := r.Dispatch(context.Background(), "a/some-model", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
}

func TestLimiter(t *testing.T) {
	clk := newClock()
	l := NewLimiter(2, 1, clk.Now)
	rel, err := l.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	rel()
	rel() // idempotent
	rel2, err := l.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	rel2()
	if _, err := l.Acquire(); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("want ErrRateLimited, got %v", err)
	}
	clk.Add(61 * time.Second)
	if _, err := l.Acquire(); err != nil {
		t.Fatalf("window should have reset: %v", err)
	}
}

func TestDailyQuotaSkipsTargetAndRollsOver(t *testing.T) {
	a, aHits := fake(t, ok("a"))
	b, _ := fake(t, ok("b"))
	clk := newClock()
	cfg := cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, DailyRequests: 2}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	r := newRouter(cfg, clk)
	var order []string
	for i := 0; i < 3; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, out.Target.Provider)
		body(t, out)
	}
	if strings.Join(order, "") != "aab" {
		t.Fatalf("order = %v, want a a b (a's 2/day budget used up)", order)
	}
	hits := atomic.LoadInt32(aHits)
	clk.Add(24 * time.Hour) // next UTC day
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if out.Target.Provider != "a" || atomic.LoadInt32(aHits) != hits+1 {
		t.Fatal("quota should reset on the next UTC day")
	}
}

func TestDailyTokenQuotaAndSeed(t *testing.T) {
	a, _ := fake(t, ok("a"))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, DailyTokens: 1000}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())
	r.Seed("a", 5, 900) // restart restored 900 of 1000 tokens
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if out.Target.Provider != "a" {
		t.Fatal("under budget, should use a")
	}
	r.AddTokens("a", 200)
	out, _ = r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if out.Target.Provider != "b" {
		t.Fatal("token budget spent, should use b")
	}
}

func TestCost(t *testing.T) {
	cfg := cfgFor("priority", []config.Provider{{Name: "a", Type: "openai", BaseURL: "http://x"}}, config.Target{Provider: "a", Model: "m"})
	cfg.Pricing = map[string]config.Price{"a/m": {In: 0.27, Out: 1.10}}
	r := newRouter(cfg, newClock())
	got := r.Cost(config.Target{Provider: "a", Model: "m"}, 2_000_000, 1_000_000)
	if got < 1.639 || got > 1.641 {
		t.Fatalf("cost = %v", got)
	}
	if r.Cost(config.Target{Provider: "a", Model: "other"}, 5, 5) != 0 {
		t.Fatal("unpriced model is free")
	}
}

func TestReloadKeepsStateAndAppliesChanges(t *testing.T) {
	a, _ := fake(t, status(429))
	b, _ := fake(t, ok("b"))
	t.Setenv("RL_KEY_1", "k1")
	t.Setenv("RL_KEY_2", "k2")
	cfg := cfgFor("last-good",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, KeyEnvs: []string{"RL_KEY_1"}, DailyRequests: 5}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	r := newRouter(cfg, newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out) // a rate-limited, key 1 cooling, served by b, last-good = b

	// Reload with a second key for a, a new limit, and a new combo.
	cfg2 := cfgFor("last-good",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, KeyEnvs: []string{"RL_KEY_1", "RL_KEY_2"}, DailyRequests: 99}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	cfg2.Combos = append(cfg2.Combos, config.Combo{Name: "extra", Strategy: "priority", Targets: []config.Target{{Provider: "b", Model: "m"}}})
	r.Reload(cfg2)

	ps := r.Providers()
	if ps[0].Keys != 2 || ps[0].KeysCooling != 1 || ps[0].DailyRequests != 99 {
		t.Fatalf("provider a after reload: %+v (key 1 must keep cooling, key 2 new, limit updated)", ps[0])
	}
	if out, err := r.Dispatch(context.Background(), "extra", []byte(reqBody)); err != nil {
		t.Fatalf("new combo should work: %v", err)
	} else {
		body(t, out)
	}
	// last-good choice (b) survived the reload
	out, _ = r.Dispatch(context.Background(), "c", []byte(reqBody))
	if out.Target.Provider != "b" {
		t.Fatalf("last-good state lost across reload: %v", out.Target)
	}
	body(t, out)

	// Remove provider a entirely: combos referencing it must not panic.
	cfg3 := cfgFor("priority", []config.Provider{{Name: "b", Type: "openai", BaseURL: b.URL}}, config.Target{Provider: "b", Model: "m"})
	r.Reload(cfg3)
	if _, ok := r.Resolve("extra"); ok {
		t.Fatal("removed combo still resolves")
	}
	if _, err := r.Dispatch(context.Background(), "a/m", []byte(reqBody)); !errors.Is(err, ErrNoCombo) {
		t.Fatalf("removed provider should be unknown, got %v", err)
	}
}

func TestReloadIsRaceFree(t *testing.T) {
	a, _ := fake(t, ok("a"))
	cfg := cfgFor("priority", []config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}}, config.Target{Provider: "a", Model: "m"})
	r := newRouter(cfg, newClock())
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					if out, err := r.Dispatch(context.Background(), "c", []byte(reqBody)); err == nil {
						io.Copy(io.Discard, out.Resp.Body)
						out.Resp.Body.Close()
					}
					r.Providers()
					r.Combos()
				}
			}
		}()
	}
	for i := 0; i < 50; i++ {
		r.Reload(cfg)
	}
	close(stop)
	wg.Wait()
}

func TestTotalRequestDeadlineNoFallback(t *testing.T) {
	first, firstHits := fake(t, func(w http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		select {
		case <-req.Context().Done():
		case <-time.After(4 * time.Second):
		}
	})
	second, secondHits := fake(t, ok("fallback"))
	cfg := cfgFor("priority", []config.Provider{
		{Name: "a", Type: "openai", BaseURL: first.URL},
		{Name: "b", Type: "openai", BaseURL: second.URL},
	}, config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	cfg.RequestTimeoutSec = 1
	r := newRouter(cfg, newClock())
	_, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if !errors.Is(err, context.DeadlineExceeded) || atomic.LoadInt32(firstHits) != 1 || atomic.LoadInt32(secondHits) != 0 {
		t.Fatalf("error=%v first=%d second=%d", err, atomic.LoadInt32(firstHits), atomic.LoadInt32(secondHits))
	}
}

func TestTotalRequestDeadlineAfterFirstByte(t *testing.T) {
	first, _ := fake(t, func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, "first")
		w.(http.Flusher).Flush()
		select {
		case <-req.Context().Done():
		case <-time.After(4 * time.Second):
		}
	})
	cfg := cfgFor("priority", []config.Provider{{Name: "a", Type: "openai", BaseURL: first.URL}}, config.Target{Provider: "a", Model: "m"})
	cfg.RequestTimeoutSec = 1
	r := newRouter(cfg, newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Resp.Body.Close()
	b, err := io.ReadAll(out.Resp.Body)
	if string(b) != "first" || err == nil {
		t.Fatalf("body=%q err=%v", b, err)
	}
}
