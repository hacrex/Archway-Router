package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/anthropic"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/router"
	"github.com/example/archway/internal/store"
)

// messages serves the Anthropic Messages API on top of the OpenAI adapters,
// so Claude Code (ANTHROPIC_BASE_URL) and similar clients can use any provider.
func (s *Server) messages(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	start := time.Now()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeAnthropicErr(w, http.StatusRequestEntityTooLarge, "request body too large or unreadable")
		return
	}
	var req anthropic.Request
	if err := json.Unmarshal(raw, &req); err != nil || req.Model == "" {
		writeAnthropicErr(w, http.StatusBadRequest, "body must be JSON with a model field")
		return
	}
	if !k.Allows(req.Model) {
		writeAnthropicErr(w, http.StatusForbidden, "this key may not use that model")
		return
	}
	// Build the dispatch payload in both formats: the OpenAI translation for
	// openai-type targets, and the raw Anthropic body for anthropic-type
	// targets (DeepSeek, custom), so tools and thinking blocks pass through
	// without conversion.
	acceptsAnthropic := s.Router.AcceptsKind(req.Model, adapter.KindAnthropic)
	oai, err := anthropic.ToOpenAI(&req, s.StreamUsage)
	if err != nil && !acceptsAnthropic {
		writeAnthropicErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Token trimming for OpenAI targets: drop older messages when the combo
	// has a trim_tokens cap and the client didn't send the bypass header.
	if oai != nil && !acceptsAnthropic {
		if maxTokens, ok := s.Router.TrimTokens(req.Model); ok && r.Header.Get(bypassTrimHeader) == "" {
			if estimateTokens(oai) > maxTokens {
				if trimmed, err := trimOpenAI(oai, maxTokens); err == nil {
					oai = trimmed
				} else {
					s.Log.Warn("token trimming failed", "err", err)
				}
			}
		}
	}
	pl := router.Payload{Kind: adapter.KindOpenAI, Body: oai, TrackStream: req.Stream}
	if acceptsAnthropic {
		pl.Anthropic = raw
		if err != nil {
			pl.Kind = adapter.KindAnthropic
			pl.Body = raw
		}
	}

	rec := store.Record{TS: start.UTC(), KeyID: k.ID, Combo: req.Model, Stream: req.Stream}
	rec.BodyID = s.logBody(k, req.Model, raw)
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

	if msg, skipPriced := s.budgetPlan(k, req.Model); msg != "" {
		rec.Status, rec.Err = http.StatusPaymentRequired, msg
		writeAnthropicErr(w, rec.Status, msg)
		return
	} else if skipPriced {
		pl.SkipPriced = true
	}
	if msg := s.budgetWarning(); msg != "" {
		w.Header().Set("X-Archway-Budget-Warning", msg)
	}
	out, err := s.dispatch(r.Context(), k, req.Model, pl, &rec)
	if err != nil {
		var af *router.AllFailedError
		switch {
		case errors.Is(err, budget.ErrDenied):
			rec.Status = http.StatusPaymentRequired
		case errors.Is(err, budget.ErrLedger):
			rec.Status = http.StatusServiceUnavailable
		case errors.Is(err, egress.ErrDenied):
			rec.Status = http.StatusForbidden
		case errors.Is(err, router.ErrCapability):
			rec.Status = http.StatusBadRequest
		case errors.Is(err, router.ErrNoCombo):
			rec.Status = http.StatusNotFound
		case errors.Is(err, context.DeadlineExceeded):
			rec.Status = http.StatusGatewayTimeout
		case errors.Is(err, context.Canceled):
			rec.Status = 499
		case errors.As(err, &af):
			rec.Status = http.StatusServiceUnavailable
		default:
			rec.Status = http.StatusBadRequest
		}
		rec.Err = err.Error()
		if af != nil {
			rec.Trail = af.Reasons
		}
		if rec.Status != 499 {
			writeAnthropicErr(w, rec.Status, err.Error())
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

	if out.Resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(out.Resp.Body, 64<<10))
		msg := upstreamMessage(b)
		rec.Err = msg
		writeAnthropicErr(w, out.Resp.StatusCode, msg)
		return
	}

	tap := &usageTap{stream: req.Stream}
	src := io.TeeReader(out.Resp.Body, tap)
	w.Header().Set("X-Archway-Target", rec.Target)
	// An anthropic-type provider already answers in the Anthropic shape, so its
	// response is passed through untouched. Converting it would drop thinking
	// blocks, tool calls and usage.
	native := out.Kind == adapter.KindAnthropic
	if native {
		tap.protocol = protocolAnthropic
	}

	complete := true
	if !req.Stream {
		body, err := io.ReadAll(io.LimitReader(src, (16<<20)+1))
		if len(body) > 16<<20 {
			rec.Status, rec.Err = http.StatusBadGateway, "upstream response too large"
			writeAnthropicErr(w, rec.Status, rec.Err)
			return
		}
		if err != nil {
			rec.Status, rec.Err = http.StatusBadGateway, err.Error()
			writeAnthropicErr(w, rec.Status, "upstream read failed")
			return
		}
		conv := body
		if !native {
			if conv, err = anthropic.ConvertResponse(body, req.Model); err != nil {
				rec.Status, rec.Err = http.StatusBadGateway, err.Error()
				writeAnthropicErr(w, rec.Status, err.Error())
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		n, werr := w.Write(conv)
		complete = werr == nil
		rec.Bytes = int64(n)
	} else {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		if native {
			n, cerr := copyFlush(w, src)
			rec.Bytes = n
			if cerr != nil {
				complete = false
			}
			if cerr != nil && r.Context().Err() == nil {
				rec.Err = "stream interrupted: " + cerr.Error()
			}
		} else {
			f, _ := w.(http.Flusher)
			cw := &countWriter{w: w}
			sc := anthropic.NewStreamConverter(cw, func() {
				if f != nil {
					f.Flush()
				}
			}, req.Model)
			if err := sc.Run(src); err != nil {
				complete = false
				if errors.Is(err, anthropic.ErrInvalidStream) && r.Context().Err() == nil {
					out.FinishStream(false)
				}
				if r.Context().Err() == nil {
					rec.Err = "stream interrupted: " + err.Error()
				}
			}
			rec.Bytes = cw.n
		}
	}
	s.account(out, tap, &rec, complete && r.Context().Err() == nil, false)
}

// countTokens gives Claude Code the rough number it asks for. It is an
// estimate (about 4 bytes per token), not a tokenizer.
func (s *Server) countTokens(w http.ResponseWriter, r *http.Request, k *auth.Key) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeAnthropicErr(w, http.StatusRequestEntityTooLarge, "request body too large or unreadable")
		return
	}
	var req anthropic.Request
	if err := json.Unmarshal(raw, &req); err != nil || req.Model == "" {
		writeAnthropicErr(w, http.StatusBadRequest, "body must be JSON with a model field")
		return
	}
	if !k.Allows(req.Model) {
		writeAnthropicErr(w, http.StatusForbidden, "this key may not use that model")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"input_tokens": len(raw)/4 + 1})
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func upstreamMessage(b []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) == nil {
		if e.Error.Message != "" {
			return e.Error.Message
		}
		if e.Message != "" {
			return e.Message
		}
	}
	if len(b) > 300 {
		b = b[:300]
	}
	return string(b)
}

func writeAnthropicErr(w http.ResponseWriter, status int, msg string) {
	typ := "api_error"
	switch status {
	case 400, 413:
		typ = "invalid_request_error"
	case 401:
		typ = "authentication_error"
	case 403:
		typ = "permission_error"
	case 404:
		typ = "not_found_error"
	case 429:
		typ = "rate_limit_error"
	case 503, 529:
		typ = "overloaded_error"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}})
}
