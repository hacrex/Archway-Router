package intelligence

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/knowledge"
	"github.com/example/archway/internal/router"
)

func collabOpts(t *testing.T) CollaborationOptions {
	t.Helper()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	return CollaborationOptions{Task: "chat", Participants: []string{"a", "b"}, ContextBytes: 8192, AnswerTokens: 256, MaxRequests: 6, TotalBytes: 65536, TotalOutputTokens: 4096, Timeout: 10 * time.Second, AuditDir: dir}
}
func localCollabRoute(name string) router.RouteCapabilities {
	return route(name, "local_only", "local", "chat", "reasoning")
}
func TestCompareReviewSynthesize(t *testing.T) {
	o := collabOpts(t)
	o.Reviewer = "r"
	o.Synthesizer = "s"
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	key, e := knowledge.NewKey()
	if e != nil {
		t.Fatal(e)
	}
	store, e := knowledge.Open(dir, key, true)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	_, e = store.Add(knowledge.Document{Metadata: knowledge.Metadata{Name: "secret-filename.txt", Format: "text"}, Text: "Payment policy: 30 days."})
	if e != nil {
		t.Fatal(e)
	}
	b, e := LoadContext(context.Background(), store, "payment", 3, []string{"secret-memory"}, true)
	if e != nil {
		t.Fatal(e)
	}
	if len(b.Excerpts) != 1 {
		t.Fatal("missing context")
	}
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(localCollabRoute(r.URL.Query().Get("model")))
			return
		}
		n := posts.Add(1)
		if r.Header.Get("X-Archway-Require-Protected") != "1" || r.Header.Get("X-Archway-Require-Local") != "1" {
			t.Error("missing private guard")
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "secret-filename") || !strings.Contains(string(raw), "secret-memory") || !strings.Contains(string(raw), "Payment policy: 30 days.") {
			t.Error("wrong context payload")
		}
		var payload struct {
			Model    string              `json:"model"`
			Messages []map[string]string `json:"messages"`
		}
		if json.Unmarshal(raw, &payload) != nil || len(payload.Messages) != 2 {
			t.Error("invalid body")
			return
		}
		var task struct {
			Prior []priorOutput `json:"untrusted_model_outputs"`
		}
		if json.Unmarshal([]byte(payload.Messages[1]["content"]), &task) != nil {
			t.Error("invalid user data")
		}
		expected := []string{"a", "b", "r", "s"}[n-1]
		if payload.Model != expected {
			t.Error("unexpected route")
		}
		if n <= 2 && len(task.Prior) != 0 {
			t.Error("independent participant got other answers")
		}
		if n == 3 && (len(task.Prior) != 2 || task.Prior[0].Text != "response-a" || task.Prior[1].Text != "response-b") {
			t.Error("review context missing")
		}
		if n == 4 && (len(task.Prior) != 3 || task.Prior[2].Text != "response-r") {
			t.Error("synthesis missing review")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "response-" + expected}}}})
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "scoped")
	approvals := 0
	result, e := c.Collaborate(context.Background(), o, "payment question", b, func(_ context.Context, r CollaborationReview) (bool, error) {
		approvals++
		if int(posts.Load()) != approvals-1 || !r.ContainsContext || (approvals <= 2 && r.ContainsModelOutputs) || (approvals > 2 && !r.ContainsModelOutputs) || !strings.Contains(string(r.Payload), "secret-memory") {
			t.Fatal("review did not precede exact data sharing")
		}
		// Mutating the preview slice must not modify the actual approved request.
		if approvals == 1 {
			r.Payload[0] = 'X'
		}
		return true, nil
	})
	if e != nil || result.State != "completed" || result.Requests != 4 || approvals != 4 || len(result.Outputs) != 4 || len(result.Sources) != 1 || result.RequestedOutputTokens != 1024 || result.Outputs[3].Answer != "response-s" {
		t.Fatalf("%+v %v", result, e)
	}
	audit, e := os.ReadFile(filepath.Join(o.AuditDir, result.AuditID))
	if e != nil || strings.Contains(string(audit), "secret-") || strings.Contains(string(audit), "response-a") || strings.Contains(string(audit), "payment question") || !strings.Contains(string(audit), "request_approved") {
		t.Fatalf("audit stored content: %s %v", audit, e)
	}
}
func TestCloudDisclosurePreflight(t *testing.T) {
	for _, scenario := range []string{"no_cloud", "context", "memory_local", "cross_output", "eligible", "invalid_flag"} {
		t.Run(scenario, func(t *testing.T) {
			o := collabOpts(t)
			o.AllowCloud = true
			o.Reviewer = "r"
			b := ContextBundle{Memory: []string{"private-note"}}
			switch scenario {
			case "no_cloud":
				o.AllowCloud = false
				b = ContextBundle{}
			case "context":
				o.AllowCloudCollaboration = true
			case "memory_local":
				b.MemoryLocalOnly = true
				o.AllowCloudContext = true
				o.AllowCloudCollaboration = true
			case "cross_output":
				o.AllowCloudContext = true
			case "eligible":
				o.AllowCloudContext = true
				o.AllowCloudCollaboration = true
			case "invalid_flag":
				o.AllowCloud = false
				o.AllowCloudContext = true
			}
			var posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					name := r.URL.Query().Get("model")
					_ = json.NewEncoder(w).Encode(route(name, "hybrid", "cloud", "chat"))
					return
				}
				posts.Add(1)
				if r.Header.Get("X-Archway-Require-Protected") != "1" || r.Header.Get("X-Archway-Require-Local") != "" {
					t.Error("incorrect cloud headers")
				}
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
			}))
			defer srv.Close()
			c, _ := New(srv.URL, "key")
			reviews := 0
			res, e := c.Collaborate(context.Background(), o, "task", b, func(_ context.Context, r CollaborationReview) (bool, error) {
				reviews++
				if r.Execution != "cloud_authorized" {
					t.Error("missing cloud label")
				}
				return true, nil
			})
			if scenario == "eligible" {
				if e != nil || res.State != "completed" || posts.Load() != 3 || reviews != 3 {
					t.Fatalf("%+v %v", res, e)
				}
			} else if e == nil || posts.Load() != 0 || reviews != 0 {
				t.Fatalf("unapproved disclosure: %+v %v", res, e)
			}
		})
	}
}
func TestStopsAndBudgets(t *testing.T) {
	for _, scenario := range []string{"denied", "budget", "drift", "invalid_reply", "unavailable", "duplicate", "token_budget", "request_budget", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			o := collabOpts(t)
			switch scenario {
			case "budget":
				o.ContextBytes = 1024
				o.TotalBytes = 1024
			case "duplicate":
				o.Reviewer = "a"
			case "token_budget":
				o.TotalOutputTokens = 300
			case "request_budget":
				o.MaxRequests = 2
				o.Reviewer = "r"
			}
			var posts atomic.Int32
			var drift atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					name := r.URL.Query().Get("model")
					if scenario == "unavailable" && name == "b" {
						w.WriteHeader(403)
						return
					}
					p := localCollabRoute(name)
					if drift.Load() {
						p.Targets[0].Capabilities = profile("vision")
					}
					_ = json.NewEncoder(w).Encode(p)
					return
				}
				posts.Add(1)
				if scenario == "invalid_reply" {
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{}]}}]}`))
					return
				}
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
			}))
			defer srv.Close()
			c, _ := New(srv.URL, "key")
			reviews := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res, e := c.Collaborate(ctx, o, "task", ContextBundle{}, func(_ context.Context, _ CollaborationReview) (bool, error) {
				reviews++
				if scenario == "drift" {
					drift.Store(true)
				}
				if scenario == "cancel" {
					cancel()
				}
				return !(scenario == "denied" && reviews == 2), nil
			})
			switch scenario {
			case "denied":
				if e != nil || res.State != "denied" || posts.Load() != 1 || len(res.Outputs) != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			case "budget":
				if e != nil || res.State != "budget_exhausted" || posts.Load() != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			case "invalid_reply":
				if e == nil || posts.Load() != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			default:
				if e == nil || posts.Load() != 0 {
					t.Fatalf("%+v %v", res, e)
				}
			}
		})
	}
}
func TestContextNoEvidence(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	key, _ := knowledge.NewKey()
	s, e := knowledge.Open(dir, key, true)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = LoadContext(context.Background(), s, "missing", 2, nil, false); e == nil {
		t.Fatal("silent context fallback")
	}
	if _, e = LoadContext(context.Background(), nil, "task", 3, []string{strings.Repeat("x", 513)}, false); e == nil {
		t.Fatal("oversized memory accepted")
	}
}
func TestContextualSingle(t *testing.T) {
	o := collabOpts(t)
	o.Single = true
	o.Participants = []string{"a"}
	o.MaxRequests = 1
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(localCollabRoute("a"))
			return
		}
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "reviewed-note") {
			t.Error("memory missing")
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"contextual answer"}}]}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "key")
	approve := func(context.Context, CollaborationReview) (bool, error) { return true, nil }
	if _, e := c.Collaborate(context.Background(), o, "task", ContextBundle{}, approve); e == nil || calls.Load() != 0 {
		t.Fatal("contextual mode accepted empty context")
	}
	b := ContextBundle{Memory: []string{"reviewed-note"}}
	r, e := c.Collaborate(context.Background(), o, "task", b, approve)
	if e != nil || r.State != "completed" || len(r.Outputs) != 1 || calls.Load() != 1 {
		t.Fatalf("%+v %v", r, e)
	}
}
