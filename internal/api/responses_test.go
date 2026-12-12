package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// postPath sends a body to an arbitrary /v1 path with the test client key.
func (e *env) postPath(t *testing.T, path, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestResponsesProxiesToResponsesPath(t *testing.T) {
	var path, body string
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_1","object":"response","output":[]}`)
	})
	resp := e.postPath(t, "/v1/responses", `{"model":"hermes","input":"hello"}`)
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, got)
	}
	if path != "/responses" {
		t.Fatalf("upstream path = %q, want /responses", path)
	}
	if !strings.Contains(body, `"model":"real-model"`) || !strings.Contains(body, `"input":"hello"`) {
		t.Fatalf("upstream body = %s", body)
	}
	if !strings.Contains(string(got), "resp_1") {
		t.Fatalf("client body = %s", got)
	}
	if resp.Header.Get("X-Archway-Target") != "p/real-model" {
		t.Fatalf("target header = %q", resp.Header.Get("X-Archway-Target"))
	}
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || recs[0].Combo != "hermes" || recs[0].Status != 200 || recs[0].Target != "p/real-model" {
		t.Fatalf("log = %+v", recs)
	}
}

func TestResponsesStreamsAndReadsUsage(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hi\"}\n\n")
		io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":7,\"output_tokens\":3}}}\n\n")
	})
	resp := e.postPath(t, "/v1/responses", `{"model":"hermes","stream":true,"input":"hello"}`)
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	for _, want := range []string{"response.output_text.delta", `"delta":"Hi"`, "response.completed"} {
		if !strings.Contains(string(got), want) {
			t.Fatalf("missing %q in stream:\n%s", want, got)
		}
	}
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || !recs[0].Stream {
		t.Fatalf("log = %+v", recs)
	}
	if recs[0].TokensIn != 7 || recs[0].TokensOut != 3 {
		t.Fatalf("usage from response.completed not recorded: %+v", recs[0])
	}
}

func TestResponsesRejectsBadRequests(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	for body, want := range map[string]int{
		`not json`:            400,
		`{"input":"hello"}`:   400,
		`{"model":"missing"}`: 404,
	} {
		resp := e.postPath(t, "/v1/responses", body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s -> %d, want %d", body, resp.StatusCode, want)
		}
	}
	// auth is mandatory, like every other /v1 route
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/responses", strings.NewReader(`{"model":"hermes"}`))
	anon, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	anon.Body.Close()
	if anon.StatusCode != 401 {
		t.Fatalf("unauthenticated /v1/responses: %d", anon.StatusCode)
	}
}

func TestEmbeddingsProxiesToEmbeddingsPath(t *testing.T) {
	var path, body string
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"object":"list","data":[{"object":"embedding","embedding":[0.1,0.2],"index":0}]}`)
	})
	resp := e.postPath(t, "/v1/embeddings", `{"model":"hermes","input":"hello world"}`)
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, got)
	}
	if path != "/embeddings" {
		t.Fatalf("upstream path = %q, want /embeddings", path)
	}
	if !strings.Contains(body, `"model":"real-model"`) || !strings.Contains(body, `"input":"hello world"`) {
		t.Fatalf("upstream body = %s", body)
	}
	if !strings.Contains(string(got), `"object":"list"`) {
		t.Fatalf("client body = %s", got)
	}
	if resp.Header.Get("X-Archway-Target") != "p/real-model" {
		t.Fatalf("target header = %q", resp.Header.Get("X-Archway-Target"))
	}
	recs, _ := e.st.Recent(1)
	if len(recs) != 1 || recs[0].Combo != "hermes" || recs[0].Status != 200 || recs[0].Target != "p/real-model" {
		t.Fatalf("log = %+v", recs)
	}
}

func TestEmbeddingsRejectsBadRequests(t *testing.T) {
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {})
	for body, want := range map[string]int{
		`not json`:            400,
		`{"input":"hello"}`:   400,
		`{"model":"missing"}`: 404,
	} {
		resp := e.postPath(t, "/v1/embeddings", body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s -> %d, want %d", body, resp.StatusCode, want)
		}
	}
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/embeddings", strings.NewReader(`{"model":"hermes","input":"hi"}`))
	anon, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	anon.Body.Close()
	if anon.StatusCode != 401 {
		t.Fatalf("unauthenticated /v1/embeddings: %d", anon.StatusCode)
	}
}
