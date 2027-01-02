package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/intelligence"
)

// Exercise the new client against the real Go gateway, not just a fake
// capabilities handler. The upstream is a local simulated provider.
func TestIntelligenceRealGateway(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "private-test") || !strings.Contains(string(body), "\"model\":\"supported\"") {
			t.Error("unexpected upstream request")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "verified fixture"}}}})
	}))
	defer upstream.Close()
	env := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: upstream.URL}},
		Combos: []config.Combo{
			{Name: "unknown", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "unknown"}}},
			{Name: "allowed", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "supported"}}},
			{Name: "denied", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "supported"}}},
			{Name: "tiny", Strategy: "priority", TrimTokens: 10, Targets: []config.Target{{Provider: "p", Model: "supported"}}},
		},
		ModelCapabilities: map[string]config.ModelCapabilities{"p/supported": {Features: map[string]string{"chat": config.Supported}, ContextWindow: 16384}},
	})
	token, _, err := env.keys.CreateScoped("private", []string{"allowed", "unknown", "tiny"}, nil, "local_only")
	if err != nil {
		t.Fatal(err)
	}
	c, err := intelligence.New(env.srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	o := intelligence.Options{Task: "chat", Candidates: []string{"denied", "unknown", "allowed"}, ContextBytes: 4096, AnswerTokens: 256}
	plan, err := c.Plan(context.Background(), o)
	if err != nil || plan.Selected != "allowed" || calls.Load() != 0 || plan.Candidates[0].Eligible || plan.Candidates[1].Eligible {
		t.Fatalf("%+v %v calls=%d", plan, err, calls.Load())
	}
	res, err := c.Run(context.Background(), o, "private-test", intelligence.RunOptions{})
	if err != nil || res.Chat == nil || res.Chat.Answer != "verified fixture" || calls.Load() != 1 {
		t.Fatalf("%+v %v calls=%d", res, err, calls.Load())
	}
	o.Candidates = []string{"tiny", "allowed"}
	if _, err = c.Run(context.Background(), o, "private-test", intelligence.RunOptions{}); err == nil || calls.Load() != 1 {
		t.Fatal("trim cap or no retry rule bypassed", err, calls.Load())
	}
}
