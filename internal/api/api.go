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

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

const maxBody = 10 << 20

type Server struct {
	Router *router.Router
	Keys   *auth.Keys
	Store  store.Store
	Log    *slog.Logger
	// StreamUsage injects stream_options.include_usage on streamed requests so
	// tokens can be counted. Clients then receive one extra final usage chunk.
	StreamUsage bool
	// Budget, when set, refuses requests (HTTP 402) once a spending cap is reached.
	Budget *budget.Guard
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /v1/models", s.withAuth(s.models))
	mux.HandleFunc("POST /v1/chat/completions", s.withAuth(s.chat))
	mux.HandleFunc("POST /v1/messages", s.withAuth(s.messages))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.withAuth(s.countTokens))
	return mux
}

type authed func(http.ResponseWriter, *http.Request, *auth.Key)

// withAuth is mandatory on every /v1 route. There is no "auth off" switch.
func (s *Server) withAuth(h authed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) chat(w http.ResponseWriter, r *http.Request, k *auth.Key) {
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

	// Only metadata is logged: never headers, keys or message content.
	rec := store.Record{TS: start.UTC(), KeyID: k.ID, Combo: probe.Model, Stream: probe.Stream}
	defer func() {
		rec.LatencyMS = time.Since(start).Milliseconds()
		if err := s.Store.LogRequest(rec); err != nil {
			s.Log.Error("request log write failed", "err", err)
		}
	}()

	if msg := s.Budget.Check(); msg != "" {
		rec.Status, rec.Err = http.StatusPaymentRequired, msg
		writeErr(w, rec.Status, "budget_exceeded", msg)
		return
	}
	if probe.Stream && s.StreamUsage {
		raw = withStreamUsage(raw)
	}
	out, err := s.Router.Dispatch(r.Context(), probe.Model, raw)
	if err != nil {
		var af *router.AllFailedError
		switch {
		case errors.Is(err, router.ErrNoCombo):
			rec.Status = http.StatusNotFound
			writeErr(w, rec.Status, "model_not_found", err.Error())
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
	if len(out.Trail) > 1 {
		rec.Trail = out.Trail
	}

	h := w.Header()
	for _, name := range []string{"Content-Type", "Cache-Control"} {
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
		rec.TokensIn, rec.TokensOut = tap.Result()
		rec.CostUSD = s.Router.Cost(out.Target, rec.TokensIn, rec.TokensOut)
		s.Router.AddTokens(out.Target.Provider, rec.TokensIn+rec.TokensOut)
	}
	if err != nil && r.Context().Err() == nil {
		// Headers are gone, so we cannot switch targets mid-stream.
		rec.Err = "stream interrupted: " + err.Error()
		if probe.Stream {
			w.Write([]byte("data: {\"error\":{\"message\":\"upstream stream interrupted\",\"type\":\"upstream_error\"}}\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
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
