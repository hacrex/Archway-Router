package mcp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var m struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			os.Exit(3)
		}
		if m.ID == 0 {
			continue
		}
		var result any
		switch m.Method {
		case "initialize":
			if mode == "hang" {
				time.Sleep(10 * time.Second)
			}
			if mode == "server-request" {
				fmt.Println(`{"jsonrpc":"2.0","id":99,"method":"sampling/createMessage"}`)
				continue
			}
			proto := Protocol
			if mode == "wrong-version" {
				proto = "unknown"
			}
			result = map[string]any{"protocolVersion": proto, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			if mode == "oversized" {
				fmt.Println(strings.Repeat("x", maxMessage+1))
				continue
			}
			var params map[string]string
			_ = json.Unmarshal(m.Params, &params)
			tool := map[string]any{"name": "echo", "inputSchema": map[string]string{"type": "object"}}
			if mode == "missing-tool" {
				tool["name"] = "other"
			}
			if mode == "duplicate" {
				result = map[string]any{"tools": []any{tool, tool}}
			} else if mode == "pagination" && params["cursor"] == "" {
				result = map[string]any{"tools": []any{tool}, "nextCursor": "p2"}
			} else if mode == "pagination" {
				result = map[string]any{"tools": []any{map[string]any{"name": "next", "inputSchema": map[string]string{"type": "object"}}}}
			} else {
				result = map[string]any{"tools": []any{tool}}
			}
		case "tools/call":
			var p struct {
				Name string            `json:"name"`
				Args map[string]string `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.Name != "echo" || os.Getenv("MCP_TEST_SECRET") != "" {
				os.Exit(4)
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": p.Args["text"]}}, "isError": mode == "tool-error"}
		default:
			os.Exit(5)
		}
		if mode == "bad-id" {
			m.ID++
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
		fmt.Println(string(b))
	}
	os.Exit(0)
}
func fixture(t *testing.T, mode string) Server {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	return Server{ID: "test", Executable: exe, SHA256: hex.EncodeToString(h.Sum(nil)), Args: []string{"-test.run=^TestHelper$", "--", mode}, Enabled: true, AllowedTools: []string{"echo"}, TimeoutSeconds: 3}
}
func approved(t *testing.T, s Server, op, tool string, args json.RawMessage, dir string) (Result, error) {
	t.Helper()
	p, err := MakePlan(s, op, tool, args)
	if err != nil {
		t.Fatal(err)
	}
	return Execute(context.Background(), s, op, tool, args, p.Digest, dir)
}
func auditDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0700); err != nil {
		t.Fatal(err)
	}
	return d
}
func TestDiscoveryAndCall(t *testing.T) {
	t.Setenv("MCP_TEST_SECRET", "never-pass")
	d := auditDir(t)
	s := fixture(t, "pagination")
	r, err := approved(t, s, "discover", "", nil, d)
	if err != nil || len(r.Tools) != 2 {
		t.Fatalf("discover: %+v %v", r, err)
	}
	a := json.RawMessage(`{"text":"private-value"}`)
	r, err = approved(t, s, "call", "echo", a, d)
	if err != nil || !strings.Contains(string(r.Output), "private-value") {
		t.Fatalf("call: %+v %v", r, err)
	}
	b, err := os.ReadFile(filepath.Join(d, r.AuditID))
	if err != nil || !strings.Contains(string(b), "completed") || strings.Contains(string(b), "private-value") {
		t.Fatalf("audit: %s %v", b, err)
	}
}
func TestApprovalAndPin(t *testing.T) {
	d := auditDir(t)
	s := fixture(t, "normal")
	a := json.RawMessage(`{"text":"original"}`)
	p, err := MakePlan(s, "call", "echo", a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Execute(context.Background(), s, "call", "echo", json.RawMessage(`{"text":"changed"}`), p.Digest, d); err == nil {
		t.Fatal("tampered arguments accepted")
	}
	if _, err = MakePlan(s, "call", "other", a); err == nil {
		t.Fatal("unlisted tool approved")
	}
	entries, _ := os.ReadDir(d)
	if len(entries) != 0 {
		t.Fatal("unapproved operation created audit")
	}
	s.SHA256 = strings.Repeat("0", 64)
	if _, err = approved(t, s, "discover", "", nil, d); err == nil {
		t.Fatal("pin mismatch accepted")
	}
}
func TestUntrustedResponses(t *testing.T) {
	for _, mode := range []string{"wrong-version", "server-request", "bad-id", "oversized", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			if _, err := approved(t, fixture(t, mode), "discover", "", nil, auditDir(t)); err == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
	if _, err := approved(t, fixture(t, "missing-tool"), "call", "echo", json.RawMessage(`{}`), auditDir(t)); err == nil {
		t.Fatal("missing tool called")
	}
	r, err := approved(t, fixture(t, "tool-error"), "call", "echo", json.RawMessage(`{"text":"x"}`), auditDir(t))
	if err != nil || !r.ToolError {
		t.Fatal("tool error not identified")
	}
}
func TestTimeout(t *testing.T) {
	s := fixture(t, "hang")
	s.TimeoutSeconds = 1
	start := time.Now()
	if _, err := approved(t, s, "discover", "", nil, auditDir(t)); err == nil || time.Since(start) > 6*time.Second {
		t.Fatalf("timeout failed: %v", err)
	}
}
func TestRegistry(t *testing.T) {
	s := fixture(t, "normal")
	p := filepath.Join(t.TempDir(), "registry.json")
	b, _ := json.Marshal(Registry{Servers: []Server{s}})
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Select(s.ID); err != nil {
		t.Fatal(err)
	}
	s.Enabled = false
	b, _ = json.Marshal(Registry{Servers: []Server{s}})
	_ = os.WriteFile(p, b, 0600)
	r, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Select(s.ID); err == nil {
		t.Fatal("disabled server selected")
	}
}
