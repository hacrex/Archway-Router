package router

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
)

func tg(p string) config.Target { return config.Target{Provider: p, Model: "m"} }

func names(ts []config.Target) string {
	var s []string
	for _, t := range ts {
		s = append(s, t.Provider)
	}
	return strings.Join(s, ",")
}

func TestRoundRobinStartsAfterLastServed(t *testing.T) {
	rr := &RoundRobin{}
	ts := []config.Target{tg("a"), tg("b"), tg("c")}
	if got := names(rr.Order(ts)); got != "a,b,c" {
		t.Fatalf("first: %s", got)
	}
	rr.Success(tg("a"))
	if got := names(rr.Order(ts)); got != "b,c,a" {
		t.Fatalf("after a: %s", got)
	}
	rr.Success(tg("c"))
	if got := names(rr.Order(ts)); got != "a,b,c" {
		t.Fatalf("after c: %s", got)
	}
}

func TestWeightedFollowsShares(t *testing.T) {
	w := &Weighted{}
	ts := []config.Target{{Provider: "big", Model: "m", Weight: 3}, {Provider: "small", Model: "m", Weight: 1}}
	served := map[string]int{}
	for i := 0; i < 400; i++ {
		first := w.Order(ts)[0]
		served[first.Provider]++
		w.Success(first)
	}
	if served["big"] != 300 || served["small"] != 100 {
		t.Fatalf("expected 300/100 split, got %v", served)
	}
}

func TestCostOptimizedFreeAndCheapFirst(t *testing.T) {
	s := CostOptimized{Price: map[string]config.Price{"paid/m": {In: 3, Out: 15}, "cheap/m": {In: 0.1, Out: 0.4}}}
	if got := names(s.Order([]config.Target{tg("paid"), tg("cheap"), tg("free")})); got != "free,cheap,paid" {
		t.Fatalf("got %s", got)
	}
}

func TestHeadroomOrdersByWhatIsLeft(t *testing.T) {
	rem := map[string]int64{"low": 5, "high": 500, "empty": 0}
	s := Headroom{Rem: func(t config.Target) (int64, bool) { v, ok := rem[t.Provider]; return v, ok }}
	got := names(s.Order([]config.Target{tg("empty"), tg("unknown"), tg("low"), tg("high")}))
	if got != "high,low,unknown,empty" {
		t.Fatalf("got %s", got)
	}
}

func TestAliasesAndAutoCombos(t *testing.T) {
	a, _ := fake(t, ok("a"))
	b, _ := fake(t, ok("b"))
	cfg := cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		tg("a"), tg("b"))
	cfg.Pricing = map[string]config.Price{"a/m": {In: 5, Out: 5}} // b is unpriced, so free
	cfg.Aliases = map[string]string{"claude-*": "c", "claude-3-5-haiku*": "b/m"}
	r := newRouter(cfg, newClock())

	// pattern alias reaches the combo, the more specific alias wins
	out, err := r.Dispatch(context.Background(), "claude-sonnet-4-5-20250929", []byte(reqBody))
	if err != nil || out.Target.Provider != "a" {
		t.Fatalf("alias to combo: %v %v", out, err)
	}
	body(t, out)
	out, err = r.Dispatch(context.Background(), "claude-3-5-haiku-20241022", []byte(reqBody))
	if err != nil || out.Target.Provider != "b" {
		t.Fatalf("specific alias: %v %v", out, err)
	}
	body(t, out)

	// auto/cheap picks the free target first
	out, err = r.Dispatch(context.Background(), "auto/cheap", []byte(reqBody))
	if err != nil || out.Target.Provider != "b" {
		t.Fatalf("auto/cheap: %v %v", out, err)
	}
	body(t, out)

	if _, err := r.Dispatch(context.Background(), "gpt-9", []byte(reqBody)); err == nil {
		t.Fatal("unknown model must still fail")
	}
	found := false
	for _, n := range r.ComboNames() {
		found = found || n == "auto"
	}
	if !found {
		t.Fatal("auto should be listed as a model")
	}
}

func TestConfigRejectsBadStrategyAliasAndWeight(t *testing.T) {
	good := func() *config.Config {
		return &config.Config{Providers: []config.Provider{{Name: "a", Type: "openai", BaseURL: "http://x"}},
			Combos: []config.Combo{{Name: "c", Strategy: "weighted", Targets: []config.Target{{Provider: "a", Model: "m", Weight: 2}}}}}
	}
	c := good()
	if err := c.Validate(); err != nil {
		t.Fatalf("good config rejected: %v", err)
	}
	c = good()
	c.Combos[0].Strategy = "random-ish"
	if c.Validate() == nil {
		t.Fatal("bad strategy accepted")
	}
	c = good()
	c.Combos[0].Targets[0].Weight = -1
	if c.Validate() == nil {
		t.Fatal("negative weight accepted")
	}
	c = good()
	c.Aliases = map[string]string{"[": "c"}
	if c.Validate() == nil {
		t.Fatal("bad alias pattern accepted")
	}
}

func TestFastOrdersByLowestLatency(t *testing.T) {
	lat := map[string]time.Duration{"a": 200 * time.Millisecond, "b": 50 * time.Millisecond}
	s := Fast{Lat: func(t config.Target) (time.Duration, bool) {
		d, ok := lat[t.Provider]
		return d, ok
	}}
	ts := []config.Target{tg("a"), tg("b"), tg("c")}
	got := names(s.Order(ts))
	if got != "b,a,c" {
		t.Fatalf("fast should try b (50ms) then a (200ms) then unmeasured c, got %s", got)
	}
}

func TestCodingOrdersCodingTargetsFirst(t *testing.T) {
	s := Coding{Is: func(t config.Target) bool {
		return t.Tags == "coding" || strings.Contains(t.Model, "code")
	}}
	ts := []config.Target{tg("a"), {Provider: "coder", Model: "deepseek-coder", Tags: "coding"}, tg("b"), {Provider: "qwen", Model: "qwen-code"}}
	got := names(s.Order(ts))
	if got != "coder,qwen,a,b" {
		t.Fatalf("coding should put tagged/code-named targets first, got %s", got)
	}
}
