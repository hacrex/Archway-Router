package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"

	"bytes"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/localruntime"
	"github.com/example/archway/internal/managed"
)

var namePattern = regexp.MustCompile(`^[a-z0-9_-]{1,40}$`)

func validName(s string) bool { return namePattern.MatchString(s) }

// Expose only the existing gateway management operations needed by the
// workspace. Admin credentials are separate from inference client credentials.
func adminBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	invalid := func(code int, msg string) ([]byte, error) { fail(w, code, msg); return nil, errors.New(msg) }
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		return invalid(415, "JSON required")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		return invalid(413, "management request too large")
	}
	if r.URL.Path == "/api/runtime/start" || r.URL.Path == "/api/runtime/cancel" {
		var in struct {
			Action  string `json:"action,omitempty"`
			Model   string `json:"model,omitempty"`
			Confirm bool   `json:"confirm,omitempty"`
			ID      uint64 `json:"id,omitempty"`
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if len(raw) > 4096 || d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			return invalid(400, "invalid runtime request")
		}
		return json.Marshal(in)
	}
	if r.URL.Path == "/api/provider-save" {
		var in managed.ProviderInput
		if json.Unmarshal(raw, &in) != nil || !validName(in.Name) || len(in.Keys) > 16 {
			return invalid(400, "invalid provider configuration")
		}
		return json.Marshal(in)
	}
	var in struct {
		Strategy string          `json:"strategy"`
		Targets  []config.Target `json:"targets"`
	}
	if json.Unmarshal(raw, &in) != nil || in.Strategy != "priority" || len(in.Targets) != 1 || (in.Targets[0].Provider == "" || len(in.Targets[0].Provider) > 1024) || in.Targets[0].Model == "" || len(in.Targets[0].Model) > 1024 {
		return invalid(400, "invalid single-target route")
	}
	// Only the provider and model are needed. Do not allow hidden target fields.
	in.Targets = []config.Target{{Provider: in.Targets[0].Provider, Model: in.Targets[0].Model}}
	return json.Marshal(in)
}

// Return only the fields the editor needs: no key hints, environment names,
// aliases, billing configuration, or arbitrary upstream catalog metadata.
func managementResponse(path string, raw []byte) ([]byte, error) {
	switch path {
	case "/api/runtime/status":
		var v localruntime.Snapshot
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case "/api/runtime/operation", "/api/runtime/start", "/api/runtime/cancel":
		var v localruntime.Operation
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case "/api/provider-config":
		type provider struct {
			Name          string `json:"name"`
			BaseURL       string `json:"base_url"`
			Execution     string `json:"execution"`
			Source        string `json:"source"`
			RPM           int    `json:"rpm"`
			MaxConcurrent int    `json:"max_concurrent"`
			DailyRequests int    `json:"daily_requests"`
			DailyTokens   int64  `json:"daily_tokens"`
		}
		var v struct {
			KeyStorage bool       `json:"key_storage"`
			Providers  []provider `json:"providers"`
			Combos     []struct {
				Name string `json:"name"`
			} `json:"combos"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case "/api/provider-models":
		var v struct {
			Models []string `json:"models"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	default:
		var v struct {
			OK bool `json:"ok"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	}
}
