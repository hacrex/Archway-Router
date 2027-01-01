package api

import (
	"io"
	"net/http"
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
