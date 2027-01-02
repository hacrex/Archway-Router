package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/example/archway/internal/config"
	"strings"
	"testing"
)

func TestTapNonStream(t *testing.T) {
	u := &usageTap{}
	u.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":12,`))
	u.Write([]byte(`"completion_tokens":34}}`))
	if in, out := u.Result(); in != 12 || out != 34 {
		t.Fatalf("got %d/%d", in, out)
	}
}

func TestTapStreamAcrossChunkBoundaries(t *testing.T) {
	u := &usageTap{stream: true}
	full := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":9}}\n\ndata: [DONE]\n\n"
	for i := 0; i < len(full); i += 5 { // awkward 5-byte chunks
		end := i + 5
		if end > len(full) {
			end = len(full)
		}
		u.Write([]byte(full[i:end]))
	}
	if in, out := u.Result(); in != 7 || out != 9 {
		t.Fatalf("got %d/%d", in, out)
	}
}

func TestTapNoUsageAndGarbage(t *testing.T) {
	u := &usageTap{stream: true}
	u.Write([]byte("data: {\"usage\": nope}\ndata: [DONE]"))
	if in, out := u.Result(); in != 0 || out != 0 {
		t.Fatalf("got %d/%d", in, out)
	}
}

func TestWithStreamUsage(t *testing.T) {
	got := string(withStreamUsage([]byte(`{"model":"x","stream":true}`)))
	if !strings.Contains(got, `"include_usage":true`) {
		t.Fatal(got)
	}
	keep := `{"model":"x","stream_options":{"include_usage":false}}`
	if string(withStreamUsage([]byte(keep))) != keep {
		t.Fatal("client-set stream_options must be left alone")
	}
}

func TestUsageAndCostLoggedNonStream(t *testing.T) {
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[],"usage":{"prompt_tokens":1000000,"completion_tokens":500000}}`))
	})
	resp := e.post(t, e.token, `{"model":"hermes"}`)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	recs, _ := e.st.Recent(1)
	r := recs[0]
	// price: in $1/M, out $2/M => 1.0 + 1.0
	if r.TokensIn != 1000000 || r.TokensOut != 500000 || r.CostUSD < 1.999 || r.CostUSD > 2.001 {
		t.Fatalf("%+v", r)
	}
}

func TestStreamUsageInjectedAndCounted(t *testing.T) {
	var sawOpt bool
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sawOpt = strings.Contains(string(b), `"include_usage":true`)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
	})
	e.api.StreamUsage = true
	resp := e.post(t, e.token, `{"model":"hermes","stream":true}`)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	recs, _ := e.st.Recent(1)
	if !sawOpt || recs[0].TokensIn != 10 || recs[0].TokensOut != 20 {
		t.Fatalf("sawOpt=%v rec=%+v", sawOpt, recs[0])
	}
}

func TestUsageRequiresCorrectProtocolTerminal(t *testing.T) {
	chat := "data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3}}\n\n"
	responses := "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}}\n\n"
	anthropic := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":2}}}\n\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n"
	stop := "data: {\"type\":\"message_stop\"}\n\n"
	done := "data: [DONE]\n\n"
	for _, tc := range []struct {
		name     string
		protocol streamProtocol
		body     string
		want     bool
	}{
		{"chat", protocolChat, chat + done, true},
		{"chat wrong stop", protocolChat, chat + stop, false},
		{"chat missing terminal", protocolChat, chat, false},
		{"chat provider error", protocolChat, chat + "data: {\"error\":{\"message\":\"failed\"}}\n\n" + done, false},
		{"responses", protocolResponses, responses, true},
		{"responses wrong terminal", protocolResponses, chat + done, false},
		{"responses failed", protocolResponses, "data: {\"type\":\"response.failed\"}\n\n" + responses, false},
		{"anthropic", protocolAnthropic, anthropic + stop, true},
		{"anthropic wrong terminal", protocolAnthropic, anthropic + done, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &usageTap{stream: true, protocol: tc.protocol}
			for i := range []byte(tc.body) {
				u.Write([]byte(tc.body[i : i+1]))
			}
			u.Result()
			if got := u.Complete(false); got != tc.want {
				t.Fatalf("complete=%v want %v", got, tc.want)
			}
		})
	}
}

func TestUpstreamDeadlineReturnsGatewayTimeout(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
		}
	}))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		RequestTimeoutSec: 1,
		Providers:         []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL}},
		Combos:            []config.Combo{{Name: "hermes", Targets: []config.Target{{Provider: "p", Model: "m"}}}},
	})
	resp := e.post(t, e.token, `{"model":"hermes"}`)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusGatewayTimeout || !strings.Contains(string(b), "upstream_timeout") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, b)
	}
}

func TestTapFramingAndTerminalOrdering(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{"data: {\"usage\":\r\ndata: {\"prompt_tokens\":2,\"completion_tokens\":3}}\r\n\r\ndata: [DONE]\r\n\r\n", true},
		{"data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3}}\n\ndata: [DONE]\n", false},
		{"data: [DONE]\n\ndata: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3}}\n\n", false},
		{"event: error\ndata: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":3}}\n\ndata: [DONE]\n\n", false},
	} {
		u := &usageTap{stream: true}
		u.Write([]byte(tc.body))
		u.Result()
		if u.Complete(false) != tc.ok {
			t.Fatalf("complete=%v body=%q", u.Complete(false), tc.body)
		}
	}
}
