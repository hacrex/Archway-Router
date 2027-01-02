package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/example/archway/internal/mcp"
)

func TestAgentMCPHelper(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "agent-mcp-helper" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scan.Bytes(), &req) != nil {
			os.Exit(2)
		}
		if req.ID == 0 {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcp.Protocol, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]string{"type": "object"}}}}
		case "tools/call":
			var p struct {
				Name      string            `json:"name"`
				Arguments map[string]string `json:"arguments"`
			}
			if json.Unmarshal(req.Params, &p) != nil || p.Name != "echo" || p.Arguments["text"] != "fixture" {
				os.Exit(3)
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "fixture-result"}}}
		default:
			os.Exit(4)
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		fmt.Println(string(b))
	}
	os.Exit(0)
}
func TestGatewayToActualMCPSubprocess(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(exe)
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	reg := mcp.Registry{Servers: []mcp.Server{{ID: "fixture", Executable: exe, SHA256: hex.EncodeToString(h.Sum(nil)), Args: []string{"-test.run=^TestAgentMCPHelper$", "--", "agent-mcp-helper"}, Enabled: true, AllowedTools: []string{"echo"}, TimeoutSeconds: 3}}}
	turns := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "route", "network_policy": "local_only", "require_local_supported": true, "require_protected_supported": true, "targets": []any{map[string]any{"execution": "local", "loopback_endpoint": true, "capabilities": map[string]any{"effective": map[string]string{"chat": "supported", "tools": "supported"}}}}})
			return
		}
		turns++
		if r.Header.Get("X-Archway-Require-Local") != "1" || r.Header.Get("X-Archway-Require-Protected") != "1" {
			t.Error("missing policy headers")
		}
		body, _ := io.ReadAll(r.Body)
		if turns == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"tool_1","arguments":"{\"text\":\"fixture\"}"}}]}}]}`))
			return
		}
		if !strings.Contains(string(body), "fixture-result") || !strings.Contains(string(body), "\"tool_call_id\":\"c1\"") {
			t.Error("tool result not correlated")
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"complete"}}]}`))
	}))
	defer server.Close()
	g, e := NewGateway(server.URL, "route", "scoped", false)
	if e != nil {
		t.Fatal(e)
	}
	reviews := 0
	result, e := Run(context.Background(), g, reg, "echo fixture", opts(t), func(_ context.Context, r Review) (bool, error) { reviews++; return true, nil })
	if e != nil || result.State != "completed" || result.Answer != "complete" || result.Calls != 1 || reviews != 2 || turns != 2 {
		t.Fatalf("%+v %v reviews=%d turns=%d", result, e, reviews, turns)
	}
}
