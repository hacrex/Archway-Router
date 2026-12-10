package api

import (
	"io"
	"net/http"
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
