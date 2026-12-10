package router

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
)

func hdr(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Set(kv[i], kv[i+1])
	}
	return h
}

func TestParseRateFormats(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	// Groq / OpenAI style durations
	ri, ok := ParseRate(hdr("x-ratelimit-remaining-requests", "14", "x-ratelimit-reset-requests", "2m59.56s",
		"x-ratelimit-remaining-tokens", "6000", "x-ratelimit-reset-tokens", "7.66s"), now)
	if !ok || ri.RemReq != 14 || ri.RemTok != 6000 {
		t.Fatalf("%+v", ri)
	}
	if d := ri.ResetReq.Sub(now); d < 179*time.Second || d > 180*time.Second {
		t.Fatalf("reset req = %v", d)
	}
	if d := ri.ResetTok.Sub(now); d < 7*time.Second || d > 8*time.Second {
		t.Fatalf("reset tok = %v", d)
	}
	// plain seconds, epoch seconds, epoch millis
	if ri, _ := ParseRate(hdr("x-ratelimit-remaining", "1", "x-ratelimit-reset", "30"), now); ri.ResetReq.Sub(now) != 30*time.Second {
		t.Fatalf("plain seconds: %+v", ri)
	}
	if ri, _ := ParseRate(hdr("x-ratelimit-remaining", "1", "x-ratelimit-reset", "1700000090"), now); ri.ResetReq.Sub(now) != 90*time.Second {
		t.Fatalf("epoch seconds: %+v", ri)
	}
	if ri, _ := ParseRate(hdr("x-ratelimit-remaining", "1", "x-ratelimit-reset", "1700000090000"), now); ri.ResetReq.Sub(now) != 90*time.Second {
		t.Fatalf("epoch ms: %+v", ri)
	}
	// nothing, or garbage
	if _, ok := ParseRate(http.Header{}, now); ok {
		t.Fatal("no headers should report nothing")
	}
	if ri, ok := ParseRate(hdr("x-ratelimit-remaining-requests", "abc"), now); ok || ri.RemReq != -1 {
		t.Fatalf("garbage: %+v", ri)
	}
}

func limited(remaining, reset string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-ratelimit-remaining-requests", remaining)
		w.Header().Set("x-ratelimit-reset-requests", reset)
		ok("a")(w, r)
	}
}

func TestZeroRemainingCoolsKeyBeforeAny429(t *testing.T) {
	var keys []string
	a, aHits := fake(t, func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") == "Bearer k1" {
			limited("0", "30s")(w, r) // last request this window
			return
		}
		ok("a")(w, r)
	})
	t.Setenv("RLH_1", "k1")
	t.Setenv("RLH_2", "k2")
	clk := newClock()
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL, KeyEnvs: []string{"RLH_1", "RLH_2"}}},
		config.Target{Provider: "a", Model: "m"}), clk)

	for i := 0; i < 2; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		body(t, out)
	}
	if len(keys) != 2 || keys[0] != "Bearer k1" || keys[1] != "Bearer k2" {
		t.Fatalf("key 1 reported 0 remaining, so request 2 must use key 2 with no wasted call: %v", keys)
	}
	if st := r.Providers()[0]; st.KeysCooling != 1 || !st.HasHeadroom {
		t.Fatalf("status: %+v", st)
	}
	clk.Add(31 * time.Second) // window resets
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if keys[len(keys)-1] != "Bearer k1" {
		t.Fatalf("key 1 should be back after reset: %v", keys)
	}
	_ = aHits
}

func TestSingleKeyAtZeroSkipsToNextTargetWithoutCalling(t *testing.T) {
	a, aHits := fake(t, limited("0", "20s"))
	b, _ := fake(t, ok("b"))
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), newClock())
	for i := 0; i < 3; i++ {
		out, err := r.Dispatch(context.Background(), "c", []byte(reqBody))
		if err != nil {
			t.Fatal(err)
		}
		body(t, out)
	}
	if n := atomic.LoadInt32(aHits); n != 1 {
		t.Fatalf("provider a is out of quota after one call; it was hit %d times", n)
	}
}

func Test429UsesResetHeaderWhenNoRetryAfter(t *testing.T) {
	a, aHits := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-ratelimit-reset-requests", "90s")
		w.WriteHeader(429)
	})
	b, _ := fake(t, ok("b"))
	clk := newClock()
	r := newRouter(cfgFor("priority",
		[]config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}},
		config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"}), clk)
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	clk.Add(60 * time.Second) // default 30s would have expired, 90s reset has not
	hits := atomic.LoadInt32(aHits)
	out, _ = r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if atomic.LoadInt32(aHits) != hits {
		t.Fatal("key should still be cooling for the 90s the provider asked for")
	}
	clk.Add(40 * time.Second)
	out, _ = r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	if atomic.LoadInt32(aHits) == hits {
		t.Fatal("key should be retried after the reset time")
	}
}

func TestHeadroomExposedAndExpires(t *testing.T) {
	a, _ := fake(t, limited("42", "10s"))
	clk := newClock()
	r := newRouter(cfgFor("priority", []config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}}, config.Target{Provider: "a", Model: "m"}), clk)
	if r.Providers()[0].HasHeadroom {
		t.Fatal("nothing observed yet")
	}
	out, _ := r.Dispatch(context.Background(), "c", []byte(reqBody))
	body(t, out)
	ps := r.Providers()[0]
	if !ps.HasHeadroom || ps.RemRequests != 42 || ps.RemTokens != -1 || ps.ResetInSec < 9 || ps.ResetInSec > 11 || ps.HeadroomKey != 1 {
		t.Fatalf("%+v", ps)
	}
	clk.Add(11 * time.Second)
	if r.Providers()[0].HasHeadroom {
		t.Fatal("stale headroom must not be shown after its reset time")
	}
}
