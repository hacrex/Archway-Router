package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/config"
)

func TestCapabilityFallbackBeforeDispatch(t *testing.T) {
	a, ah := fake(t, ok("a"))
	b, bh := fake(t, ok("b"))
	cfg := cfgFor("priority", []config.Provider{{Name: "a", Type: "openai", BaseURL: a.URL}, {Name: "b", Type: "openai", BaseURL: b.URL}}, config.Target{Provider: "a", Model: "m"}, config.Target{Provider: "b", Model: "m"})
	cfg.ModelCapabilities = map[string]config.ModelCapabilities{
		"a/m": {Features: map[string]string{"tools": config.Unsupported}},
		"b/m": {Features: map[string]string{"chat": config.Supported, "tools": config.Supported}, MaxOutputTokens: 10},
	}
	r := newRouter(cfg, newClock())
	req := []byte(`{"model":"c","tools":[{"type":"function"}],"messages":[],"max_tokens":10}`)
	out, err := r.Dispatch(context.Background(), "c", req)
	if err != nil {
		t.Fatal(err)
	}
	body(t, out)
	if out.Target.Provider != "b" || atomic.LoadInt32(ah) != 0 || atomic.LoadInt32(bh) != 1 {
		t.Fatal("capability skip did not happen before network")
	}
	if r.BreakerState("a") != "closed" {
		t.Fatal("capability skip mutated health")
	}
	if _, err := r.Dispatch(context.Background(), "c", []byte(`{"model":"c","tools":[{}],"max_tokens":11}`)); !errors.Is(err, ErrCapability) {
		t.Fatalf("expected capability error: %v", err)
	}
	if atomic.LoadInt32(bh) != 1 {
		t.Fatal("limit exceeded reached provider")
	}
	cfg.RequireKnownCapabilities = true
	r.Reload(cfg)
	if _, err := r.Dispatch(context.Background(), "a/m", []byte(reqBody)); !errors.Is(err, ErrCapability) {
		t.Fatalf("unknown allowed: %v", err)
	}
	if out, err := r.Dispatch(context.Background(), "b/m", req); err != nil {
		t.Fatal(err)
	} else {
		body(t, out)
	}
}
func TestNativeGeminiCannotBeEnabledByMetadata(t *testing.T) {
	a, hits := fake(t, ok("gemini"))
	cfg := cfgFor("priority", []config.Provider{{Name: "g", Type: "gemini", BaseURL: a.URL}}, config.Target{Provider: "g", Model: "m"})
	cfg.ModelCapabilities = map[string]config.ModelCapabilities{"g/m": {Features: map[string]string{"streaming": config.Supported, "embeddings": config.Supported}}}
	r := newRouter(cfg, newClock())
	for _, p := range []Payload{{Kind: adapter.KindOpenAI, Body: []byte(`{"model":"c","stream":true}`)}, {Kind: adapter.KindEmbeddings, Body: []byte(`{"model":"c","input":"x"}`)}} {
		if _, err := r.DispatchPayload(context.Background(), "c", p); !errors.Is(err, ErrCapability) {
			t.Fatalf("%v", err)
		}
	}
	if atomic.LoadInt32(hits) != 0 {
		t.Fatal("unsupported request dispatched")
	}
}
func TestModelCatalogAndRouteMetadata(t *testing.T) {
	up, hits := fake(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"m"},{"id":"other"}]}`)
	})
	cfg := cfgFor("priority", []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: up.URL}}, config.Target{Provider: "p", Model: "m"})
	cfg.ModelCapabilities = map[string]config.ModelCapabilities{"p/m": {Features: map[string]string{"chat": config.Supported}, ContextWindow: 123}}
	cfg.Pricing = map[string]config.Price{"p/m": {Free: true}}
	cfg.Aliases = map[string]string{"alias": "c"}
	r := newRouter(cfg, newClock())
	desc, ok := r.DescribeRoute("alias")
	if !ok || len(desc.Targets) != 1 || desc.Targets[0].Capabilities.ContextWindow != 123 || atomic.LoadInt32(hits) != 0 {
		t.Fatalf("%+v", desc)
	}
	list, e := r.ModelCatalog(context.Background(), "p")
	if e != nil || len(list) != 2 || list[0].Execution != "local" || !list[0].LoopbackEndpoint || list[0].PriceState != config.PriceFree || list[1].Capabilities.Effective["chat"] != config.Unknown {
		t.Fatalf("%+v %v", list, e)
	}
}
