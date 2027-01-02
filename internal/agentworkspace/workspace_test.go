package agentworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/mcp"
)

func fixture(t *testing.T) (*Store, string, string, Profile, mcp.Registry) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, key, true)
	if err != nil {
		t.Fatal(err)
	}
	p := Profile{Name: "ops", Instructions: "private-instruction", Gateway: "http://127.0.0.1:8787", Model: "route", Execution: "local", Mode: "json", Tools: []ToolRef{{"fixture", "echo"}}, Memory: []string{"private-memory"}, MaxTurns: 4, MaxCalls: 2, AnswerTokens: 256, ContextBytes: 16384, TotalBytes: 65536, TimeoutSeconds: 10}
	r := mcp.Registry{Servers: []mcp.Server{{ID: "fixture", Executable: filepath.Join(t.TempDir(), "server"), SHA256: strings.Repeat("a", 64), Enabled: true, AllowedTools: []string{"echo", "other"}, TimeoutSeconds: 5}}}
	if err = s.PutProfile(p); err != nil {
		t.Fatal(err)
	}
	if err = s.PutWorkflow(Workflow{Name: "two", Steps: []string{"private-stage-one", "private-stage-two"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateJob("job", "ops", "two", r); err != nil {
		t.Fatal(err)
	}
	return s, dir, key, p, r
}
func approved(context.Context, Preview) (bool, error)          { return true, nil }
func toolApproved(context.Context, agent.Review) (bool, error) { return true, nil }
func TestEncryptedResume(t *testing.T) {
	s, dir, key, _, r := fixture(t)
	var runs int
	runner := func(_ context.Context, _ *agent.Gateway, reg mcp.Registry, task string, o agent.Options, _ agent.Approver) (agent.Result, error) {
		runs++
		if o.Instructions != "private-instruction" || len(reg.Servers) != 1 || len(reg.Servers[0].AllowedTools) != 1 || reg.Servers[0].AllowedTools[0] != "echo" || !strings.Contains(task, "private-memory") {
			t.Fatal("profile isolation or context missing")
		}
		// Read the encrypted checkpoint from disk during execution.
		raw, e := boundedRead(filepath.Join(dir, filename), maxRecord)
		if e != nil {
			t.Fatal(e)
		}
		n := s.aead.NonceSize()
		plain, e := s.aead.Open(nil, raw[:n], raw[n:], []byte(aad))
		if e != nil {
			t.Fatal(e)
		}
		var st state
		if e = json.Unmarshal(plain, &st); e != nil {
			t.Fatal(e)
		}
		if st.Jobs["job"].Stages[runs-1].State != "running" {
			t.Fatal("intent not durably stored before runner")
		}
		if runs == 2 && !strings.Contains(task, "private-answer-one") {
			t.Fatal("prior result not included")
		}
		return agent.Result{State: "completed", Answer: []string{"private-answer-one", "private-answer-two"}[runs-1], Turns: 1, AuditID: "agent-fixture.jsonl"}, nil
	}
	j, e := s.runNext(context.Background(), "job", r, "scoped", dir, false, false, approved, toolApproved, runner)
	if e != nil || j.Next != 1 || j.Stages[0].State != "completed" {
		t.Fatalf("%+v %v", j, e)
	}
	s.Close()
	raw, e := os.ReadFile(filepath.Join(dir, filename))
	if e != nil || strings.Contains(string(raw), "private-") {
		t.Fatal("plaintext leaked")
	}
	wrong, _ := NewKey()
	if w, e := Open(dir, wrong, false); e == nil {
		w.Close()
		t.Fatal("wrong key accepted")
	}
	s, e = Open(dir, key, false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	j, e = s.runNext(context.Background(), "job", r, "scoped", dir, false, false, approved, toolApproved, runner)
	if e != nil || j.Next != 2 || runs != 2 {
		t.Fatalf("%+v %v", j, e)
	}
	if _, e = s.runNext(context.Background(), "job", r, "scoped", dir, false, false, approved, toolApproved, runner); e == nil {
		t.Fatal("completed job replayed")
	}
}
func TestInterruptedAndReconcile(t *testing.T) {
	s, dir, key, _, r := fixture(t)
	// Simulate an interruption after durable intent and before outcome.
	j, _ := s.Job("job")
	j.Stages[0].State = "running"
	s.state.Jobs[j.ID] = j
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, e := Open(dir, key, false)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	never := func(context.Context, *agent.Gateway, mcp.Registry, string, agent.Options, agent.Approver) (agent.Result, error) {
		t.Fatal("replayed interrupted action")
		return agent.Result{}, nil
	}
	if _, e = s.runNext(context.Background(), "job", r, "scoped", dir, false, false, approved, toolApproved, never); e == nil {
		t.Fatal("interrupted stage accepted")
	}
	j, e = s.Resolve("job", "operator checked outcome")
	if e != nil || j.Next != 1 || j.Stages[0].State != "operator_resolved" {
		t.Fatalf("%+v %v", j, e)
	}
	if _, e = s.Resolve("job", "do not skip pending"); e == nil {
		t.Fatal("resolved pending stage")
	}
}
func TestBlockedAndDrift(t *testing.T) {
	for _, mode := range []string{"profile", "registry", "deny", "failed", "cloud"} {
		t.Run(mode, func(t *testing.T) {
			s, dir, _, p, r := fixture(t)
			defer s.Close()
			runs := 0
			runner := func(context.Context, *agent.Gateway, mcp.Registry, string, agent.Options, agent.Approver) (agent.Result, error) {
				runs++
				return agent.Result{State: "failed", Calls: 1}, errors.New("uncertain action")
			}
			review := approved
			cloud := false
			switch mode {
			case "profile":
				p.Instructions = "changed"
				if e := s.PutProfile(p); e != nil {
					t.Fatal(e)
				}
			case "registry":
				r.Servers[0].SHA256 = strings.Repeat("b", 64)
			case "deny":
				review = func(context.Context, Preview) (bool, error) { return false, nil }
			case "cloud":
				cloud = true
			}
			j, e := s.runNext(context.Background(), "job", r, "scoped", dir, cloud, false, review, toolApproved, runner)
			if mode == "failed" {
				if runs != 1 || e == nil || j.Stages[0].State != "blocked" {
					t.Fatalf("%+v %v", j, e)
				}
				if _, e = s.runNext(context.Background(), "job", r, "scoped", dir, false, false, approved, toolApproved, runner); e == nil || runs != 1 {
					t.Fatal("blocked stage retried")
				}
			} else if runs != 0 || j.Stages[0].State != "pending" || (mode != "deny" && e == nil) || (mode == "deny" && e != nil) {
				t.Fatalf("%+v %v", j, e)
			}
		})
	}
}
func TestTamperAndMemory(t *testing.T) {
	s, dir, key, _, _ := fixture(t)
	if e := s.AddMemory("ops", "new note"); e != nil {
		t.Fatal(e)
	}
	p, e := s.Profile("ops")
	if e != nil || len(p.Memory) != 2 {
		t.Fatal("memory not saved")
	}
	if e = s.ClearMemory("ops"); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete("workflow", "two"); e != nil {
		t.Fatal(e)
	}
	j, e := s.Job("job")
	if e != nil || len(j.Stages) != 2 {
		t.Fatal("workflow snapshot lost")
	}
	s.Close()
	path := filepath.Join(dir, filename)
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	b[len(b)-1] ^= 1
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	if s, e = Open(dir, key, false); e == nil {
		s.Close()
		t.Fatal("tampered record accepted")
	}
}
func TestCloudConsentAndRevokedTool(t *testing.T) {
	s, dir, _, p, r := fixture(t)
	defer s.Close()
	p.Name = "cloud"
	p.Execution = "cloud"
	if e := s.PutProfile(p); e != nil {
		t.Fatal(e)
	}
	if _, e := s.CreateJob("cloud-job", "cloud", "two", r); e != nil {
		t.Fatal(e)
	}
	count := 0
	runner := func(context.Context, *agent.Gateway, mcp.Registry, string, agent.Options, agent.Approver) (agent.Result, error) {
		count++
		return agent.Result{State: "completed", Answer: "prior"}, nil
	}
	if _, e := s.runNext(context.Background(), "cloud-job", r, "key", dir, false, false, approved, toolApproved, runner); e == nil || count != 0 {
		t.Fatal("cloud consent bypass")
	}
	if _, e := s.runNext(context.Background(), "cloud-job", r, "key", dir, true, false, approved, toolApproved, runner); e != nil || count != 1 {
		t.Fatal(e)
	}
	if _, e := s.runNext(context.Background(), "cloud-job", r, "key", dir, true, false, approved, toolApproved, runner); e == nil || count != 1 {
		t.Fatal("prior result disclosure bypass")
	}
	r.Servers[0].AllowedTools = []string{"other"}
	if _, e := s.runNext(context.Background(), "cloud-job", r, "key", dir, true, true, approved, toolApproved, runner); e == nil || count != 1 {
		t.Fatal("revoked tool accepted")
	}
}
func TestActualAgentGateway(t *testing.T) {
	s, dir, _, p, r := fixture(t)
	defer s.Close()
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "GET" {
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "route", "network_policy": "local_only", "require_local_supported": true, "require_protected_supported": true, "targets": []any{map[string]any{"execution": "local", "loopback_endpoint": true, "capabilities": map[string]any{"effective": map[string]string{"chat": "supported"}}}}})
			return
		}
		posts++
		body, _ := io.ReadAll(req.Body)
		if req.Header.Get("X-Archway-Require-Protected") != "1" || req.Header.Get("X-Archway-Require-Local") != "1" || !strings.Contains(string(body), "private-instruction") || !strings.Contains(string(body), "private-memory") {
			t.Error("profile context or gateway guard missing")
		}
		if posts == 2 && !strings.Contains(string(body), "first-answer") {
			t.Error("prior stage missing")
		}
		answer := "first-answer"
		if posts == 2 {
			answer = "second-answer"
		}
		decision, _ := json.Marshal(map[string]string{"action": "answer", "answer": answer})
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": string(decision)}}}})
	}))
	defer server.Close()
	p.Name = "actual"
	p.Gateway = server.URL
	if e := s.PutProfile(p); e != nil {
		t.Fatal(e)
	}
	if _, e := s.CreateJob("actual", "actual", "two", r); e != nil {
		t.Fatal(e)
	}
	for i := 1; i <= 2; i++ {
		j, e := s.RunNext(context.Background(), "actual", r, "scoped", dir, false, false, approved, func(context.Context, agent.Review) (bool, error) {
			t.Fatal("unexpected tool proposal")
			return false, nil
		})
		if e != nil || j.Next != i {
			t.Fatalf("%+v %v", j, e)
		}
	}
	if posts != 2 {
		t.Fatal("wrong number of model requests")
	}
}
