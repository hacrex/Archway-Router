package intelligence

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/capability"
	"github.com/example/archway/internal/knowledge"
	"github.com/example/archway/internal/mcp"
	"github.com/example/archway/internal/router"
)

func profile(features ...string) capability.Profile {
	m := map[string]string{}
	for _, f := range features {
		m[f] = "supported"
	}
	return capability.Profile{Effective: m, Adapter: m}
}
func route(name, policy, execution string, features ...string) router.RouteCapabilities {
	return router.RouteCapabilities{Model: name, NetworkPolicy: policy, RequireLocalSupported: true, RequireProtectedSupported: true, Targets: []router.RouteCapability{{Execution: execution, LoopbackEndpoint: execution == "local", Capabilities: profile(features...)}}}
}
func opts(task string, names ...string) Options {
	return Options{Task: task, Candidates: names, ContextBytes: 8192, AnswerTokens: 256}
}
func TestPlanPrivacyAndOrder(t *testing.T) {
	routes := map[string]router.RouteCapabilities{
		"cloud":    route("cloud", "hybrid", "cloud", "chat", "reasoning"),
		"snapshot": route("snapshot", "hybrid", "local", "chat", "reasoning"),
		"first":    route("first", "local_only", "local", "chat", "reasoning"),
		"second":   route("second", "local_only", "local", "chat", "reasoning"),
		"unknown":  route("unknown", "local_only", "local", "chat"),
		"legacy":   route("legacy", "legacy", "local", "chat", "reasoning"),
		"mixed":    route("mixed", "hybrid", "local", "chat", "reasoning"),
	}
	m := routes["mixed"]
	m.Targets = append(m.Targets, router.RouteCapability{Execution: "cloud", Capabilities: profile("chat")})
	routes["mixed"] = m
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			posts.Add(1)
			t.Error("plan sent task")
			return
		}
		if r.Header.Get("Authorization") != "Bearer scoped" || r.URL.Path != "/v1/archway/capabilities" {
			t.Error("wrong request")
		}
		name := r.URL.Query().Get("model")
		if v, ok := routes[name]; ok {
			_ = json.NewEncoder(w).Encode(v)
		} else {
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	c, e := New(srv.URL, "scoped")
	if e != nil {
		t.Fatal(e)
	}
	o := opts("reasoning", "cloud", "snapshot", "unknown", "mixed", "legacy", "first", "second", "denied")
	p, e := c.Plan(context.Background(), o)
	if e != nil || p.Selected != "first" || p.Execution != "local_only" || len(p.Candidates) != 8 || posts.Load() != 0 {
		t.Fatalf("%+v %v", p, e)
	}
	o.AllowCloud = true
	p, e = c.Plan(context.Background(), o)
	if e != nil || p.Selected != "first" || p.Candidates[3].Eligible {
		t.Fatalf("%+v %v", p, e)
	}
	o.Candidates = []string{"cloud", "snapshot"}
	p, e = c.Plan(context.Background(), o)
	if e != nil || p.Selected != "snapshot" || p.Execution != "cloud_authorized" || p.TargetClass != "all_local" {
		t.Fatalf("%+v %v", p, e)
	}
	o.AllowCloud = false
	p, e = c.Plan(context.Background(), o)
	if e == nil || p.Selected != "" {
		t.Fatal("cloud policy bypass")
	}
}
func TestCapabilityAndLimits(t *testing.T) {
	o := opts("agent", "route")
	p, e := validate(o)
	if e != nil {
		t.Fatal(e)
	}
	r := route("route", "local_only", "local", "chat", "tools")
	if !evaluate(r, o, p.Required).Eligible {
		t.Fatal("valid route rejected")
	}
	r.Targets[0].Capabilities.MaxOutputTokens = 128
	if evaluate(r, o, p.Required).Eligible {
		t.Fatal("output limit ignored")
	}
	r.Targets[0].Capabilities.MaxOutputTokens = 0
	r.Targets[0].Capabilities.ContextWindow = 4096
	if evaluate(r, o, p.Required).Eligible {
		t.Fatal("context limit ignored")
	}
	r.Targets[0].Capabilities.ContextWindow = 0
	r.Targets[0].LoopbackEndpoint = false
	if evaluate(r, o, p.Required).Eligible {
		t.Fatal("non-loopback local accepted")
	}
	for _, url := range []string{"http://localhost:1", "http://example.com:80", "http://127.0.0.1:1?x=1"} {
		if _, e = New(url, "key"); e == nil {
			t.Fatal("invalid endpoint accepted")
		}
	}
	o.Candidates = []string{"route", "route"}
	if _, e = validate(o); e == nil {
		t.Fatal("duplicate candidates accepted")
	}
}
func TestRunChatAndStructured(t *testing.T) {
	for _, scenario := range []string{"chat", "structured", "invalid", "drift", "failure", "cloud"} {
		t.Run(scenario, func(t *testing.T) {
			var gets, posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					n := gets.Add(1)
					name := r.URL.Query().Get("model")
					p := route(name, "local_only", "local", "chat", "structured_output")
					if scenario == "cloud" {
						p = route(name, "hybrid", "cloud", "chat", "structured_output")
					}
					if scenario == "drift" && n >= 2 {
						p.Targets[0].Capabilities = profile("vision")
					}
					_ = json.NewEncoder(w).Encode(p)
					return
				}
				posts.Add(1)
				if r.Header.Get("X-Archway-Require-Protected") != "1" || (scenario != "cloud" && r.Header.Get("X-Archway-Require-Local") != "1") || (scenario == "cloud" && r.Header.Get("X-Archway-Require-Local") != "") {
					t.Error("wrong gateway policy headers")
				}
				b, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(b), "private-task") || strings.Contains(string(b), "tool_calls") {
					t.Error("wrong chat request")
				}
				if scenario == "failure" {
					w.WriteHeader(503)
					return
				}
				answer := "done"
				if scenario == "structured" {
					answer = `{"ok":true}`
					if !strings.Contains(string(b), "json_object") {
						t.Error("structured mode missing")
					}
				}
				if scenario == "invalid" {
					answer = "not-json"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer}}}})
			}))
			defer srv.Close()
			c, _ := New(srv.URL, "scoped")
			task := "chat"
			if scenario == "structured" || scenario == "invalid" {
				task = "structured"
			}
			o := opts(task, "route", "backup")
			if scenario == "cloud" {
				o.AllowCloud = true
			}
			r, e := c.Run(context.Background(), o, "private-task", RunOptions{})
			switch scenario {
			case "drift":
				if e == nil || posts.Load() != 0 {
					t.Fatalf("%+v %v", r, e)
				}
			case "invalid", "failure":
				if e == nil || posts.Load() != 1 {
					t.Fatalf("%+v %v", r, e)
				}
			default:
				if e != nil || r.Chat == nil || posts.Load() != 1 || r.Plan.Selected != "route" {
					t.Fatalf("%+v %v", r, e)
				}
			}
		})
	}
}
func TestDocumentDispatch(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	key, e := knowledge.NewKey()
	if e != nil {
		t.Fatal(e)
	}
	s, e := knowledge.Open(dir, key, true)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	_, e = s.Add(knowledge.Document{Metadata: knowledge.Metadata{Name: "private-file.txt", Format: "text"}, Text: "Payment is due in 30 days."})
	if e != nil {
		t.Fatal(e)
	}
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(route("route", "local_only", "local", "chat"))
			return
		}
		posts.Add(1)
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "Payment is due in 30 days.") || strings.Contains(string(b), "private-file.txt") || r.Header.Get("X-Archway-Require-Local") != "1" {
			t.Error("incorrect private RAG dispatch")
		}
		content := `{"answer":"30 days","insufficient":false,"citations":[{"source":1,"quote":"Payment is due in 30 days."}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}}})
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "scoped")
	r, e := c.Run(context.Background(), opts("document", "route"), "payment due", RunOptions{Store: s, Limit: 5})
	if e != nil || r.Document == nil || r.Document.Insufficient || len(r.Document.Citations) != 1 || posts.Load() != 1 {
		t.Fatalf("%+v %v", r, e)
	}
	r, e = c.Run(context.Background(), opts("document", "route"), "unmatchedword", RunOptions{Store: s, Limit: 5})
	if e != nil || r.Document == nil || !r.Document.Insufficient || posts.Load() != 1 {
		t.Fatalf("abstention %+v %v", r, e)
	}
}
func TestAgentDispatchAndVisionPlan(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(route("route", "local_only", "local", "chat", "tools", "vision"))
			return
		}
		posts.Add(1)
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "tool_1") || r.Header.Get("X-Archway-Require-Local") != "1" {
			t.Error("native agent handler missing")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "scoped")
	p, e := c.Plan(context.Background(), opts("vision", "route"))
	if e != nil || p.Handler != "plan-only" {
		t.Fatalf("%+v %v", p, e)
	}
	if _, e = c.Run(context.Background(), opts("vision", "route"), "image", RunOptions{}); e == nil || posts.Load() != 0 {
		t.Fatal("vision ran unexpectedly")
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0700)
	reg := mcp.Registry{Servers: []mcp.Server{{ID: "fixture", Executable: filepath.Join(dir, "server"), SHA256: strings.Repeat("a", 64), Enabled: true, AllowedTools: []string{"echo"}, TimeoutSeconds: 5}}}
	r, e := c.Run(context.Background(), opts("agent", "route"), "task", RunOptions{Registry: reg, Agent: agent.Options{MaxTurns: 3, MaxCalls: 2, TotalBytes: 32768, Timeout: time.Second * 10, AuditDir: dir}, Approve: func(context.Context, agent.Review) (bool, error) { t.Fatal("unexpected tool call"); return false, nil }})
	if e != nil || r.Agent == nil || r.Agent.State != "completed" || posts.Load() != 1 {
		t.Fatalf("%+v %v", r, e)
	}
}
