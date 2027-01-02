package workspace

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func encoded(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
func TestHistoryOptInAndCompareSwap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")
	token := strings.Repeat("a", 64)
	h, err := NewWithHistory("http://127.0.0.1:8790", host, path, token)
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"X-Archway-Workspace": "1", "X-Archway-History": token, "Content-Type": "application/json"}
	if got := call(h, "GET", "/api/history", "", map[string]string{"X-Archway-Workspace": "1"}).Code; got != 403 {
		t.Fatal(got)
	}
	read := call(h, "GET", "/api/history", "", headers)
	if read.Code != 200 || read.Body.String() != "null" || read.Header().Get("ETag") != `"empty"` {
		t.Fatal(read.Code, read.Body.String())
	}
	headers["If-Match"] = read.Header().Get("ETag")
	data, _ := json.Marshal(envelope{1, encoded(16), encoded(12), encoded(32)})
	if got := call(h, "PUT", "/api/history", `{"version":2}`, headers).Code; got != 400 {
		t.Fatal(got)
	}
	if got := call(h, "PUT", "/api/history", string(data), headers).Code; got != 200 {
		t.Fatal(got)
	}
	if got := call(h, "PUT", "/api/history", string(data), headers).Code; got != 412 {
		t.Fatal(got)
	}
	h2, err := NewWithHistory("http://127.0.0.1:8790", host, path, token)
	if err != nil {
		t.Fatal(err)
	}
	read = call(h2, "GET", "/api/history", "", headers)
	if read.Code != 200 || read.Body.String() != string(data) {
		t.Fatal(read.Code, read.Body.String())
	}
	f, _ := os.Stat(path)
	if runtime.GOOS != "windows" && f.Mode().Perm() != 0600 {
		t.Fatal(f.Mode())
	}
	if err = os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := call(h2, "GET", "/api/history", "", headers).Code; got != 409 {
		t.Fatal(got)
	}
	if got := call(h2, "PUT", "/api/history", string(data), headers).Code; got != 409 {
		t.Fatal(got)
	}
	disabled, _ := New("http://127.0.0.1:8790", host)
	if got := call(disabled, "GET", "/api/history", "", headers).Code; got != 404 {
		t.Fatal(got)
	}
	if _, err = NewWithHistory("http://127.0.0.1:8790", host, path, "short"); err == nil {
		t.Fatal("accepted missing token")
	}
}
func TestAdminBridgeSeparatedAndNarrow(t *testing.T) {
	hits := 0
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer administrator" || r.Header.Get("X-Archway-Admin") != "" {
			t.Error("credential separation failed")
		}
		switch r.URL.Path {
		case "/admin/api/config":
			if r.URL.RawQuery != "" {
				t.Error("unexpected query")
			}
		case "/admin/api/models":
			if r.URL.Query().Get("provider") != "local" || len(r.URL.Query()) != 1 {
				t.Error("catalog query")
			}
		case "/admin/api/providers":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["name"] != "local" || in["unexpected"] != nil {
				t.Error(in)
			}
		case "/admin/api/combos/local-chat":
			if r.Method != "POST" {
				t.Error("not create-only")
			}
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			if in["strategy"] != "priority" {
				t.Error(in)
			}
		default:
			t.Error("unexpected path", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("{}"))
	})
	headers := map[string]string{"X-Archway-Workspace": "1", "Authorization": "Bearer client", "Content-Type": "application/json"}
	if got := call(h, "GET", "/api/provider-config", "", headers).Code; got != 401 {
		t.Fatal(got)
	}
	headers["X-Archway-Admin"] = "Bearer administrator"
	for _, test := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/provider-config?url=bad", "", 200},
		{"GET", "/api/provider-models?provider=local&url=bad", "", 200},
		{"POST", "/api/provider-save", `{"name":"local","base_url":"http://127.0.0.1:11434","unexpected":true}`, 200},
		{"POST", "/api/route-save?name=local-chat", `{"strategy":"priority","targets":[{"provider":"local","model":"m"}]}`, 200},
		{"POST", "/api/route-save?name=../keys", `{}`, 400},
		{"DELETE", "/api/provider-save", "", 405},
		{"POST", "/api/provider-save", `{"name":"../escape"}`, 400},
		{"GET", "/api/admin/keys", "", 404},
	} {
		if got := call(h, test.method, test.path, test.body, headers).Code; got != test.want {
			t.Errorf("%s %s: %d want %d", test.method, test.path, got, test.want)
		}
	}
	if hits != 4 {
		t.Fatal(hits)
	}
}

func TestManagementRedactionAndTokenLimit(t *testing.T) {
	raw, err := managementResponse("/api/provider-config", []byte(`{"key_storage":true,"providers":[{"name":"provider","key_hints":["secret"],"key_envs":["KEY_ENV"],"rpm":5}],"aliases":{"foo":"bar"},"combos":[{"name":"route","targets":[{"provider":"provider","model":"m"}]}]}`))
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "KEY_ENV") || strings.Contains(string(raw), "aliases") || strings.Contains(string(raw), "targets") || !strings.Contains(string(raw), `"rpm":5`) {
		t.Fatal(string(raw), err)
	}
	h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["max_tokens"] != float64(128) {
			t.Error(body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: [DONE]\n\n"))
	})
	headers := map[string]string{"X-Archway-Workspace": "1", "Authorization": "Bearer client", "Content-Type": "application/json"}
	for _, tc := range []struct {
		limit string
		want  int
	}{{"128", 200}, {"-1", 400}, {"0", 400}, {"131073", 400}, {"1.5", 400}} {
		body := `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}],"max_tokens":` + tc.limit + `}`
		if got := call(h, "POST", "/api/chat", body, headers).Code; got != tc.want {
			t.Error(got, tc.want)
		}
	}
}

func TestLocalOnlyBridgeFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		profile string
		want    int
	}{
		{`{"network_policy":"local_only","require_local_supported":true}`, 200},
		{`{"network_policy":"legacy","client_network_policy":"local_only","require_local_supported":true}`, 200},
		{`{"network_policy":"local_only"}`, 403},
		{`{"network_policy":"hybrid","require_local_supported":true}`, 403},
	} {
		called := false
		h, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/archway/capabilities" {
				w.Write([]byte(tc.profile))
				return
			}
			called = true
			if r.Header.Get("X-Archway-Require-Local") != "1" {
				t.Error("missing enforcement header")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: [DONE]\n\n"))
		})
		headers := map[string]string{"X-Archway-Workspace": "1", "Authorization": "Bearer client", "Content-Type": "application/json", "X-Archway-Require-Local": "1"}
		got := call(h, "POST", "/api/chat", `{"model":"m","stream":true,"messages":[{"role":"user","content":"test"}]}`, headers).Code
		if got != tc.want || called != (tc.want == 200) {
			t.Fatalf("%s: status=%d forwarded=%v", tc.profile, got, called)
		}
	}
}
