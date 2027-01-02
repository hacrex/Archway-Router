package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/example/archway/internal/localruntime"
)

func (s *Server) runtimeAPI(w http.ResponseWriter, r *http.Request) {
	if s.Runtime == nil {
		writeErr(w, 404, "runtime management disabled")
		return
	}
	switch r.URL.Path {
	case "/admin/api/runtime/status":
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		writeJSON(w, s.Runtime.Snapshot(ctx))
	case "/admin/api/runtime/operation":
		writeJSON(w, s.Runtime.Operation())
	case "/admin/api/runtime/start", "/admin/api/runtime/cancel":
		kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if kind != "application/json" {
			writeErr(w, 415, "JSON required")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var in struct {
			Action  string `json:"action"`
			Model   string `json:"model"`
			Confirm bool   `json:"confirm"`
			ID      uint64 `json:"id"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			writeErr(w, 400, "invalid runtime request")
			return
		}
		var op localruntime.Operation
		var err error
		if r.URL.Path == "/admin/api/runtime/start" && in.ID == 0 {
			op, err = s.Runtime.Start(in.Action, in.Model, in.Confirm)
		} else if r.URL.Path == "/admin/api/runtime/cancel" && in.Action == "" && in.Model == "" && !in.Confirm {
			op, err = s.Runtime.Cancel(in.ID)
		} else {
			err = localruntime.ErrInvalid
		}
		if err != nil {
			status := 400
			if errors.Is(err, localruntime.ErrBusy) {
				status = 409
			} else if errors.Is(err, localruntime.ErrPolicy) {
				status = 403
			}
			writeErr(w, status, err.Error())
			return
		}
		writeJSON(w, op)
	}
}
