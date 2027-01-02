package localruntime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	Ollama   = "ollama"
	LlamaCPP = "llamacpp"
	LMStudio = "lmstudio"
)

var ErrUnsupported = errors.New("operation unsupported by selected runtime")

type Capabilities struct {
	Catalog        bool `json:"catalog"`
	InstalledKnown bool `json:"installed_known"`
	RunningKnown   bool `json:"running_known"`
	Lifecycle      bool `json:"lifecycle"`
}
type CatalogModel struct {
	ID string `json:"id"`
}
type RuntimeView struct {
	OfflineVerified bool           `json:"offline_verified"`
	Runtime         string         `json:"runtime"`
	State           string         `json:"state"`
	Version         string         `json:"version,omitempty"`
	Capabilities    Capabilities   `json:"capabilities"`
	Catalog         []CatalogModel `json:"catalog"`
	Installed       []Model        `json:"installed"`
	Running         []Model        `json:"running"`
}

// Adapter exposes explicit capabilities. A served model catalog does not
// establish that a model is installed, resident in memory, or offline.
type Adapter interface {
	Kind() string
	Inspect(context.Context) RuntimeView
	Pull(context.Context, string, func(Progress) error) error
	SetLoaded(context.Context, string, bool) error
	Delete(context.Context, string) error
}

func EndpointFor(kind string) (string, error) {
	switch kind {
	case Ollama:
		return DefaultEndpoint, nil
	case LlamaCPP:
		return "http://127.0.0.1:8080", nil
	case LMStudio:
		return "http://127.0.0.1:1234", nil
	default:
		return "", errors.New("unknown runtime kind")
	}
}
func Open(kind, endpoint, token string) (Adapter, error) {
	def, err := EndpointFor(kind)
	if err != nil {
		return nil, err
	}
	if endpoint == "" {
		endpoint = def
	}
	if kind == Ollama && token != "" {
		return nil, errors.New("runtime token is only supported for compatible servers")
	}
	if strings.ContainsAny(token, "\r\n") || len(token) > 4096 {
		return nil, errors.New("invalid runtime token")
	}
	c, err := New(endpoint)
	if err != nil {
		return nil, err
	}
	c.token = token
	if kind == Ollama {
		return c, nil
	}
	return &compatible{client: c, kind: kind}, nil
}
func (c *Client) Kind() string { return Ollama }
func blankView(kind string) RuntimeView {
	return RuntimeView{Runtime: kind, State: "unavailable", Catalog: []CatalogModel{}, Installed: []Model{}, Running: []Model{}}
}
func (c *Client) Inspect(ctx context.Context) RuntimeView {
	v := blankView(Ollama)
	v.Capabilities.Lifecycle = true
	version, err := c.Version(ctx)
	if err != nil {
		return v
	}
	v.Version = version
	v.State = "degraded"
	models, err := c.Inventory(ctx, false)
	if err != nil {
		return v
	}
	v.Installed = models
	v.Capabilities.InstalledKnown = true
	v.Capabilities.Catalog = true
	for _, m := range models {
		n := m.Name
		if n == "" {
			n = m.Model
		}
		if n != "" {
			v.Catalog = append(v.Catalog, CatalogModel{n})
		}
	}
	running, err := c.Inventory(ctx, true)
	if err != nil {
		return v
	}
	v.Running = running
	v.Capabilities.RunningKnown = true
	v.State = "ready"
	return v
}

type compatible struct {
	client *Client
	kind   string
}

func (c *compatible) Kind() string                                             { return c.kind }
func (c *compatible) Pull(context.Context, string, func(Progress) error) error { return ErrUnsupported }
func (c *compatible) SetLoaded(context.Context, string, bool) error            { return ErrUnsupported }
func (c *compatible) Delete(context.Context, string) error                     { return ErrUnsupported }
func (c *compatible) Inspect(ctx context.Context) RuntimeView {
	v := blankView(c.kind)
	if c.kind == LMStudio {
		err := c.nativeLM(ctx, &v)
		if err == nil {
			return v
		}
		var status *httpStatusError
		// Older LM Studio versions may only support the OpenAI catalog.
		if !errors.As(err, &status) || status.Code != http.StatusNotFound {
			return v
		}
	}
	var data struct {
		Data []CatalogModel `json:"data"`
	}
	if err := c.client.json(ctx, http.MethodGet, "/v1/models", nil, &data); err != nil || data.Data == nil || len(data.Data) > 4096 {
		return v
	}
	for _, m := range data.Data {
		if !validCatalogID(m.ID) {
			return blankView(c.kind)
		}
	}
	v.Catalog = data.Data
	v.Capabilities.Catalog = true
	v.State = "ready"
	if c.kind == LlamaCPP {
		var health struct {
			Status string `json:"status"`
		}
		if err := c.client.json(ctx, http.MethodGet, "/health", nil, &health); err != nil || health.Status != "ok" {
			v.State = "degraded"
		}
	}
	return v
}
func validCatalogID(id string) bool {
	return id != "" && len(id) <= 1024 && !strings.ContainsAny(id, "\x00\r\n")
}
func (c *compatible) nativeLM(ctx context.Context, v *RuntimeView) error {
	var data struct {
		Models []struct {
			Key          string `json:"key"`
			Size         int64  `json:"size_bytes"`
			Format       string `json:"format"`
			Architecture string `json:"architecture"`
			Params       string `json:"params_string"`
			Quantization *struct {
				Name string `json:"name"`
			} `json:"quantization"`
			Instances []struct {
				ID string `json:"id"`
			} `json:"loaded_instances"`
		} `json:"models"`
	}
	if err := c.client.json(ctx, http.MethodGet, "/api/v1/models", nil, &data); err != nil {
		return err
	}
	if data.Models == nil || len(data.Models) > 4096 {
		return errors.New("invalid LM Studio inventory")
	}
	out := blankView(LMStudio)
	for _, m := range data.Models {
		if !validCatalogID(m.Key) || m.Size < 0 || m.Instances == nil || len(m.Instances) > 256 || len(out.Running)+len(m.Instances) > 4096 {
			return fmt.Errorf("invalid LM Studio model inventory")
		}
		model := Model{Name: m.Key, Size: m.Size}
		model.Details.Format = m.Format
		model.Details.Family = m.Architecture
		model.Details.ParameterSize = m.Params
		if m.Quantization != nil {
			model.Details.QuantizationLevel = m.Quantization.Name
		}
		out.Installed = append(out.Installed, model)
		out.Catalog = append(out.Catalog, CatalogModel{m.Key})
		for _, i := range m.Instances {
			if !validCatalogID(i.ID) {
				return errors.New("invalid LM Studio instance")
			}
			running := model
			running.Name = i.ID
			running.Model = m.Key
			out.Running = append(out.Running, running)
		}
	}
	out.Capabilities = Capabilities{Catalog: true, InstalledKnown: true, RunningKnown: true}
	out.State = "ready"
	*v = out
	return nil
}
