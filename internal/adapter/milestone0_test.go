package adapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCrossOriginRedirectDoesNotReplayBody(t *testing.T) {
	var hits atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer sink.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	resp, err := NewOpenAI().Do(context.Background(), Request{BaseURL: src.URL, Key: "test", Body: []byte(`{"model":"m"}`)})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err == nil || hits.Load() != 0 {
		t.Fatalf("redirect accepted: %v hits=%d", err, hits.Load())
	}
}

func TestGeminiRejectsUnsupportedRequestsAndPreservesUsage(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"a"},{"text":"b"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"thoughtsTokenCount":4}}`)
	}))
	defer srv.Close()
	a := NewGemini()
	for _, req := range []Request{
		{Kind: KindEmbeddings, Body: []byte(`{"model":"m","input":"a"}`)},
		{Kind: KindOpenAI, Body: []byte(`{"model":"m","stream":true}`)},
		{Kind: KindOpenAI, Body: []byte(`{"model":"m","tools":[{}]}`)},
	} {
		req.BaseURL = srv.URL
		if _, err := a.Do(context.Background(), req); err == nil {
			t.Fatal("unsupported request accepted")
		}
	}
	if hits.Load() != 0 {
		t.Fatal("unsupported request reached provider")
	}
	resp, err := a.Do(context.Background(), Request{BaseURL: srv.URL, Kind: KindOpenAI, Body: []byte(`{"model":"m","messages":[{"role":"user","content":"hello"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(b), `"content":"ab"`) || !strings.Contains(string(b), `"completion_tokens":7`) || !strings.Contains(string(b), `"prompt_tokens":2`) {
		t.Fatalf("response=%s err=%v", b, err)
	}
}
