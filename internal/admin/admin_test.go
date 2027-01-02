package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/managed"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

const tok = "0123456789abcdef-admin"

func setup(t *testing.T) (*httptest.Server, *auth.Keys) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"choices":[{"message":{"content":"pong"}}]}`)
	}))
	t.Cleanup(up.Close)
	cfg := &config.Config{Retries: 1, FirstByteTimeoutSec: 5, Breaker: config.Breaker{Threshold: 3, CooldownSec: 30},
		Providers: []config.Provider{{Name: "p", Type: "openai", BaseURL: up.URL, DailyRequests: 10}},
		Combos:    []config.Combo{{Name: "c", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "m"}}}}}
	dir := t.TempDir()
	ks, _ := auth.Open(dir)
	st, _ := store.OpenJSONL(dir)
	t.Cleanup(func() { st.Close() })
	cfg.ApplyDefaults()
	mk, _ := managed.ParseMasterKey(managed.NewMasterKey())
	mgr, err := managed.Open(dir, cfg, mk)
	if err != nil {
		t.Fatal(err)
	}
	rt := router.New(mgr.Effective(), router.Options{})
	mgr.Attach(rt)
	s := &Server{Token: tok, Router: rt, Keys: ks, Store: st, Listen: "127.0.0.1:8787", Manager: mgr}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, ks
}

func call(t *testing.T, srv *httptest.Server, method, path, token, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestAPIRequiresToken(t *testing.T) {
	srv, _ := setup(t)
	for _, path := range []string{"/admin/api/overview", "/admin/api/providers", "/admin/api/keys", "/admin/api/requests"} {
		if r, _ := call(t, srv, "GET", path, "", ""); r.StatusCode != 401 {
			t.Errorf("%s without token: %d", path, r.StatusCode)
		}
		if r, _ := call(t, srv, "GET", path, "wrong-token-value", ""); r.StatusCode != 401 {
			t.Errorf("%s wrong token: %d", path, r.StatusCode)
		}
	}
	if r, _ := call(t, srv, "POST", "/admin/api/keys", "", `{"name":"x"}`); r.StatusCode != 401 {
		t.Error("creating a key must need the token")
	}
}

func TestStaticPageHasStrictHeaders(t *testing.T) {
	srv, _ := setup(t)
	r, body := call(t, srv, "GET", "/admin/", "", "")
	if r.StatusCode != 200 || !strings.Contains(body, "Archway") {
		t.Fatalf("%d", r.StatusCode)
	}
	csp := r.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers: %q", csp)
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, " style=") {
		t.Fatal("index.html must not use inline script or style (CSP)")
	}
	if r2, _ := call(t, srv, "GET", "/admin/app.js", "", ""); r2.StatusCode != 200 {
		t.Fatal("app.js not served")
	}
}

func TestKeyLifecycleNeverLeaksHash(t *testing.T) {
	srv, ks := setup(t)
	r, body := call(t, srv, "POST", "/admin/api/keys", tok, `{"name":"hermes"}`)
	if r.StatusCode != 200 {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	var created struct{ ID, Key string }
	json.Unmarshal([]byte(strings.ReplaceAll(strings.ReplaceAll(body, `"id"`, `"ID"`), `"key"`, `"Key"`)), &created)
	if !strings.HasPrefix(created.Key, "lr-") {
		t.Fatalf("key = %q", created.Key)
	}
	if _, ok := ks.Authenticate(created.Key); !ok {
		t.Fatal("created key should authenticate")
	}
	_, list := call(t, srv, "GET", "/admin/api/keys", tok, "")
	if strings.Contains(list, "hash") || strings.Contains(list, created.Key) {
		t.Fatalf("list leaks secrets: %s", list)
	}
	if r, _ := call(t, srv, "POST", "/admin/api/keys/"+created.ID+"/revoke", tok, ""); r.StatusCode != 200 {
		t.Fatal("revoke failed")
	}
	if _, ok := ks.Authenticate(created.Key); ok {
		t.Fatal("revoked key must not authenticate")
	}
	if r, _ := call(t, srv, "POST", "/admin/api/keys", tok, `{"name":"  "}`); r.StatusCode != 400 {
		t.Fatal("blank name should be rejected")
	}
}

func TestOverviewProvidersCombosAndPlayground(t *testing.T) {
	srv, _ := setup(t)
	_, ov := call(t, srv, "GET", "/admin/api/overview", tok, "")
	if !strings.Contains(ov, `"providers_total":1`) || !strings.Contains(ov, `"requests_seen":false`) {
		t.Fatalf("overview = %s", ov)
	}
	_, pv := call(t, srv, "GET", "/admin/api/providers", tok, "")
	if !strings.Contains(pv, `"daily_requests":10`) || !strings.Contains(pv, `"breaker":"closed"`) {
		t.Fatalf("providers = %s", pv)
	}
	_, cb := call(t, srv, "GET", "/admin/api/combos", tok, "")
	if !strings.Contains(cb, `"target":"p/m"`) {
		t.Fatalf("combos = %s", cb)
	}
	_, tr := call(t, srv, "POST", "/admin/api/test", tok, `{"model":"c","prompt":"ping"}`)
	if !strings.Contains(tr, `"ok":true`) || !strings.Contains(tr, "pong") {
		t.Fatalf("test = %s", tr)
	}
	_, bad := call(t, srv, "POST", "/admin/api/test", tok, `{"model":"nope","prompt":"x"}`)
	if !strings.Contains(bad, `"ok":false`) {
		t.Fatalf("bad test = %s", bad)
	}
	_, rq := call(t, srv, "GET", "/admin/api/requests", tok, "")
	if strings.TrimSpace(rq) != "[]" {
		t.Fatalf("empty requests should be [], got %s", rq)
	}
}

func TestEditEndpointsNeedTokenAndNeverReturnKeys(t *testing.T) {
	srv, _ := setup(t)
	for _, c := range [][2]string{{"GET", "/admin/api/config"}, {"POST", "/admin/api/providers"}, {"DELETE", "/admin/api/providers/x"}, {"PUT", "/admin/api/combos/x"}, {"DELETE", "/admin/api/combos/x"}} {
		if r, _ := call(t, srv, c[0], c[1], "", `{}`); r.StatusCode != 401 {
			t.Errorf("%s %s without token: %d", c[0], c[1], r.StatusCode)
		}
	}
	r, body := call(t, srv, "POST", "/admin/api/providers", tok, `{"name":"groq","base_url":"https://api.groq.com/openai/v1","keys":["gsk_supersecret1234"],"daily_requests":100}`)
	if r.StatusCode != 200 {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	_, cfgJSON := call(t, srv, "GET", "/admin/api/config", tok, "")
	if strings.Contains(cfgJSON, "supersecret") || !strings.Contains(cfgJSON, `"...1234"`) || !strings.Contains(cfgJSON, `"key_storage":true`) {
		t.Fatalf("config view: %s", cfgJSON)
	}
	// live immediately: provider status shows 1 key
	_, pv := call(t, srv, "GET", "/admin/api/providers", tok, "")
	if !strings.Contains(pv, `"name":"groq"`) || !strings.Contains(pv, `"daily_requests":100`) {
		t.Fatalf("not live: %s", pv)
	}
	if r, b := call(t, srv, "PUT", "/admin/api/combos/free", tok, `{"strategy":"last-good","targets":[{"provider":"groq","model":"llama"},{"provider":"p","model":"m"}]}`); r.StatusCode != 200 {
		t.Fatalf("combo: %d %s", r.StatusCode, b)
	}
	_, cb := call(t, srv, "GET", "/admin/api/combos", tok, "")
	if !strings.Contains(cb, `"name":"free"`) {
		t.Fatalf("combo not live: %s", cb)
	}
	// errors are 400 with a message, and file-defined entries are protected
	if r, b := call(t, srv, "PUT", "/admin/api/combos/c", tok, `{"targets":[{"provider":"p","model":"m"}]}`); r.StatusCode != 400 || !strings.Contains(b, "config.json") {
		t.Fatalf("file combo edit: %d %s", r.StatusCode, b)
	}
	if r, b := call(t, srv, "DELETE", "/admin/api/providers/groq", tok, ""); r.StatusCode != 400 || !strings.Contains(b, "free") {
		t.Fatalf("in-use delete: %d %s", r.StatusCode, b)
	}
	call(t, srv, "DELETE", "/admin/api/combos/free", tok, "")
	if r, _ := call(t, srv, "DELETE", "/admin/api/providers/groq", tok, ""); r.StatusCode != 200 {
		t.Fatal("delete after combo removal should work")
	}
}

func TestEmptyConfigReturnsEmptyArraysNotNull(t *testing.T) {
	srv, _ := setup(t)
	// remove everything the setup created is not possible (file config), so check a fresh empty router
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	rt := router.New(cfg, router.Options{})
	if len(rt.Providers()) != 0 || rt.Providers() == nil || rt.Combos() == nil {
		t.Fatal("empty status lists must be non-nil so JSON encodes []")
	}
	_ = srv
}

func TestOverviewSeriesClientsAndRequestsView(t *testing.T) {
	srv, ks := setup(t)
	_, _, _ = ks.Create("hermes", nil)
	list, _ := ks.List()
	// write records directly through the store behind the server via the playground-free path: use test endpoint for routing,
	// and the keys API for usage. Records are written by api handlers, so here we check shape on an empty log.
	_, ov := call(t, srv, "GET", "/admin/api/overview", tok, "")
	var o struct {
		Series  []map[string]any `json:"series"`
		Clients []any            `json:"clients"`
	}
	if err := json.Unmarshal([]byte(ov), &o); err != nil || len(o.Series) != 24 || o.Clients == nil {
		t.Fatalf("overview shape: %v %s", err, ov)
	}
	_, ks2 := call(t, srv, "GET", "/admin/api/keys", tok, "")
	if !strings.Contains(ks2, `"requests_24h":0`) || !strings.Contains(ks2, `"last_used":null`) || !strings.Contains(ks2, list[0].ID) {
		t.Fatalf("keys view: %s", ks2)
	}
}

func TestModelsEndpoint(t *testing.T) {
	srv, _ := setup(t)
	// the fake provider in setup answers every path with a chat body, so /models is not OpenAI-style JSON
	r, body := call(t, srv, "GET", "/admin/api/models?provider=p", tok, "")
	if r.StatusCode != 502 || !strings.Contains(body, "error") {
		t.Fatalf("%d %s", r.StatusCode, body)
	}
	if r, _ := call(t, srv, "GET", "/admin/api/models?provider=ghost", tok, ""); r.StatusCode != 502 {
		t.Fatalf("unknown provider: %d", r.StatusCode)
	}
	if r, _ := call(t, srv, "GET", "/admin/api/models?provider=p", "", ""); r.StatusCode != 401 {
		t.Fatal("models endpoint needs the token")
	}
}

func TestAliasCRUD(t *testing.T) {
	srv, _ := setup(t)
	// list is empty at first
	r, body := call(t, srv, "GET", "/admin/api/aliases", tok, "")
	if r.StatusCode != 200 || !strings.Contains(body, `"aliases":{}`) {
		t.Fatalf("empty aliases: %d %s", r.StatusCode, body)
	}
	// create
	r, body = call(t, srv, "POST", "/admin/api/aliases", tok, `{"aliases":{"claude-opus-*":"smart","claude-haiku-*":"fast"}}`)
	if r.StatusCode != 200 {
		t.Fatalf("create alias: %d %s", r.StatusCode, body)
	}
	// list now has both, sources say ui
	r, body = call(t, srv, "GET", "/admin/api/aliases", tok, "")
	for _, want := range []string{`"claude-opus-*":"smart"`, `"claude-haiku-*":"fast"`, `"claude-opus-*":"ui"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("alias list missing %q: %s", want, body)
		}
	}
	// replace with a smaller set deletes the rest
	r, body = call(t, srv, "POST", "/admin/api/aliases", tok, `{"aliases":{"claude-opus-*":"smart"}}`)
	if r.StatusCode != 200 {
		t.Fatalf("replace alias: %d %s", r.StatusCode, body)
	}
	r, body = call(t, srv, "GET", "/admin/api/aliases", tok, "")
	if strings.Contains(body, "claude-haiku-*") {
		t.Fatal("replaced alias set should not contain the removed alias: " + body)
	}
	if !strings.Contains(body, `"claude-opus-*":"smart"`) {
		t.Fatal("kept alias missing: " + body)
	}
	// bad pattern is rejected
	r, body = call(t, srv, "POST", "/admin/api/aliases", tok, `{"aliases":{"[":"smart"}}`)
	if r.StatusCode != 400 {
		t.Fatalf("bad alias pattern: %d %s", r.StatusCode, body)
	}
	r, body = call(t, srv, "POST", "/admin/api/aliases", "", "")
	if r.StatusCode != 401 {
		t.Fatal("alias write needs the token")
	}
}

func TestBudgetAPI(t *testing.T) {
	srv, _ := setup(t)
	r, body := call(t, srv, "GET", "/admin/api/budget", tok, "")
	if r.StatusCode != 200 {
		t.Fatalf("get budget: %d %s", r.StatusCode, body)
	}
	// no caps -> zero budget with the default 80% warning share
	for _, want := range []string{`"daily_usd":0`, `"monthly_usd":0`, `"warning_pct":80`} {
		if !strings.Contains(body, want) {
			t.Fatalf("empty budget missing %q: %s", want, body)
		}
	}
	// set global caps + warning_pct
	r, body = call(t, srv, "PUT", "/admin/api/budget", tok, `{"budget":{"daily_usd":5,"monthly_usd":50,"warning_pct":90,"keys":{"k1":{"daily_usd":1}},"combos":{"c":{"monthly_usd":2}}}}`)
	if r.StatusCode != 200 {
		t.Fatalf("put budget: %d %s", r.StatusCode, body)
	}
	r, body = call(t, srv, "GET", "/admin/api/budget", tok, "")
	for _, want := range []string{`"daily_usd":5`, `"monthly_usd":50`, `"warning_pct":90`, `"k1"`, `"monthly_usd":2`} {
		if !strings.Contains(body, want) {
			t.Fatalf("budget missing %q: %s", want, body)
		}
	}
	// negative cap rejected
	r, body = call(t, srv, "PUT", "/admin/api/budget", tok, `{"budget":{"daily_usd":-1}}`)
	if r.StatusCode != 400 {
		t.Fatalf("negative cap: %d %s", r.StatusCode, body)
	}
	r, body = call(t, srv, "PUT", "/admin/api/budget", "", "")
	if r.StatusCode != 401 {
		t.Fatal("budget write needs the token")
	}
}

func TestCreateOnlyComboDoesNotOverwrite(t *testing.T) {
	srv, _ := setup(t)
	body := `{"strategy":"priority","targets":[{"provider":"p","model":"first"}]}`
	create := func(name, body string) int {
		req, _ := http.NewRequest("POST", srv.URL+"/admin/api/combos/"+name, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	if got := create("new", body); got != 200 {
		t.Fatal(got)
	}
	if got := create("new", strings.ReplaceAll(body, "first", "second")); got != 412 {
		t.Fatal(got)
	}
	if got := create("c", body); got != 412 {
		t.Fatal(got)
	}
	_, view := call(t, srv, "GET", "/admin/api/config", tok, "")
	if !strings.Contains(view, `"model":"first"`) || strings.Contains(view, `"model":"second"`) {
		t.Fatal(view)
	}
	// Legacy PUT retains its existing upsert semantics.
	if res, _ := call(t, srv, "PUT", "/admin/api/combos/new", tok, strings.ReplaceAll(body, "first", "second")); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
}
