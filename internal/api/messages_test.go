package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func (e *env) postAnthropic(t *testing.T, path, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", e.token) // Anthropic SDK style auth
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestMessagesNonStreamWithToolUse(t *testing.T) {
	var upstream string
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		upstream = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","function":{"name":"ls","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1000000,"completion_tokens":0}}`)
	})
	resp := e.postAnthropic(t, "/v1/messages", `{"model":"hermes","max_tokens":50,"system":"sys","messages":[{"role":"user","content":"hi"}],"tools":[{"name":"ls","input_schema":{"type":"object"}}]}`)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"type":"tool_use"`) || !strings.Contains(string(b), `"stop_reason":"tool_use"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if !strings.Contains(upstream, `"role":"system"`) || !strings.Contains(upstream, `"model":"real-model"`) || !strings.Contains(upstream, `"function"`) {
		t.Fatalf("upstream body = %s", upstream)
	}
	recs, _ := e.st.Recent(1)
	if recs[0].TokensIn != 1000000 || recs[0].CostUSD < 0.999 {
		t.Fatalf("usage not logged: %+v", recs[0])
	}
}

func TestMessagesStreaming(t *testing.T) {
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	})
	e.api.StreamUsage = true
	resp := e.postAnthropic(t, "/v1/messages", `{"model":"hermes","max_tokens":50,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	s := string(b)
	for _, want := range []string{"event: message_start", `"text":"Hi"`, `"stop_reason":"end_turn"`, "event: message_stop"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in:\n%s", want, s)
		}
	}
	recs, _ := e.st.Recent(1)
	if recs[0].TokensIn != 4 || recs[0].TokensOut != 2 || !recs[0].Stream {
		t.Fatalf("%+v", recs[0])
	}
}

func TestMessagesErrorsUseAnthropicShape(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"bad param"}}`)
	})
	resp := e.postAnthropic(t, "/v1/messages", `{"model":"hermes","messages":[{"role":"user","content":"x"}]}`)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 400 || !strings.Contains(string(b), `"type":"error"`) || !strings.Contains(string(b), "bad param") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	// unauthenticated
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/messages", strings.NewReader(`{}`))
	r2, _ := http.DefaultClient.Do(req)
	b2, _ := io.ReadAll(r2.Body)
	r2.Body.Close()
	if r2.StatusCode != 401 || !strings.Contains(string(b2), "authentication_error") {
		t.Fatalf("%d %s", r2.StatusCode, b2)
	}
	// unknown model
	r3 := e.postAnthropic(t, "/v1/messages", `{"model":"nope","messages":[{"role":"user","content":"x"}]}`)
	r3.Body.Close()
	if r3.StatusCode != 404 {
		t.Fatalf("unknown model: %d", r3.StatusCode)
	}
}

func TestCountTokens(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	resp := e.postAnthropic(t, "/v1/messages/count_tokens", `{"model":"hermes","messages":[{"role":"user","content":"hello there"}]}`)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "input_tokens") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}
