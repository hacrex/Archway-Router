package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/intelligence"
)

func TestCollaborationRealGateway(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 {
			t.Error("invalid request")
			return
		}
		content := body.Messages[1]["content"]
		if !strings.Contains(content, "private-task") || !strings.Contains(content, "private-note") {
			t.Error("context missing")
		}
		if n <= 2 && strings.Contains(content, "untrusted_model_outputs") {
			t.Error("contributors received prior output")
		}
		if n == 3 && (!strings.Contains(content, "answer-one") || !strings.Contains(content, "answer-two")) {
			t.Error("review missing answers")
		}
		answer := []string{"answer-one", "answer-two", "review"}[n-1]
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer}}}})
	}))
	defer upstream.Close()
	cfg := &config.Config{Providers: []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: upstream.URL}}, ModelCapabilities: map[string]config.ModelCapabilities{}}
	for _, name := range []string{"a", "b", "r", "denied"} {
		cfg.Combos = append(cfg.Combos, config.Combo{Name: name, Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: name}}})
		cfg.ModelCapabilities["p/"+name] = config.ModelCapabilities{Features: map[string]string{"chat": config.Supported}, ContextWindow: 16384}
	}
	e := setupWithConfig(t, cfg)
	token, _, err := e.keys.CreateScoped("privacy", []string{"a", "b", "r"}, nil, "local_only")
	if err != nil {
		t.Fatal(err)
	}
	c, err := intelligence.New(e.srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := intelligence.CollaborationOptions{Task: "chat", Participants: []string{"a", "b"}, Reviewer: "denied", ContextBytes: 4096, AnswerTokens: 256, MaxRequests: 4, TotalBytes: 16384, TotalOutputTokens: 1024, Timeout: 10 * time.Second, AuditDir: dir}
	b := intelligence.ContextBundle{Memory: []string{"private-note"}, MemoryLocalOnly: true}
	approvals := 0
	approve := func(_ context.Context, r intelligence.CollaborationReview) (bool, error) {
		approvals++
		if r.Execution != "local_only" {
			t.Error("not protected local")
		}
		return true, nil
	}
	if _, err = c.Collaborate(context.Background(), o, "private-task", b, approve); err == nil || calls.Load() != 0 || approvals != 0 {
		t.Fatal("unauthorized reviewer did not prevent generation")
	}
	o.Reviewer = "r"
	res, err := c.Collaborate(context.Background(), o, "private-task", b, approve)
	if err != nil || res.State != "completed" || len(res.Outputs) != 3 || approvals != 3 || calls.Load() != 3 {
		t.Fatalf("%+v %v calls=%d", res, err, calls.Load())
	}
}
