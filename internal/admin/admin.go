// Package admin serves the embedded dashboard and its JSON API. It is only
// mounted when ARCHWAY_ADMIN_TOKEN is set, and every API call needs that token.
package admin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/discover"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/localruntime"
	"github.com/example/archway/internal/managed"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

//go:embed web
var webFS embed.FS

type Server struct {
	Token  string
	Router *router.Router
	Keys   *auth.Keys
	Store  store.Store
	// Bodies is the opt-in body log. Nil when body logging is disabled.
	Bodies *store.BodyStore
	Listen string // shown in connect snippets
	// Manager applies provider and combo edits. Nil disables editing.
	Manager *managed.Manager
	// Budget is shown on the overview. Nil or without caps hides it.
	Budget  *budget.Guard
	Runtime *localruntime.Service
}

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.StripPrefix("/admin/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("GET /admin/", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /admin/api/overview", s.guard(s.overview))
	mux.HandleFunc("GET /admin/api/providers", s.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.Router.Providers()) }))
	mux.HandleFunc("GET /admin/api/combos", s.guard(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.Router.Combos()) }))
	mux.HandleFunc("GET /admin/api/requests", s.guard(s.requests))
	mux.HandleFunc("GET /admin/api/keys", s.guard(s.listKeys))
	mux.HandleFunc("POST /admin/api/keys", s.guard(s.createKey))
	mux.HandleFunc("POST /admin/api/keys/{id}/revoke", s.guard(s.revokeKey))
	mux.HandleFunc("POST /admin/api/test", s.guard(s.test))
	mux.HandleFunc("GET /admin/api/models", s.guard(s.models))
	mux.HandleFunc("GET /admin/api/config", s.guard(s.getConfig))
	mux.HandleFunc("POST /admin/api/providers", s.guard(s.upsertProvider))
	mux.HandleFunc("DELETE /admin/api/providers/{name}", s.guard(s.deleteProvider))
	mux.HandleFunc("GET /admin/api/discover", s.guard(s.discover))
	mux.HandleFunc("PUT /admin/api/combos/{name}", s.guard(s.upsertCombo))
	mux.HandleFunc("POST /admin/api/combos/{name}", s.guard(s.upsertCombo))
	mux.HandleFunc("DELETE /admin/api/combos/{name}", s.guard(s.deleteCombo))
	mux.HandleFunc("GET /admin/api/aliases", s.guard(s.getAliases))
	mux.HandleFunc("POST /admin/api/aliases", s.guard(s.putAliases))
	mux.HandleFunc("GET /admin/api/budget", s.guard(s.getBudget))
	mux.HandleFunc("PUT /admin/api/budget", s.guard(s.putBudget))
	mux.HandleFunc("GET /admin/api/freetiers", s.guard(s.freeTiers))
	mux.HandleFunc("GET /admin/api/bodies/{id}", s.guard(s.getBody))
	mux.HandleFunc("GET /admin/api/runtime/status", s.guard(s.runtimeAPI))
	mux.HandleFunc("GET /admin/api/runtime/operation", s.guard(s.runtimeAPI))
	mux.HandleFunc("POST /admin/api/runtime/start", s.guard(s.runtimeAPI))
	mux.HandleFunc("POST /admin/api/runtime/cancel", s.guard(s.runtimeAPI))
	return mux
}

func (s *Server) guard(h http.HandlerFunc) http.HandlerFunc {
	want := sha256.Sum256([]byte(s.Token))
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		got := sha256.Sum256([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			time.Sleep(300 * time.Millisecond) // slow down guessing
			writeErr(w, http.StatusUnauthorized, "admin token required")
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	recs, err := s.Store.Since(time.Now().Add(-24 * time.Hour))
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	names := map[string]string{}
	if ks, err := s.Keys.List(); err == nil {
		for _, k := range ks {
			names[k.ID] = k.Name
		}
	}
	type client struct {
		store.KeyUsage
		Name string `json:"name"`
	}
	clients := []client{}
	for _, u := range store.ByKey(recs) {
		n := names[u.KeyID]
		if n == "" {
			n = u.KeyID
		}
		clients = append(clients, client{u, n})
	}
	summary := store.Summarize(recs)
	var total store.Row
	for _, x := range summary {
		total.Requests += x.Requests
		total.Errors += x.Errors
		total.ClientErrors += x.ClientErrors
		total.TokensIn += x.TokensIn
		total.TokensOut += x.TokensOut
		total.CostUSD += x.CostUSD
	}
	keys, _ := s.Keys.List()
	active := 0
	for _, k := range keys {
		if !k.Revoked {
			active++
		}
	}
	provs := s.Router.Providers()
	withKeys := 0
	for _, p := range provs {
		if p.Keys > 0 {
			withKeys++
		}
	}
	var bud map[string]any
	if s.Budget.Enabled() {
		d, m := s.Budget.Spend()
		caps := s.Budget.Caps()
		bud = map[string]any{"daily_usd": caps.DailyUSD, "monthly_usd": caps.MonthlyUSD, "spent_day": d, "spent_month": m,
			"strict": s.Router.StrictBudget(), "warning_pct": caps.WarningPct, "warning": s.Budget.Warning(), "keys": caps.Keys, "combos": caps.Combos}
	}
	writeJSON(w, map[string]any{
		"budget": bud, "total": total, "targets": summary, "providers": provs,
		"series": store.Hourly(recs, time.Now(), 24), "clients": clients,
		"setup": map[string]any{
			"network_policy":  s.Router.NetworkPolicy(),
			"providers_total": len(provs), "providers_with_keys": withKeys,
			"client_keys": active, "requests_seen": total.Requests > 0, "listen": s.Listen,
			"combos": s.Router.Combos(),
		},
	})
}

func (s *Server) requests(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 1000 {
		n = 200
	}
	recs, err := s.Store.Recent(n)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	names := map[string]string{}
	if ks, err := s.Keys.List(); err == nil {
		for _, k := range ks {
			names[k.ID] = k.Name
		}
	}
	type view struct {
		store.Record
		KeyName string `json:"client_key_name"`
		Class   string `json:"class"`
	}
	out := make([]view, 0, len(recs))
	for i := len(recs) - 1; i >= 0; i-- { // newest first
		n := names[recs[i].KeyID]
		if n == "" {
			n = recs[i].KeyID
		}
		out = append(out, view{recs[i], n, store.Classify(recs[i])})
	}
	writeJSON(w, out)
}

func (s *Server) listKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Keys.List()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	type view struct {
		ID            string     `json:"id"`
		Name          string     `json:"name"`
		Combos        []string   `json:"allowed_combos"`
		Providers     []string   `json:"allowed_providers,omitempty"`
		NetworkPolicy string     `json:"network_policy,omitempty"`
		Created       time.Time  `json:"created"`
		Revoked       bool       `json:"revoked"`
		Requests      int        `json:"requests_24h"`
		LastUsed      *time.Time `json:"last_used"`
	}
	usage := map[string]store.KeyUsage{}
	if all, err := s.Store.Recent(0); err == nil {
		cut := time.Now().Add(-24 * time.Hour)
		for _, u := range store.ByKey(all) {
			usage[u.KeyID] = u // keeps last_used for every key ever seen
		}
		for _, u := range store.ByKey(filterSince(all, cut)) {
			x := usage[u.KeyID]
			x.Requests = u.Requests // 24h count only
			usage[u.KeyID] = x
		}
	}
	out := []view{}
	for _, k := range keys { // hashes never leave the server
		v := view{ID: k.ID, Name: k.Name, Combos: k.AllowedCombos, Providers: k.AllowedProviders, NetworkPolicy: k.NetworkPolicy, Created: k.Created, Revoked: k.Revoked}
		if u, ok := usage[k.ID]; ok {
			v.Requests = u.Requests
			t := u.Last
			v.LastUsed = &t
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

func (s *Server) createKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name          string   `json:"name"`
		Combos        []string `json:"allowed_combos"`
		Providers     []string `json:"allowed_providers"`
		NetworkPolicy string   `json:"network_policy"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Name) == "" {
		writeErr(w, 400, "name is required")
		return
	}
	scope := auth.Key{AllowedProviders: in.Providers, NetworkPolicy: in.NetworkPolicy}
	if err := scope.ValidatePolicy(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	token, k, err := s.Keys.CreateScoped(strings.TrimSpace(in.Name), in.Combos, in.Providers, in.NetworkPolicy)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"id": k.ID, "name": k.Name, "key": token}) // shown once
}

func (s *Server) revokeKey(w http.ResponseWriter, r *http.Request) {
	if err := s.Keys.Revoke(r.PathValue("id")); err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// test sends one short prompt through a combo (or provider/model) so the
// router can be checked without a client key.
func (s *Server) test(w http.ResponseWriter, r *http.Request) {
	if s.Router.StrictBudget() {
		writeErr(w, 403, "admin test is disabled in strict budget mode; use an authenticated /v1 request")
		return
	}
	var in struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || in.Model == "" || in.Prompt == "" {
		writeErr(w, 400, "model and prompt are required")
		return
	}
	body, _ := json.Marshal(map[string]any{"model": in.Model, "max_tokens": 300,
		"messages": []map[string]string{{"role": "user", "content": in.Prompt}}})
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	start := time.Now()
	out, err := s.Router.Dispatch(ctx, in.Model, body)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "latency_ms": time.Since(start).Milliseconds()})
		return
	}
	defer out.Resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(out.Resp.Body, 1<<20))
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(b, &resp)
	res := map[string]any{"ok": out.Resp.StatusCode/100 == 2, "target": out.Target.String(), "status": out.Resp.StatusCode,
		"latency_ms": time.Since(start).Milliseconds()}
	if len(resp.Choices) > 0 {
		res["text"] = resp.Choices[0].Message.Content
	}
	if resp.Error.Message != "" {
		res["error"] = resp.Error.Message
	}
	writeJSON(w, res)
}

// ---- Editing providers and combos (UI-managed entries only) ----

func (s *Server) editable(w http.ResponseWriter) bool {
	if s.Manager == nil {
		writeErr(w, http.StatusNotImplemented, "editing is not enabled")
		return false
	}
	return true
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	writeJSON(w, s.Manager.View())
}

func (s *Server) upsertProvider(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	var in managed.ProviderInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, 400, "invalid JSON body")
		return
	}
	if err := s.Manager.UpsertProvider(in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	if err := s.Manager.DeleteProvider(r.PathValue("name")); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) upsertCombo(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	var in struct {
		Strategy string          `json:"strategy"`
		Targets  []config.Target `json:"targets"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, 400, "invalid JSON body")
		return
	}
	combo := config.Combo{Name: r.PathValue("name"), Strategy: in.Strategy, Targets: in.Targets}
	save := s.Manager.UpsertCombo
	if r.Method == http.MethodPost {
		save = s.Manager.CreateCombo
	}
	if err := save(combo); err != nil {
		if errors.Is(err, managed.ErrComboExists) {
			writeErr(w, 412, "combo already exists")
			return
		}
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	if s.Router.NetworkPolicy() == egress.CloudOnly {
		writeErr(w, 403, "local discovery disabled by network policy")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	writeJSON(w, discover.Detect(ctx, discover.Defaults))
}

func (s *Server) deleteCombo(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	if err := s.Manager.DeleteCombo(r.PathValue("name")); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---- Aliases, budget and free-tier reference (UI editing) ----

func (s *Server) getAliases(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	aliases := s.Manager.Aliases()
	sources := map[string]string{}
	for pat := range aliases {
		sources[pat] = s.Manager.AliasSource(pat)
	}
	writeJSON(w, map[string]any{"aliases": aliases, "sources": sources})
}

func (s *Server) putAliases(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	var in struct {
		Aliases map[string]string `json:"aliases"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, 400, "invalid JSON body")
		return
	}
	if err := s.Manager.SetAliases(in.Aliases); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) getBudget(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	b := s.Manager.Budget()
	writeJSON(w, map[string]any{"budget": b})
}

func (s *Server) putBudget(w http.ResponseWriter, r *http.Request) {
	if !s.editable(w) {
		return
	}
	var in struct {
		Budget config.Budget `json:"budget"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, 400, "invalid JSON body")
		return
	}
	if err := s.Manager.SetBudget(in.Budget); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// freeTiers lists documented free-tier limits, matched against the live
// providers by host so the tracker page can pair them with real usage.
func (s *Server) freeTiers(w http.ResponseWriter, r *http.Request) {
	live := map[string]bool{}
	for _, p := range s.Router.Providers() {
		if u, err := url.Parse(p.BaseURL); err == nil {
			live[u.Host] = true
		}
	}
	out := []map[string]any{}
	for _, ft := range managed.FreeTiers {
		entry := map[string]any{"provider": ft.Provider, "host": ft.Host, "label": ft.Label, "note": ft.Note,
			"daily_requests": ft.DailyRequests, "daily_tokens": ft.DailyTokens, "rpm": ft.RPM, "source": ft.Source,
			"active": live[ft.Host]}
		out = append(out, entry)
	}
	writeJSON(w, out)
}

// getBody returns a previously stored request body by ID. Only available when
// body logging is enabled.
func (s *Server) getBody(w http.ResponseWriter, r *http.Request) {
	if s.Bodies == nil {
		writeErr(w, http.StatusNotImplemented, "body logging is not enabled")
		return
	}
	id := r.PathValue("id")
	body, ok := s.Bodies.Get(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "body not found")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

func filterSince(recs []store.Record, t time.Time) []store.Record {
	var out []store.Record
	for _, r := range recs {
		if !r.TS.Before(t) {
			out = append(out, r)
		}
	}
	return out
}

// models lists what a provider offers, so the combo editor can suggest real
// model names instead of relying on typed-in ones.
func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("provider")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	catalog, err := s.Router.ModelCatalog(ctx, name)
	if err != nil {
		if errors.Is(err, egress.ErrDenied) {
			writeErr(w, 403, "provider network policy denied")
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	ids := make([]string, 0, len(catalog))
	for _, m := range catalog {
		ids = append(ids, m.ID)
	}
	writeJSON(w, map[string]any{"provider": name, "models": ids, "catalog": catalog})
}
