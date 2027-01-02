// Package api exposes the OpenAI-compatible HTTP surface.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

const maxBody = 10 << 20

type Server struct {
	Router *router.Router
	Keys   *auth.Keys
	Store  store.Store
	// Bodies is the opt-in body log. Nil when body logging is disabled.
	Bodies *store.BodyStore
	// BodyLogsRedactKeys redacts values whose keys look like secrets before
	// storing. Set from config.BodyLogs.RedactKeys.
	BodyLogsRedactKeys bool
	// BodyLogsMaxBytes caps the stored body size. Set from
	// config.BodyLogs.MaxBytes.
	BodyLogsMaxBytes int64
	Log              *slog.Logger
	// StreamUsage injects stream_options.include_usage on streamed requests so
	// tokens can be counted. Clients then receive one extra final usage chunk.
	StreamUsage bool
	// Budget, when set, refuses requests (HTTP 402) once a spending cap is reached.
	Budget *budget.Guard
}

// logBody stores a redacted copy of the request body when body logging is
// enabled, and returns the body ID to link to the request log record.
func (s *Server) logBody(k *auth.Key, combo string, body []byte) string {
	if s.Bodies == nil || s.Router.Protected(k) {
		return ""
	}
	bodyToLog := body
	if s.BodyLogsRedactKeys {
		bodyToLog = store.RedactKeys(bodyToLog)
		if bodyToLog == nil {
			return ""
		}
	}
	if s.BodyLogsMaxBytes > 0 && int64(len(bodyToLog)) > s.BodyLogsMaxBytes {
		bodyToLog = bodyToLog[:s.BodyLogsMaxBytes]
	}
	return s.Bodies.Log(k.ID, combo, "", bodyToLog, s.BodyLogsMaxBytes)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /v1/models", s.withAuth(s.models))
	mux.HandleFunc("GET /v1/archway/capabilities", s.withAuth(s.capabilities))
	mux.HandleFunc("POST /v1/chat/completions", s.withAuth(s.chat))
	mux.HandleFunc("POST /v1/responses", s.withAuth(s.responses))
	mux.HandleFunc("POST /v1/embeddings", s.withAuth(s.embeddings))
	mux.HandleFunc("POST /v1/messages", s.withAuth(s.messages))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.withAuth(s.countTokens))
	return mux
}

// budgetPlan decides how the budget layer treats one request. blocked holds a
// 402 message when a cap is reached and no unpriced target can serve.
// skipPriced is set when a cap is reached but a free target exists, so the
// router falls back to free targets instead of refusing.
func (s *Server) budgetPlan(k *auth.Key, model string) (blocked string, skipPriced bool) {
	g := s.Budget
	if s.Router.StrictBudget() {
		return "", false
	}
	if !g.Enabled() {
		return "", false
	}
	msgs := []string{}
	if m := g.Check(); m != "" {
		msgs = append(msgs, m)
	}
	if m := g.CheckKey(k); m != "" {
		msgs = append(msgs, m)
	}
	if m := g.CheckCombo(model); m != "" {
		msgs = append(msgs, m)
	}
	if len(msgs) == 0 {
		return "", false
	}
	if s.Router.HasFreeTarget(model) {
		return "", true
	}
	return msgs[0], false
}

// budgetWarning is the header value shown when any cap is past its warning
// share. Empty when there is nothing to warn about.
func (s *Server) budgetWarning() string {
	if s.Budget == nil {
		return ""
	}
	return s.Budget.Warning()
}

type authed func(http.ResponseWriter, *http.Request, *auth.Key)

// withAuth is mandatory on every /v1 route. There is no "auth off" switch.
func (s *Server) withAuth(h authed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		k, ok := s.Keys.Authenticate(auth.TokenFromRequest(r))
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/v1/messages") {
				writeAnthropicErr(w, http.StatusUnauthorized, "missing or invalid API key")
				return
			}
			writeErr(w, http.StatusUnauthorized, "invalid_api_key", "missing or invalid API key")
			return
		}
		h(w, r, k)
	}
}

func (s *Server) models(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	names := s.Router.ComboNames()
	sort.Strings(names)
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	}
	data := []model{}
	for _, n := range names {
		if k.Allows(n) {
			data = append(data, model{n, "model", "archway"})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

// capabilities is additive and does not change the OpenAI model-list schema.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	name := r.URL.Query().Get("model")
	if name == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "model query parameter required")
		return
	}
	if !k.Allows(name) {
		writeErr(w, http.StatusForbidden, "permission_denied", "this key may not use that model")
		return
	}
	profile, ok := s.Router.DescribeRouteFor(name, k)
	if !ok {
		writeErr(w, http.StatusNotFound, "model_not_found", "unknown model or combo")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(profile)
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	private := r.Header.Get("X-Archway-Require-Protected") == "1"
	if private && !s.Router.Protected(k) {
		writeErr(w, 403, "permission_denied", "protected gateway or client policy required")
		return
	}
	if r.Header.Get("X-Archway-Require-Local") == "1" && s.Router.NetworkPolicy() != egress.LocalOnly && k.NetworkPolicy != egress.LocalOnly {
		writeErr(w, 403, "permission_denied", "local-only gateway or client policy required")
		return
	}
	start := time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large or unreadable")
		return
	}
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "body must be JSON with a model field")
		return
	}
	if !k.Allows(probe.Model) {
		writeErr(w, http.StatusForbidden, "permission_denied", "this key may not use that model")
		return
	}

	// Private RAG requests must preserve their complete source context and
	// cannot bypass operator trimming caps.
	if private {
		if cap, ok := s.Router.TrimTokens(probe.Model); ok && estimateTokens(raw) > cap {
			writeErr(w, 413, "context_limit", "private request exceeds route context limit")
			return
		}
	}
	// Only metadata is logged: never headers, keys or message content.
	rec := store.Record{TS: start.UTC(), KeyID: k.ID, Combo: probe.Model, Stream: probe.Stream}
	rec.BodyID = s.logBody(k, probe.Model, raw)
	defer func() {
		rec.LatencyMS = time.Since(start).Milliseconds()
		if s.Router.Protected(k) && rec.Err != "" {
			rec.Err = http.StatusText(rec.Status)
			if rec.Status/100 == 2 {
				rec.Err = "protected upstream stream interrupted"
			}
		}
		if err := s.Store.LogRequest(rec); err != nil {
			s.Log.Error("request log write failed", "err", err)
		}
	}()

	blocked, skipPriced := s.budgetPlan(k, probe.Model)
	if blocked != "" {
		rec.Status, rec.Err = http.StatusPaymentRequired, blocked
		writeErr(w, rec.Status, "budget_exceeded", blocked)
		return
	}
	if msg := s.budgetWarning(); msg != "" {
		w.Header().Set("X-Archway-Budget-Warning", msg)
	}
	// Token trimming: drop older messages when the combo has a trim_tokens cap
	// and the client did not send the bypass header. Trimmed before stream
	// options are added so the usage request lands on the reduced body.
	if maxTokens, ok := s.Router.TrimTokens(probe.Model); ok && r.Header.Get(bypassTrimHeader) == "" {
		if estimateTokens(raw) > maxTokens {
			trimmed, err := trimOpenAI(raw, maxTokens)
			if err == nil {
				raw = trimmed
			} else {
				s.Log.Warn("token trimming failed", "err", err)
			}
		}
	}
	if probe.Stream && s.StreamUsage {
		raw = withStreamUsage(raw)
	}
	pl := router.Payload{Kind: adapter.KindOpenAI, Body: raw, SkipPriced: skipPriced, TrackStream: probe.Stream}
	out, err := s.dispatch(r.Context(), k, probe.Model, pl, &rec)
	if err != nil {
		var af *router.AllFailedError
		switch {
		case errors.Is(err, budget.ErrDenied):
			rec.Status = http.StatusPaymentRequired
			writeErr(w, rec.Status, "budget_exceeded", err.Error())
		case errors.Is(err, budget.ErrLedger):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "budget_unavailable", err.Error())
		case errors.Is(err, egress.ErrDenied):
			rec.Status = http.StatusForbidden
			writeErr(w, rec.Status, "network_policy_denied", "provider network policy denied")
		case errors.Is(err, router.ErrCapability):
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "unsupported_capability", err.Error())
		case errors.Is(err, router.ErrNoCombo):
			rec.Status = http.StatusNotFound
			writeErr(w, rec.Status, "model_not_found", err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			rec.Status = http.StatusGatewayTimeout
			writeErr(w, rec.Status, "upstream_timeout", "upstream request deadline exceeded")
		case errors.Is(err, context.Canceled):
			rec.Status = 499
		case errors.As(err, &af):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "upstream_unavailable", err.Error())
		default:
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "invalid_request_error", err.Error())
		}
		rec.Err = err.Error()
		if af != nil {
			rec.Trail = af.Reasons
		}
		return
	}
	defer out.Resp.Body.Close()
	rec.Target = out.Target.String()
	rec.Status = out.Resp.StatusCode
	if out.Reservation != nil {
		rec.CostUSD = out.Reservation.ReservedUSD()
		rec.UsageConfidence = "reserved"
	}
	if len(out.Trail) > 1 {
		rec.Trail = out.Trail
	}

	h := w.Header()
	for _, name := range []string{"Content-Type", "Cache-Control"} {
		if out.Protected && name == "Cache-Control" {
			continue
		}
		if v := out.Resp.Header.Get(name); v != "" {
			h.Set(name, v)
		}
	}
	h.Set("X-Archway-Target", rec.Target)
	if probe.Stream {
		h.Set("X-Accel-Buffering", "no")
	}
	w.WriteHeader(out.Resp.StatusCode)

	var src io.Reader = out.Resp.Body
	var tap *usageTap
	if out.Resp.StatusCode/100 == 2 {
		tap = &usageTap{stream: probe.Stream}
		src = io.TeeReader(out.Resp.Body, tap)
	}
	n, err := copyFlush(w, src)
	rec.Bytes = n
	if tap != nil {
		s.account(out, tap, &rec, err == nil && r.Context().Err() == nil, false)
	}
	if err != nil && r.Context().Err() == nil {
		// Headers are gone, so we cannot switch targets mid-stream.
		rec.Err = "stream interrupted: " + err.Error()
		if out.Protected {
			rec.Err = "protected upstream stream interrupted"
		}
		if probe.Stream {
			w.Write([]byte("data: {\"error\":{\"message\":\"upstream stream interrupted\",\"type\":\"upstream_error\"}}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}
}

// responses serves the OpenAI Responses API (/v1/responses), for Codex and
// newer OpenAI clients. The body passes through to OpenAI-compatible
// providers with only the model rewritten; streaming is SSE passthrough.
func (s *Server) responses(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	start := time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large or unreadable")
		return
	}
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "body must be JSON with a model field")
		return
	}
	if !k.Allows(probe.Model) {
		writeErr(w, http.StatusForbidden, "permission_denied", "this key may not use that model")
		return
	}
	rec := store.Record{TS: start.UTC(), KeyID: k.ID, Combo: probe.Model, Stream: probe.Stream}
	rec.BodyID = s.logBody(k, probe.Model, raw)
	defer func() {
		rec.LatencyMS = time.Since(start).Milliseconds()
		if s.Router.Protected(k) && rec.Err != "" {
			rec.Err = http.StatusText(rec.Status)
			if rec.Status/100 == 2 {
				rec.Err = "protected upstream stream interrupted"
			}
		}
		if err := s.Store.LogRequest(rec); err != nil {
			s.Log.Error("request log write failed", "err", err)
		}
	}()
	blocked, skipPriced := s.budgetPlan(k, probe.Model)
	if blocked != "" {
		rec.Status, rec.Err = http.StatusPaymentRequired, blocked
		writeErr(w, rec.Status, "budget_exceeded", blocked)
		return
	}
	if msg := s.budgetWarning(); msg != "" {
		w.Header().Set("X-Archway-Budget-Warning", msg)
	}
	pl := router.Payload{Kind: adapter.KindResponses, Body: raw, SkipPriced: skipPriced, TrackStream: probe.Stream}
	out, err := s.dispatch(r.Context(), k, probe.Model, pl, &rec)
	if err != nil {
		var af *router.AllFailedError
		switch {
		case errors.Is(err, budget.ErrDenied):
			rec.Status = http.StatusPaymentRequired
			writeErr(w, rec.Status, "budget_exceeded", err.Error())
		case errors.Is(err, budget.ErrLedger):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "budget_unavailable", err.Error())
		case errors.Is(err, egress.ErrDenied):
			rec.Status = http.StatusForbidden
			writeErr(w, rec.Status, "network_policy_denied", "provider network policy denied")
		case errors.Is(err, router.ErrCapability):
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "unsupported_capability", err.Error())
		case errors.Is(err, router.ErrNoCombo):
			rec.Status = http.StatusNotFound
			writeErr(w, rec.Status, "model_not_found", err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			rec.Status = http.StatusGatewayTimeout
			writeErr(w, rec.Status, "upstream_timeout", "upstream request deadline exceeded")
		case errors.Is(err, context.Canceled):
			rec.Status = 499
		case errors.As(err, &af):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "upstream_unavailable", err.Error())
		default:
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "invalid_request_error", err.Error())
		}
		rec.Err = err.Error()
		if af != nil {
			rec.Trail = af.Reasons
		}
		return
	}
	defer out.Resp.Body.Close()
	rec.Target = out.Target.String()
	rec.Status = out.Resp.StatusCode
	if out.Reservation != nil {
		rec.CostUSD = out.Reservation.ReservedUSD()
		rec.UsageConfidence = "reserved"
	}
	if len(out.Trail) > 1 {
		rec.Trail = out.Trail
	}
	h := w.Header()
	for _, name := range []string{"Content-Type", "Cache-Control"} {
		if out.Protected && name == "Cache-Control" {
			continue
		}
		if v := out.Resp.Header.Get(name); v != "" {
			h.Set(name, v)
		}
	}
	h.Set("X-Archway-Target", rec.Target)
	if probe.Stream {
		h.Set("X-Accel-Buffering", "no")
	}
	w.WriteHeader(out.Resp.StatusCode)
	var src io.Reader = out.Resp.Body
	var tap *usageTap
	if out.Resp.StatusCode/100 == 2 {
		tap = &usageTap{stream: probe.Stream, protocol: protocolResponses}
		src = io.TeeReader(out.Resp.Body, tap)
	}
	n, err := copyFlush(w, src)
	rec.Bytes = n
	if tap != nil {
		s.account(out, tap, &rec, err == nil && r.Context().Err() == nil, false)
	}
	if err != nil && r.Context().Err() == nil {
		rec.Err = "stream interrupted: " + err.Error()
		if out.Protected {
			rec.Err = "protected upstream stream interrupted"
		}
		if probe.Stream {
			w.Write([]byte("event: error\ndata: {\"error\":{\"message\":\"upstream stream interrupted\",\"type\":\"upstream_error\"}}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}
}

// embeddings serves the OpenAI embeddings API (/v1/embeddings). The body
// passes through to the provider with only the model rewritten.
func (s *Server) embeddings(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	start := time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large or unreadable")
		return
	}
	var probe struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Model == "" {
		writeErr(w, http.StatusBadRequest, "invalid_request_error", "body must be JSON with a model field")
		return
	}
	if !k.Allows(probe.Model) {
		writeErr(w, http.StatusForbidden, "permission_denied", "this key may not use that model")
		return
	}
	rec := store.Record{TS: start.UTC(), KeyID: k.ID, Combo: probe.Model}
	rec.BodyID = s.logBody(k, probe.Model, raw)
	defer func() {
		rec.LatencyMS = time.Since(start).Milliseconds()
		if s.Router.Protected(k) && rec.Err != "" {
			rec.Err = http.StatusText(rec.Status)
			if rec.Status/100 == 2 {
				rec.Err = "protected upstream stream interrupted"
			}
		}
		if err := s.Store.LogRequest(rec); err != nil {
			s.Log.Error("request log write failed", "err", err)
		}
	}()
	blocked, skipPriced := s.budgetPlan(k, probe.Model)
	if blocked != "" {
		rec.Status, rec.Err = http.StatusPaymentRequired, blocked
		writeErr(w, rec.Status, "budget_exceeded", blocked)
		return
	}
	if msg := s.budgetWarning(); msg != "" {
		w.Header().Set("X-Archway-Budget-Warning", msg)
	}
	pl := router.Payload{Kind: adapter.KindEmbeddings, Body: raw, SkipPriced: skipPriced}
	out, err := s.dispatch(r.Context(), k, probe.Model, pl, &rec)
	if err != nil {
		var af *router.AllFailedError
		switch {
		case errors.Is(err, budget.ErrDenied):
			rec.Status = http.StatusPaymentRequired
			writeErr(w, rec.Status, "budget_exceeded", err.Error())
		case errors.Is(err, budget.ErrLedger):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "budget_unavailable", err.Error())
		case errors.Is(err, egress.ErrDenied):
			rec.Status = http.StatusForbidden
			writeErr(w, rec.Status, "network_policy_denied", "provider network policy denied")
		case errors.Is(err, router.ErrCapability):
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "unsupported_capability", err.Error())
		case errors.Is(err, router.ErrNoCombo):
			rec.Status = http.StatusNotFound
			writeErr(w, rec.Status, "model_not_found", err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			rec.Status = http.StatusGatewayTimeout
			writeErr(w, rec.Status, "upstream_timeout", "upstream request deadline exceeded")
		case errors.Is(err, context.Canceled):
			rec.Status = 499
		case errors.As(err, &af):
			rec.Status = http.StatusServiceUnavailable
			writeErr(w, rec.Status, "upstream_unavailable", err.Error())
		default:
			rec.Status = http.StatusBadRequest
			writeErr(w, rec.Status, "invalid_request_error", err.Error())
		}
		rec.Err = err.Error()
		if af != nil {
			rec.Trail = af.Reasons
		}
		return
	}
	defer out.Resp.Body.Close()
	rec.Target = out.Target.String()
	rec.Status = out.Resp.StatusCode
	if out.Reservation != nil {
		rec.CostUSD = out.Reservation.ReservedUSD()
		rec.UsageConfidence = "reserved"
	}
	if len(out.Trail) > 1 {
		rec.Trail = out.Trail
	}
	h := w.Header()
	for _, name := range []string{"Content-Type", "Cache-Control"} {
		if out.Protected && name == "Cache-Control" {
			continue
		}
		if v := out.Resp.Header.Get(name); v != "" {
			h.Set(name, v)
		}
	}
	h.Set("X-Archway-Target", rec.Target)
	w.WriteHeader(out.Resp.StatusCode)
	var src io.Reader = out.Resp.Body
	var tap *usageTap
	if out.Resp.StatusCode/100 == 2 {
		tap = &usageTap{}
		src = io.TeeReader(src, tap)
	}
	n, err := io.Copy(w, src)
	rec.Bytes = n
	if tap != nil {
		s.account(out, tap, &rec, err == nil && r.Context().Err() == nil, true)
	}
	if err != nil && r.Context().Err() == nil {
		rec.Err = "stream interrupted: " + err.Error()
		if out.Protected {
			rec.Err = "protected upstream stream interrupted"
		}
	}
}

func copyFlush(w http.ResponseWriter, src io.Reader) (int64, error) {
	f, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
			if f != nil {
				f.Flush()
			}
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": code, "code": code}})
}

func (s *Server) dispatch(ctx context.Context, k *auth.Key, model string, pl router.Payload, rec *store.Record) (*router.Outcome, error) {
	pl.ClientKey = k
	rec.NetworkPolicy = s.Router.NetworkPolicy()
	if k.NetworkPolicy != "" {
		rec.NetworkPolicy += ":" + k.NetworkPolicy
	}
	if s.Router.StrictBudget() {
		pl.Budget = s.Budget
		rec.LedgerManaged = true
	}
	out, err := s.Router.DispatchPayload(ctx, model, pl)
	rec.PolicyDenied = errors.Is(err, egress.ErrDenied)
	return out, err
}

func (s *Server) account(out *router.Outcome, tap *usageTap, rec *store.Record, complete, embedding bool) {
	rec.TokensIn, rec.TokensOut = tap.Result()
	if tap.stream {
		rec.StreamOutcome = "interrupted"
		if complete {
			ok := tap.StreamOK()
			out.FinishStream(ok)
			if ok {
				rec.StreamOutcome = "complete"
			} else {
				rec.StreamOutcome = "invalid"
				rec.Err = "upstream SSE stream incomplete or invalid"
			}
		}
	}
	if out.Reservation != nil {
		rec.CostUSD = out.Reservation.ReservedUSD()
		rec.UsageConfidence = "reserved"
		if complete && tap.Complete(embedding) {
			if err := out.Reservation.Settle(rec.TokensIn, rec.TokensOut); err != nil {
				s.Log.Error("budget settlement failed", "err", err)
			} else {
				rec.CostUSD = out.Reservation.Cost(rec.TokensIn, rec.TokensOut)
				rec.UsageConfidence = "reported"
			}
		}
	} else {
		rec.CostUSD = s.Router.Cost(out.Target, rec.TokensIn, rec.TokensOut)
		if complete && tap.Complete(embedding) {
			rec.UsageConfidence = "reported"
		} else {
			rec.UsageConfidence = "unknown"
		}
	}
	s.Router.AddTokens(out.Target.Provider, rec.TokensIn+rec.TokensOut)
}
