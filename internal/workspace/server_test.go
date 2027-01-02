package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/example/archway/internal/admin"
	"github.com/example/archway/internal/localruntime"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const host = "127.0.0.1:9876"

func fixture(t *testing.T, gateway http.HandlerFunc) (http.Handler, *httptest.Server) {
	t.Helper()
	up := httptest.NewServer(gateway)
	t.Cleanup(up.Close)
	h, err := New(up.URL, host)
	if err != nil {
		t.Fatal(err)
	}
	return h, up
}
func call(h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
func TestRejectsNonLoopbackAndInvalidURLs(t *testing.T) {
	for _, u := range []string{"https://127.0.0.1:8787", "http://localhost:8787", "http://example.com:8787", "http://192.168.1.1:8787", "http://127.0.0.1", "http://127.0.0.1:0", "http://user@127.0.0.1:8787", "http://127.0.0.1:8787/admin", "http://127.0.0.1:8787?url=http://example.com", "http://127.0.0.1:8787#fragment", "http://127.0.0.1:9876"} {
		if _, err := New(u, host); err == nil {
			t.Errorf("accepted %s", u)
		}
	}
	for _, u := range []string{"http://127.0.0.1:8787", "http://[::1]:8787/v1"} {
		if _, err := New(u, host); err != nil {
			t.Errorf("rejected %s: %v", u, err)
		}
	}
}
func TestHostOriginAndRouteGuards(t *testing.T) {
	var hits atomic.Int32
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.Write([]byte("{}")) })
	req := httptest.NewRequest("GET", "http://attacker.example/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("rebinding host status=%d", w.Code)
	}
	for _, tc := range []struct {
		method, path string
		headers      map[string]string
		want         int
	}{
		{"GET", "/api/models", nil, 403},
		{"GET", "/api/models", map[string]string{"X-Archway-Workspace": "1", "Origin": "https://attacker.example"}, 403},
		{"GET", "/api/models", map[string]string{"X-Archway-Workspace": "1", "Sec-Fetch-Site": "cross-site"}, 403},
		{"OPTIONS", "/api/chat", map[string]string{"Origin": "https://attacker.example"}, 403},
		{"GET", "/api/models", map[string]string{"X-Archway-Workspace": "1"}, 401},
		{"GET", "/api/admin", map[string]string{"X-Archway-Workspace": "1"}, 404},
		{"GET", "/admin/api/config", nil, 404},
		{"POST", "/api/models", map[string]string{"X-Archway-Workspace": "1"}, 405},
	} {
		if got := call(h, tc.method, tc.path, "", tc.headers).Code; got != tc.want {
			t.Errorf("%s %s -> %d want %d", tc.method, tc.path, got, tc.want)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("rejected requests reached gateway %d times", hits.Load())
	}
}
func TestAssetHeaders(t *testing.T) {
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("asset requested upstream") })
	for _, path := range []string{"/", "/style.css", "/app.js", "/icon.svg", "/stream.mjs"} {
		w := call(h, "GET", path, "", nil)
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("asset %s status=%d headers=%v", path, w.Code, w.Header())
		}
	}
}
func TestFixedProxyAndStreamHeaders(t *testing.T) {
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-client" {
			t.Error("key not forwarded")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Archway-Workspace") != "" {
			t.Error("unrelated request headers forwarded")
		}
		switch r.URL.Path {
		case "/v1/models":
			if r.URL.RawQuery != "" {
				t.Error("arbitrary query forwarded")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"id":"local"}]}`))
		case "/v1/chat/completions":
			var obj map[string]any
			if err := json.NewDecoder(r.Body).Decode(&obj); err != nil {
				t.Error(err)
			}
			if obj["model"] != "local" || obj["stream"] != true || obj["tools"] != nil {
				t.Errorf("wrong filtered payload %#v", obj)
			}
			message := obj["messages"].([]any)[0].(map[string]any)
			if message["role"] != "user" || message["content"] != "hello" {
				t.Errorf("wrong chat payload %#v", message)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Archway-Target", "local/m")
			w.Header().Set("Set-Cookie", "not-forwarded")
			io.WriteString(w, "data: [DONE]\n\n")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	headers := map[string]string{"X-Archway-Workspace": "1", "Origin": "http://" + host, "Authorization": "Bearer fixture-client", "Cookie": "junk", "Content-Type": "application/json"}
	w := call(h, "GET", "/api/models?url=evil", "", headers)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "local") {
		t.Fatalf("models: %d %s", w.Code, w.Body)
	}
	w = call(h, "POST", "/api/chat", `{"model":"local","messages":[{"role":"user","content":"hello"}],"stream":true,"tools":[{}]}`, headers)
	if w.Code != 200 || w.Body.String() != "data: [DONE]\n\n" || w.Header().Get("X-Archway-Target") != "local/m" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("chat: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"model":"m","messages":[],"stream":true}`, `{"model":"m","messages":[{"role":"system","content":"secret"}],"stream":true}`, `{"model":"m","messages":[{"role":"user","content":"hello"}],"stream":false}`} {
		if w := call(h, "POST", "/api/chat", body, headers); w.Code != 400 {
			t.Fatalf("invalid body accepted %d", w.Code)
		}
	}
}
func TestRefusesRedirect(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	w := call(h, "GET", "/api/models", "", map[string]string{"X-Archway-Workspace": "1", "Authorization": "Bearer fixture-client"})
	if w.Code != 502 || hits.Load() != 0 {
		t.Fatalf("redirect followed: %d %d", w.Code, hits.Load())
	}
}
func TestIncrementalStreamingAndCancellation(t *testing.T) {
	cancelled := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("upstream was not cancelled")
		}
		close(cancelled)
	}))
	defer up.Close()
	srv := httptest.NewUnstartedServer(nil)
	handler, err := New(up.URL, srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = handler
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/chat", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req.Header.Set("X-Archway-Workspace", "1")
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first chunk: %q %v", line, err)
	}
	cancel()
	res.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("client cancellation did not reach gateway")
	}
}

func TestRuntimeBridge(t *testing.T) {
	var hits atomic.Int32
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/admin/api/runtime/operation" || r.Header.Get("Authorization") != "Bearer admin-test" || r.URL.RawQuery != "" {
			t.Errorf("unexpected upstream %s %s", r.URL, r.Header.Get("Authorization"))
		}
		io.WriteString(w, `{"id":1,"state":"running","action":"pull","model":"test","hidden":"secret"}`)
	})
	headers := map[string]string{"X-Archway-Workspace": "1", "X-Archway-Admin": "Bearer admin-test", "Content-Type": "application/json"}
	if w := call(h, "GET", "/api/runtime/operation?endpoint=bad", "", headers); w.Code != 200 || strings.Contains(w.Body.String(), "secret") || !strings.Contains(w.Body.String(), "running") {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(h, "POST", "/api/runtime/start", `{"action":"load","model":"test","endpoint":"http://evil.example"}`, headers); w.Code != 400 {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(h, "GET", "/api/runtime/status", "", map[string]string{"X-Archway-Workspace": "1", "Authorization": "Bearer client"}); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
}

func TestCompatibleRuntimeThroughWorkspace(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer upstream-fixture" {
			t.Error("runtime token not forwarded")
		}
		if r.Method != "GET" {
			t.Error("unexpected mutation")
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
		case "/health":
			io.WriteString(w, `{"status":"ok"}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer up.Close()
	adapter, err := localruntime.Open(localruntime.LlamaCPP, up.URL, "upstream-fixture")
	if err != nil {
		t.Fatal(err)
	}
	svc := localruntime.NewService(adapter, true)
	defer svc.Close()
	gateway := httptest.NewServer((&admin.Server{Token: "test-admin-fixture", Runtime: svc}).Handler())
	defer gateway.Close()
	h, err := New(gateway.URL, host)
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"X-Archway-Workspace": "1", "X-Archway-Admin": "Bearer test-admin-fixture", "Content-Type": "application/json"}
	r := call(h, "GET", "/api/runtime/status", "", headers)
	var snap localruntime.Snapshot
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &snap) != nil || snap.Runtime != localruntime.LlamaCPP || snap.State != "ready" || len(snap.Catalog) != 1 || snap.Capabilities.RunningKnown || snap.Capabilities.Lifecycle || strings.Contains(r.Body.String(), "upstream-fixture") {
		t.Fatal(r.Code, r.Body)
	}
	r = call(h, "POST", "/api/runtime/start", `{"action":"load","model":"fixture-model"}`, headers)
	if r.Code != 403 {
		t.Fatal(r.Code, r.Body)
	}
}
