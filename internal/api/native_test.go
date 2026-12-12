package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/example/archway/internal/config"
)

// anthropicUpstream records what the native adapter sends and answers in the
// Anthropic shape, including a thinking block that a conversion would drop.
func anthropicUpstream(t *testing.T, got *http.Request, gotBody *string) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*gotBody = string(b)
		*got = *r
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-chat",`+
			`"content":[{"type":"thinking","thinking":"let me think"},{"type":"text","text":"Hello"}],`+
			`"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":5}}`)
	}))
	t.Cleanup(up.Close)
	return up
}

func TestMessagesNativeProviderPassesRequestAndResponseThrough(t *testing.T) {
	var got http.Request
	var gotBody string
	up := anthropicUpstream(t, &got, &gotBody)
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "ant", Type: "anthropic", BaseURL: up.URL, StaticKeys: []string{"sk-ant"}}},
		Combos:    []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{{Provider: "ant", Model: "deepseek-chat"}}}},
	})
	resp := e.postAnthropic(t, "/v1/messages",
		`{"model":"hermes","max_tokens":64,"thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}

	// Request: forwarded to the Anthropic endpoint, unconverted, with the key.
	if got.URL.Path != "/v1/messages" {
		t.Fatalf("upstream path = %q", got.URL.Path)
	}
	if got.Header.Get("x-api-key") != "sk-ant" || got.Header.Get("anthropic-version") == "" {
		t.Fatalf("upstream headers = %v", got.Header)
	}
	for _, want := range []string{`"thinking"`, `"model":"deepseek-chat"`, `"budget_tokens":1024`} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("upstream body lost %q:\n%s", want, gotBody)
		}
	}
	if strings.Contains(gotBody, `"messages"`) && strings.Contains(gotBody, `"max_tokens":64`) &&
		strings.Contains(gotBody, `"stream":true`) {
		t.Fatalf("body looks converted, not raw: %s", gotBody)
	}

	// Response: passed through, so thinking blocks and usage survive.
	for _, want := range []string{`"type":"thinking"`, `"text":"Hello"`, `"model":"deepseek-chat"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("response lost %q:\n%s", want, body)
		}
	}
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || recs[0].TokensIn != 11 || recs[0].TokensOut != 5 {
		t.Fatalf("usage not logged: %+v", recs)
	}
}

func TestMessagesNativeProviderStreamPassesThrough(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":11,\"output_tokens\":1}}}\n\n")
		fl.Flush()
		io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\n\n")
		io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
		io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{{Name: "ant", Type: "anthropic", BaseURL: up.URL, StaticKeys: []string{"sk-ant"}}},
		Combos:    []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{{Provider: "ant", Model: "deepseek-chat"}}}},
	})
	resp := e.postAnthropic(t, "/v1/messages", `{"model":"hermes","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, body)
	}
	for _, want := range []string{"event: message_start", "event: content_block_delta", `"text":"Hello"`, "event: message_stop"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("stream lost %q:\n%s", want, body)
		}
	}
	// input_tokens arrives on message_start and output_tokens on message_delta,
	// so the log must combine them rather than keep whichever arrived last.
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || !recs[0].Stream || recs[0].TokensIn != 11 || recs[0].TokensOut != 5 {
		t.Fatalf("usage not combined: %+v", recs)
	}
}

func TestMessagesFallsBackFromOpenAIToNativeAnthropic(t *testing.T) {
	openaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer openaiUp.Close()
	var got http.Request
	var gotBody string
	antUp := anthropicUpstream(t, &got, &gotBody)
	e := setupWithConfig(t, &config.Config{
		Providers: []config.Provider{
			{Name: "oa", Type: "openai", BaseURL: openaiUp.URL},
			{Name: "ant", Type: "anthropic", BaseURL: antUp.URL, StaticKeys: []string{"sk-ant"}},
		},
		Combos: []config.Combo{{Name: "hermes", Strategy: "priority", Targets: []config.Target{
			{Provider: "oa", Model: "real-model"},
			{Provider: "ant", Model: "deepseek-chat"},
		}}},
	})
	resp := e.postAnthropic(t, "/v1/messages",
		`{"model":"hermes","max_tokens":64,"thinking":{"type":"enabled","budget_tokens":256},"messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"type":"thinking"`) {
		t.Fatalf("fallback failed: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(gotBody, `"thinking"`) {
		t.Fatalf("anthropic target should get the raw body, got %s", gotBody)
	}
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || recs[0].Target != "ant/deepseek-chat" || len(recs[0].Trail) < 2 {
		t.Fatalf("trail not recorded: %+v", recs)
	}
}
