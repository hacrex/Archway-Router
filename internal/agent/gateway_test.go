package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGatewayPreflight(t *testing.T) {
	for _, scenario := range []string{"valid", "legacy", "cloud", "unknown-tools", "tiny", "redirect", "legacy-call"} {
		t.Run(scenario, func(t *testing.T) {
			posts := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer scoped" {
					t.Error("key missing")
				}
				if r.Method == "GET" {
					policy, execution, tools := "local_only", "local", "supported"
					if scenario == "legacy" {
						policy = "legacy"
					}
					if scenario == "cloud" {
						execution = "cloud"
					}
					if scenario == "unknown-tools" {
						tools = "unknown"
					}
					caps := map[string]any{"effective": map[string]string{"chat": "supported", "tools": tools}}
					if scenario == "tiny" {
						caps["max_input_tokens"] = 10
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"model": "route", "network_policy": policy, "require_local_supported": true, "require_protected_supported": true, "targets": []any{map[string]any{"execution": execution, "loopback_endpoint": true, "capabilities": caps}}})
					return
				}
				posts++
				if r.Header.Get("X-Archway-Require-Protected") != "1" || r.Header.Get("X-Archway-Require-Local") != "1" {
					t.Error("missing request-time policy")
				}
				if scenario == "redirect" {
					http.Redirect(w, r, "/other", 302)
					return
				}
				if scenario == "legacy-call" {
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done","function_call":{"name":"x"}}}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`))
			}))
			defer s.Close()
			g, e := NewGateway(s.URL, "route", "scoped", false)
			if e != nil {
				t.Fatal(e)
			}
			r, _, e := g.complete(context.Background(), "native", []Message{{Role: "user", Content: "task"}}, nil, 128, 16384)
			if scenario == "valid" {
				if e != nil || r.Message.Content != "done" || posts != 1 {
					t.Fatalf("%+v %v %d", r, e, posts)
				}
			} else {
				if e == nil {
					t.Fatal("unsafe response accepted")
				}
				if scenario != "redirect" && scenario != "legacy-call" && posts != 0 {
					t.Fatal("sent content before preflight")
				}
			}
		})
	}
}
func TestRemoteAndBounded(t *testing.T) {
	for _, url := range []string{"http://example.com:9876", "http://localhost:9876", "http://127.0.0.1:9876?x=1"} {
		if _, e := NewGateway(url, "route", "key", false); e == nil {
			t.Fatal("unsafe URL accepted")
		}
	}
	g, e := NewGateway("http://127.0.0.1:1", "route", "key", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = g.complete(context.Background(), "json", []Message{{Role: "user", Content: strings.Repeat("x", 1024)}}, nil, 128, 1024); e == nil {
		t.Fatal("oversized payload accepted")
	}
}
