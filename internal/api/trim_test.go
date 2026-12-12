package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/example/archway/internal/config"
)

func TestTrimOpenAIKeepsSystemAndLast(t *testing.T) {
	body := []byte(`{"model":"m","messages":[` +
		`{"role":"system","content":"system prompt"},` +
		`{"role":"user","content":"old message one"},` +
		`{"role":"user","content":"old message two"},` +
		`{"role":"user","content":"last question"}]}`)
	// Limit low enough to force trimming: each short message is ~12 tokens.
	trimmed, err := trimOpenAI(body, 30)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 2 {
		t.Fatalf("expected 2 messages kept, got %d: %s", len(out.Messages), trimmed)
	}
	if out.Messages[0].Role != "system" {
		t.Fatalf("first should be system, got %s", out.Messages[0].Role)
	}
	if out.Messages[1].Content != "last question" {
		t.Fatalf("last should be kept, got %q", out.Messages[1].Content)
	}
}

func TestTrimOpenAIUnchangedWhenUnderLimit(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"short"}]}`)
	trimmed, err := trimOpenAI(body, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if string(trimmed) != string(body) {
		t.Fatal("body should be unchanged when under limit")
	}
}

func TestTrimOpenAIKeepsAtLeastLastMessage(t *testing.T) {
	body := []byte(`{"model":"m","messages":[` +
		`{"role":"user","content":"a very long old message that takes up lots of tokens indeed"},` +
		`{"role":"user","content":"another old one"},` +
		`{"role":"user","content":"last"}]}`)
	trimmed, err := trimOpenAI(body, 10) // tiny limit
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(trimmed, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 1 || out.Messages[0].Content != "last" {
		t.Fatalf("should keep only last message, got %s", trimmed)
	}
}

// chatUpstream returns a pointer to a string that the upstream server fills in
// with the last request body it received, plus the server itself.
func chatUpstream(t *testing.T) (*string, *httptest.Server) {
	t.Helper()
	var body string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	return &body, up
}

func TestChatTrimsWhenComboHasLimit(t *testing.T) {
	upstreamBody, up := chatUpstream(t)
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}},
		Combos: []config.Combo{{
			Name:       "hermes",
			Strategy:   "priority",
			TrimTokens: 40,
			Targets:    []config.Target{{Provider: "p", Model: "real-model"}},
		}},
	})
	longMsg := strings.Repeat("x", 500)
	resp := e.post(t, e.token, `{"model":"hermes","messages":[`+
		`{"role":"system","content":"sys"},`+
		`{"role":"user","content":"`+longMsg+`"},`+
		`{"role":"user","content":"last question"}]}`)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	ub := *upstreamBody
	if !strings.Contains(ub, "sys") {
		t.Fatalf("system message dropped: %s", ub)
	}
	if !strings.Contains(ub, "last question") {
		t.Fatalf("last message dropped: %s", ub)
	}
	if strings.Contains(ub, strings.Repeat("x", 100)) {
		t.Fatalf("long message not trimmed: %s", ub)
	}
}

func TestChatNoTrimWhenUnderLimit(t *testing.T) {
	upstreamBody, up := chatUpstream(t)
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}},
		Combos: []config.Combo{{
			Name:       "hermes",
			Strategy:   "priority",
			TrimTokens: 10000,
			Targets:    []config.Target{{Provider: "p", Model: "real-model"}},
		}},
	})
	resp := e.post(t, e.token, `{"model":"hermes","messages":[{"role":"user","content":"short"}]}`)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	ub := *upstreamBody
	if !strings.Contains(ub, `"content":"short"`) {
		t.Fatalf("body changed: %s", ub)
	}
}

func TestChatBypassTrimHeader(t *testing.T) {
	upstreamBody, up := chatUpstream(t)
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}},
		Combos: []config.Combo{{
			Name:       "hermes",
			Strategy:   "priority",
			TrimTokens: 40,
			Targets:    []config.Target{{Provider: "p", Model: "real-model"}},
		}},
	})
	longMsg := strings.Repeat("x", 500)
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"hermes","messages":[`+
			`{"role":"system","content":"sys"},`+
			`{"role":"user","content":"`+longMsg+`"},`+
			`{"role":"user","content":"last question"}]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set(bypassTrimHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	ub := *upstreamBody
	if !strings.Contains(ub, strings.Repeat("x", 100)) {
		t.Fatalf("long message was trimmed despite bypass header: %s", ub)
	}
}
