package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/example/archway/internal/mcp"
)

func registry(t *testing.T) mcp.Registry {
	return mcp.Registry{Servers: []mcp.Server{{ID: "fixture", Executable: filepath.Join(t.TempDir(), "trusted"), SHA256: strings.Repeat("a", 64), Enabled: true, AllowedTools: []string{"echo"}, TimeoutSeconds: 5}}}
}
func opts(t *testing.T) Options {
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	return Options{Mode: "native", MaxTurns: 4, MaxCalls: 2, AnswerTokens: 256, ContextBytes: 16384, TotalBytes: 65536, Timeout: 5 * time.Second, AuditDir: d}
}
func callReply(name, id string) Reply {
	c := Call{ID: id, Type: "function"}
	c.Function.Name = name
	c.Function.Arguments = `{"text":"private-value"}`
	return Reply{Message: Message{Role: "assistant", ToolCalls: []Call{c}}, Finish: "tool_calls"}
}
func answerReply() Reply {
	return Reply{Message: Message{Role: "assistant", Content: "done"}, Finish: "stop"}
}
func TestNativeLoop(t *testing.T) {
	turns, execs, reviews := 0, 0, 0
	o := opts(t)
	complete := func(_ context.Context, _ string, m []Message, d []Definition, _, _ int) (Reply, int, error) {
		turns++
		if len(d) != 1 || d[0].Function.Name != "tool_1" || strings.Contains(d[0].Function.Description, "trusted") {
			t.Fatal("catalog disclosure")
		}
		if turns == 1 {
			return callReply("tool_1", "call_1"), 100, nil
		}
		if len(m) != 4 || m[3].Role != "tool" || m[3].ToolCallID != "call_1" || !strings.Contains(m[3].Content, "private-result") {
			t.Fatalf("bad continuation: %+v", m)
		}
		return answerReply(), 120, nil
	}
	execute := func(_ context.Context, s mcp.Server, op, tool string, args json.RawMessage, digest, dir string) (mcp.Result, error) {
		execs++
		p, e := mcp.MakePlan(s, op, tool, args)
		if e != nil || p.Digest != digest || tool != "echo" || reviews != 1 || dir != o.AuditDir {
			t.Fatal("unapproved or wrong execution")
		}
		return mcp.Result{Output: json.RawMessage(`{"content":[{"type":"text","text":"private-result"}]}`), AuditID: "mcp-test.jsonl"}, nil
	}
	approve := func(_ context.Context, r Review) (bool, error) {
		reviews++
		if reviews == 1 && (r.Proposal == nil || r.Proposal.Tool != "echo" || !strings.Contains(string(r.Proposal.Arguments), "private-value")) {
			t.Fatal("bad proposal")
		}
		if reviews == 2 && !strings.Contains(string(r.Output), "private-result") {
			t.Fatal("bad disclosure review")
		}
		return true, nil
	}
	res, e := run(context.Background(), complete, false, registry(t), "private-task", o, approve, execute)
	if e != nil || res.State != "completed" || res.Answer != "done" || res.Turns != 2 || res.Calls != 1 || res.RequestBytes != 220 || execs != 1 || reviews != 2 {
		t.Fatalf("result=%+v err=%v", res, e)
	}
	audit, e := os.ReadFile(filepath.Join(o.AuditDir, res.AuditID))
	if e != nil || strings.Contains(string(audit), "private-") || !strings.Contains(string(audit), "result_share_approved") {
		t.Fatalf("bad audit %s %v", audit, e)
	}
}
func TestStopBeforeExecution(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reply   Reply
		cloud   bool
		mutate  func(*Options)
		want    string
		wantErr bool
	}{
		{"denied", callReply("tool_1", "c"), false, nil, "denied", false},
		{"unknown", callReply("unknown", "c"), false, nil, "failed", true},
		{"budget", callReply("tool_1", "c"), false, func(o *Options) { o.MaxCalls = 0 }, "tool_or_turn_budget", false},
		{"last-turn", callReply("tool_1", "c"), false, func(o *Options) { o.MaxTurns = 1 }, "tool_or_turn_budget", false},
		{"cloud-output", callReply("tool_1", "c"), true, nil, "cloud_tool_output_not_consented", false},
		{"multiple", func() Reply {
			r := callReply("tool_1", "c")
			r.Message.ToolCalls = append(r.Message.ToolCalls, r.Message.ToolCalls[0])
			return r
		}(), false, nil, "failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := opts(t)
			if tc.mutate != nil {
				tc.mutate(&o)
			}
			res, e := run(context.Background(), func(context.Context, string, []Message, []Definition, int, int) (Reply, int, error) {
				return tc.reply, 100, nil
			}, tc.cloud, registry(t), "task", o, func(context.Context, Review) (bool, error) { return false, nil }, func(context.Context, mcp.Server, string, string, json.RawMessage, string, string) (mcp.Result, error) {
				t.Fatal("unexpected tool execution")
				return mcp.Result{}, nil
			})
			if (e != nil) != tc.wantErr || res.State != tc.want || res.Calls != 0 {
				t.Fatalf("%+v %v", res, e)
			}
		})
	}
}
func TestJSONModeDisclosureAndErrors(t *testing.T) {
	for _, scenario := range []string{"denied share", "success", "tool error", "oversized", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			o := opts(t)
			o.Mode = "json"
			o.AllowCloudOutput = true
			turns, execs := 0, 0
			complete := func(_ context.Context, _ string, m []Message, _ []Definition, _, _ int) (Reply, int, error) {
				turns++
				content := `{"action":"call","tool":"tool_1","arguments":{"text":"x"}}`
				if scenario == "malformed" {
					content += " {}"
				}
				if turns == 2 {
					if !strings.Contains(m[len(m)-1].Content, "untrusted_tool_result") {
						t.Fatal("missing result wrapper")
					}
					content = `{"action":"answer","answer":"done"}`
				}
				return Reply{Message: Message{Role: "assistant", Content: content}, Finish: "stop"}, 100, nil
			}
			execute := func(context.Context, mcp.Server, string, string, json.RawMessage, string, string) (mcp.Result, error) {
				execs++
				if scenario == "tool error" {
					return mcp.Result{AuditID: "mcp-fail"}, errors.New("failed")
				}
				r := json.RawMessage(`{"content":[]}`)
				if scenario == "oversized" {
					r = json.RawMessage(`"` + strings.Repeat("x", 8192) + `"`)
				}
				return mcp.Result{Output: r}, nil
			}
			approve := func(_ context.Context, r Review) (bool, error) {
				if !r.ShareWithCloud {
					t.Fatal("cloud review missing")
				}
				return r.Proposal != nil || scenario != "denied share", nil
			}
			res, e := run(context.Background(), complete, true, registry(t), "task", o, approve, execute)
			switch scenario {
			case "success":
				if e != nil || res.State != "completed" || turns != 2 || execs != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			case "denied share":
				if e != nil || res.State != "result_not_shared" || turns != 1 || execs != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			default:
				if e == nil || turns != 1 {
					t.Fatalf("%+v %v", res, e)
				}
			}
		})
	}
}
func TestDuplicateNativeID(t *testing.T) {
	o := opts(t)
	execs := 0
	res, e := run(context.Background(), func(context.Context, string, []Message, []Definition, int, int) (Reply, int, error) {
		return callReply("tool_1", "same"), 100, nil
	}, false, registry(t), "task", o, func(context.Context, Review) (bool, error) { return true, nil }, func(context.Context, mcp.Server, string, string, json.RawMessage, string, string) (mcp.Result, error) {
		execs++
		return mcp.Result{Output: json.RawMessage(`{}`)}, nil
	})
	if e == nil || res.Turns != 2 || execs != 1 {
		t.Fatalf("%+v %v", res, e)
	}
}
func TestCancellationAfterApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, e := run(ctx, func(context.Context, string, []Message, []Definition, int, int) (Reply, int, error) {
		return callReply("tool_1", "c"), 100, nil
	}, false, registry(t), "task", opts(t), func(context.Context, Review) (bool, error) { cancel(); return true, nil }, func(context.Context, mcp.Server, string, string, json.RawMessage, string, string) (mcp.Result, error) {
		t.Fatal("executed after cancellation")
		return mcp.Result{}, nil
	})
	if e == nil || res.Calls != 0 {
		t.Fatalf("%+v %v", res, e)
	}
}
func TestContextBudgetStop(t *testing.T) {
	res, e := run(context.Background(), func(context.Context, string, []Message, []Definition, int, int) (Reply, int, error) {
		return Reply{}, 0, errContextBudget
	}, false, registry(t), "task", opts(t), func(context.Context, Review) (bool, error) { t.Fatal("unexpected approval"); return false, nil }, func(context.Context, mcp.Server, string, string, json.RawMessage, string, string) (mcp.Result, error) {
		t.Fatal("unexpected tool")
		return mcp.Result{}, nil
	})
	if e != nil || res.State != "byte_budget" || res.Calls != 0 {
		t.Fatalf("%+v %v", res, e)
	}
}
