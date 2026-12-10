package router

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
)

func TestTrailShowsWhyItSwitched(t *testing.T) {
	a, _ := fake(t, status(500))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())
	out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if len(out.Trail) != 2 || !strings.HasPrefix(out.Trail[0], "a/m:") || !strings.Contains(out.Trail[0], "500") || out.Trail[1] != "b/m: ok" {
		t.Fatalf("trail = %v", out.Trail)
	}
	// no fallback means a single-entry trail (handlers then omit it from the log)
	r2 := newRouter(cfgFor("priority", []config.Provider{{Name: "b", Type: "openai", BaseURL: b.URL}}, config.Target{Provider: "b", Model: "m"}), newClock())
	o2, _ := r2.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, o2)
	if len(o2.Trail) != 1 {
		t.Fatalf("trail = %v", o2.Trail)
	}
}

func TestProviderStates(t *testing.T) {
	a, _ := fake(t, status(500))
	b, _ := fake(t, ok("b"))
	c429, _ := fake(t, status(429))
	clk := newClock()
	cfg := cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}, {Name: "lim", Type: "openai", BaseURL: c429.URL}, {Name: "idle", Type: "openai", BaseURL: "http://127.0.0.1:1"}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	cfg.Breaker.Threshold = 6 // keep a from opening on its first two failures
	cfg.Combos = append(cfg.Combos, config.Combo{Name: "l", Strategy: "priority", Targets: []config.Target{{Provider: "lim", Model: "m"}, {Provider: "b", Model: "m"}}})
	r := newRouter(cfg, clk)
	state := func(name string) string {
		for _, p := range r.Providers() {
			if p.Name == name {
				return p.State
			}
		}
		return "?"
	}
	if state("idle") != "untested" || state("a") != "untested" {
		t.Fatal("providers with no traffic must read untested, not healthy")
	}
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody)) // a fails once, b serves
	body(t, out)
	if state("b") != "healthy" || state("a") != "degraded" {
		t.Fatalf("b=%s a=%s", state("b"), state("a"))
	}
	var pa ProviderStatus
	for _, p := range r.Providers() {
		if p.Name == "a" {
			pa = p
		}
	}
	if !strings.Contains(pa.LastIssue, "500") || pa.LastIssueAt == "" {
		t.Fatalf("last issue not recorded: %+v", pa)
	}
	clk.Add(time.Second)
	out, _ = r.Dispatch(context.Background(), "l", []byte(reqBody)) // 429 then b
	body(t, out)
	if state("lim") != "limited" {
		t.Fatalf("lim=%s, a 429 is a limit, not a failure", state("lim"))
	}
	r.SeedOK("idle", clk.Now())
	if state("idle") != "healthy" {
		t.Fatal("SeedOK should restore a known-good provider after restart")
	}
	for i := 0; i < 3; i++ { // a keeps failing until the breaker opens
		o, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
		body(t, o)
	}
	if state("a") != "open" {
		t.Fatalf("a=%s", state("a"))
	}
	for _, c := range r.Combos() {
		for _, ts := range c.Targets {
			if ts.State == "" {
				t.Fatalf("combo target without state: %+v", ts)
			}
		}
	}
}
