package router

import (
	"context"
	"errors"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/egress"
	"sync/atomic"
	"testing"
)

func TestLocalPolicyAndKeyScopeNeverCloudFallback(t *testing.T) {
	local, lh := fake(t, status(500))
	cloud, ch := fake(t, ok("cloud"))
	cfg := cfgFor("priority", []config.Provider{{Name: "local", Type: "openai", Execution: "local", BaseURL: local.URL}, {Name: "cloud", Type: "openai", Execution: "cloud", BaseURL: cloud.URL}}, config.Target{Provider: "local", Model: "m"}, config.Target{Provider: "cloud", Model: "m"})
	cfg.NetworkPolicy = egress.LocalOnly
	r := newRouter(cfg, newClock())
	if _, err := r.Dispatch(context.Background(), "c", []byte(reqBody)); err == nil {
		t.Fatal("fallback unexpectedly succeeded")
	}
	if atomic.LoadInt32(lh) == 0 || atomic.LoadInt32(ch) != 0 {
		t.Fatalf("local %d, cloud %d", *lh, *ch)
	}
	if _, err := r.Dispatch(context.Background(), "cloud/m", []byte(reqBody)); !errors.Is(err, egress.ErrDenied) {
		t.Fatalf("%v", err)
	}
	cfg.NetworkPolicy = egress.Legacy
	r = newRouter(cfg, newClock())
	k := &auth.Key{ID: "k", NetworkPolicy: egress.LocalOnly}
	if _, err := r.DispatchPayload(context.Background(), "cloud/m", Payload{Body: []byte(reqBody), ClientKey: k}); !errors.Is(err, egress.ErrDenied) {
		t.Fatalf("%v", err)
	}
	k = &auth.Key{ID: "k", AllowedProviders: []string{"local"}}
	if _, err := r.DispatchPayload(context.Background(), "cloud/m", Payload{Body: []byte(reqBody), ClientKey: k}); !errors.Is(err, egress.ErrDenied) {
		t.Fatalf("%v", err)
	}
	if atomic.LoadInt32(ch) != 0 {
		t.Fatal("cloud contacted")
	}
}
func TestReloadDoesNotMoveCredentialsToOldEndpoint(t *testing.T) {
	cfg := cfgFor("priority", []config.Provider{{Name: "p", Type: "openai", BaseURL: "http://127.0.0.1:1", StaticKeys: []string{"old"}}}, config.Target{Provider: "p", Model: "m"})
	r := newRouter(cfg, newClock())
	old := r.prov("p")
	cfg.Providers[0].BaseURL = "http://127.0.0.1:2"
	cfg.Providers[0].StaticKeys = []string{"new"}
	r.Reload(cfg)
	_, key, _ := old.Keys.Pick()
	if key != "old" {
		t.Fatalf("old endpoint got %q", key)
	}
	_, key, _ = r.prov("p").Keys.Pick()
	if key != "new" {
		t.Fatalf("new endpoint got %q", key)
	}
}
