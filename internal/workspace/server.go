// Package workspace provides an isolated, loopback-only UI bridge to the
// existing Archway gateway. It is not a general-purpose HTTP proxy.
package workspace

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed web/index.html web/app.js web/style.css web/icon.svg web/stream.mjs web/history.mjs web/models.mjs
var assets embed.FS

const maxRequest = 2 << 20

type bridge struct {
	gateway      *url.URL
	host, origin string
	client       *http.Client
	history      *historyStore
	historyToken string
}

func loopbackHost(host string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(h)
	n, perr := strconv.Atoi(p)
	return err == nil && ip.Zone() == "" && ip.IsLoopback() && perr == nil && n > 0 && n <= 65535
}

// New requires explicit numeric loopback endpoints. Host pinning blocks
// DNS-rebinding requests; the custom header and Origin check block cross-site
// browser API calls. The workspace does not store keys or plaintext transcripts.
func New(gateway, host string) (http.Handler, error) { return NewWithHistory(gateway, host, "", "") }

func NewWithHistory(gateway, host, historyPath, historyToken string) (http.Handler, error) {
	u, err := url.Parse(gateway)
	if err != nil || u.Scheme != "http" || !loopbackHost(u.Host) || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/" && u.Path != "/v1" && u.Path != "/v1/") {
		return nil, errors.New("gateway must be an HTTP numeric loopback URL with explicit port")
	}
	if !loopbackHost(host) || u.Host == host {
		return nil, errors.New("workspace host must be numeric loopback and distinct from the gateway")
	}
	u.Path = ""
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ResponseHeaderTimeout: 90 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          8,
		MaxConnsPerHost:       16,
	}
	b := &bridge{gateway: u, host: host, origin: "http://" + host, client: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if historyPath != "" && len(historyToken) < 32 {
		return nil, errors.New("history access token required")
	}
	b.historyToken = historyToken
	b.history, err = newHistory(historyPath)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	if r.Host != b.host {
		fail(w, 403, "unexpected workspace host")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		if r.Header.Get("X-Archway-Workspace") != "1" || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != b.origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			fail(w, 403, "workspace origin required")
			return
		}
		if r.URL.Path == "/api/history" {
			b.historyAPI(w, r)
			return
		}
		b.api(w, r)
		return
	}
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	files := map[string]string{"/": "index.html", "/app.js": "app.js", "/style.css": "style.css", "/icon.svg": "icon.svg", "/stream.mjs": "stream.mjs", "/history.mjs": "history.mjs", "/models.mjs": "models.mjs"}
	name, ok := files[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := assets.ReadFile("web/" + name)
	if err != nil {
		fail(w, 500, "workspace resource unavailable")
		return
	}
	contentType := map[string]string{"index.html": "text/html; charset=utf-8", "app.js": "text/javascript; charset=utf-8", "style.css": "text/css; charset=utf-8", "icon.svg": "image/svg+xml", "stream.mjs": "text/javascript; charset=utf-8", "history.mjs": "text/javascript; charset=utf-8", "models.mjs": "text/javascript; charset=utf-8"}[name]
	h.Set("Content-Type", contentType)
	w.Write(body)
}

func fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
}

func (b *bridge) api(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/productivity" || r.URL.Path == "/api/productivity/templates" {
		b.productivityAPI(w, r)
		return
	}
	var path, method string
	admin := false
	switch r.URL.Path {
	case "/api/health":
		path, method = "/healthz", http.MethodGet
	case "/api/models":
		path, method = "/v1/models", http.MethodGet
	case "/api/capabilities":
		path, method = "/v1/archway/capabilities", http.MethodGet
	case "/api/runtime/status":
		path, method, admin = "/admin/api/runtime/status", http.MethodGet, true
	case "/api/runtime/operation":
		path, method, admin = "/admin/api/runtime/operation", http.MethodGet, true
	case "/api/runtime/start":
		path, method, admin = "/admin/api/runtime/start", http.MethodPost, true
	case "/api/runtime/cancel":
		path, method, admin = "/admin/api/runtime/cancel", http.MethodPost, true
	case "/api/provider-config":
		path, method, admin = "/admin/api/config", http.MethodGet, true
	case "/api/provider-save":
		path, method, admin = "/admin/api/providers", http.MethodPost, true
	case "/api/provider-models":
		path, method, admin = "/admin/api/models", http.MethodGet, true
	case "/api/route-save":
		name := r.URL.Query().Get("name")
		if !validName(name) {
			fail(w, 400, "invalid route name")
			return
		}
		path, method, admin = "/admin/api/combos/"+name, http.MethodPost, true
	case "/api/chat":
		path, method = "/v1/chat/completions", http.MethodPost
	default:
		fail(w, 404, "unknown workspace endpoint")
		return
	}
	if r.Method != method {
		fail(w, 405, "method not allowed")
		return
	}
	authHeader := r.Header.Get("Authorization")
	if admin {
		authHeader = r.Header.Get("X-Archway-Admin")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			fail(w, 401, "gateway admin token required")
			return
		}
	}
	if r.URL.Path != "/api/health" && !strings.HasPrefix(authHeader, "Bearer ") {
		fail(w, 401, "gateway client key required")
		return
	}
	target := *b.gateway
	target.Path = path
	if r.URL.Path == "/api/capabilities" {
		model := r.URL.Query().Get("model")
		if model == "" || len(model) > 1024 {
			fail(w, 400, "model required")
			return
		}
		target.RawQuery = url.Values{"model": {model}}.Encode()
	}
	if r.URL.Path == "/api/provider-models" {
		name := r.URL.Query().Get("provider")
		if name == "" || len(name) > 1024 {
			fail(w, 400, "invalid provider name")
			return
		}
		target.RawQuery = url.Values{"provider": {name}}.Encode()
	}
	var input io.Reader
	localModel := ""
	if admin && (method == http.MethodPost || method == http.MethodPut) {
		raw, err := adminBody(w, r)
		if err != nil {
			return
		}
		input = bytes.NewReader(raw)
	} else if method == http.MethodPost {
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/json" {
			fail(w, 415, "JSON required")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
		if err != nil {
			fail(w, 413, "request exceeds workspace size limit")
			return
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			Stream    bool `json:"stream"`
			MaxTokens *int `json:"max_tokens,omitempty"`
		}
		if len(raw) == 0 || json.Unmarshal(raw, &req) != nil || req.Model == "" || len(req.Messages) == 0 || !req.Stream {
			fail(w, 400, "model, messages and stream=true are required")
			return
		}
		if len(req.Model) > 1024 || len(req.Messages) > 120 {
			fail(w, 400, "model or conversation exceeds workspace limit")
			return
		}
		for _, message := range req.Messages {
			if (message.Role != "user" && message.Role != "assistant") || strings.TrimSpace(message.Content) == "" {
				fail(w, 400, "only non-empty user and assistant text messages are supported")
				return
			}
		}
		if req.MaxTokens != nil && (*req.MaxTokens < 1 || *req.MaxTokens > 131072) {
			fail(w, 400, "invalid max_tokens")
			return
		}
		// Re-encode only supported fields; do not allow arbitrary gateway options.
		localModel = req.Model
		payload := map[string]any{"model": req.Model, "messages": req.Messages, "stream": true}
		if req.MaxTokens != nil {
			payload["max_tokens"] = *req.MaxTokens
		}
		inputBytes, err := json.Marshal(payload)
		if err != nil {
			fail(w, 400, "invalid chat request")
			return
		}
		input = bytes.NewReader(inputBytes)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	up, err := http.NewRequestWithContext(ctx, method, target.String(), input)
	if err != nil {
		fail(w, 500, "could not prepare gateway request")
		return
	}
	if r.URL.Path != "/api/health" {
		up.Header.Set("Authorization", authHeader)
	}
	if method == http.MethodPost || method == http.MethodPut {
		up.Header.Set("Content-Type", "application/json")
	}
	if r.URL.Path == "/api/chat" && r.Header.Get("X-Archway-Require-Local") == "1" {
		// Older gateway builds do not implement the header; verify advertised enforcement before forwarding.
		if !b.supportsLocal(ctx, authHeader, localModel) {
			fail(w, 403, "gateway does not verify local-only enforcement")
			return
		}
		up.Header.Set("X-Archway-Require-Local", "1")
	}

	resp, err := b.client.Do(up)
	if err != nil {
		fail(w, 502, "local gateway unavailable")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		fail(w, 502, "gateway redirect refused")
		return
	}
	if admin && resp.StatusCode/100 != 2 {
		fail(w, resp.StatusCode, "gateway rejected management request; check admin configuration and policy")
		return
	}
	for _, key := range []string{"Content-Type", "X-Archway-Target", "X-Archway-Budget-Warning"} {
		if v := resp.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	// Bound JSON responses; preserve SSE incrementally without buffering.
	if r.URL.Path != "/api/chat" || resp.StatusCode/100 != 2 {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
		if err != nil || len(raw) > 4<<20 {
			fail(w, 502, "gateway response unavailable or too large")
			return
		}
		if admin {
			raw, err = managementResponse(r.URL.Path, raw)
			if err != nil {
				fail(w, 502, "invalid management response")
				return
			}
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(resp.StatusCode)
		w.Write(raw)
		return
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "text/event-stream" {
		fail(w, 502, "gateway did not return an SSE stream")
		return
	}
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	buf := make([]byte, 16<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, e := w.Write(buf[:n]); e != nil {
				return
			}
			if e := rc.Flush(); e != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// A compatible gateway advertises both enforced policy and header support.
// The gateway rechecks the policy in the actual authenticated chat handler.
func (b *bridge) supportsLocal(ctx context.Context, authHeader, model string) bool {
	target := *b.gateway
	target.Path = "/v1/archway/capabilities"
	target.RawQuery = url.Values{"model": {model}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", authHeader)
	resp, err := b.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return false
	}
	var p struct {
		Supported bool   `json:"require_local_supported"`
		Gateway   string `json:"network_policy"`
		Client    string `json:"client_network_policy"`
	}
	return json.Unmarshal(raw, &p) == nil && p.Supported && (p.Gateway == "local_only" || p.Client == "local_only")
}
