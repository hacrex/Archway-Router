package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestEmbeddingsRecordsUsageCostAndBytes(t *testing.T) {
	e := setupPriced(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"object":"list","data":[],"usage":{"prompt_tokens":1000000,"total_tokens":1000000}}`)
	})
	resp := e.postPath(t, "/v1/embeddings", `{"model":"hermes","input":"hello"}`)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	recs, err := e.st.Recent(1)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records=%v err=%v", recs, err)
	}
	r := recs[0]
	if r.TokensIn != 1000000 || r.CostUSD != 1 || r.Bytes <= 0 {
		t.Fatalf("record=%+v", r)
	}
}

func TestIncompleteStreamsOpenBreakerWithoutRewritingPassthrough(t *testing.T) {
	const incomplete = "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, incomplete)
	})
	for i := 0; i < 3; i++ {
		resp := e.post(t, e.token, `{"model":"hermes","stream":true}`)
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || string(b) != incomplete {
			t.Fatalf("status=%d body=%q err=%v", resp.StatusCode, b, err)
		}
		recs, _ := e.st.Recent(1)
		if len(recs) != 1 || recs[0].StreamOutcome != "invalid" {
			t.Fatalf("record: %+v", recs)
		}
	}
	if got := e.api.Router.BreakerState("p"); got != "open" {
		t.Fatalf("breaker=%s", got)
	}
	resp := e.post(t, e.token, `{"model":"hermes","stream":true}`)
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestTranslatedTruncationReportsFailure(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	})
	resp := e.postAnthropic(t, "/v1/messages", `{"model":"hermes","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "event: error") || strings.Contains(string(b), "message_stop") {
		t.Fatalf("body=%q", b)
	}
}
