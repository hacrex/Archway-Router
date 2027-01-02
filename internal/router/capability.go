package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/capability"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/egress"
)

func (r *Router) checkCapability(p *Provider, t config.Target, kind adapter.Kind, body []byte) error {
	req, err := capability.Inspect(kind, body)
	if err != nil {
		return err
	}
	if kind == adapter.KindOpenAI && t.ReasoningEffort != "" && t.ReasoningEffort != "off" {
		req.Features = append(req.Features, "reasoning")
	}
	r.mu.RLock()
	m, require := r.modelCapabilities[t.String()], r.requireKnownCapabilities
	r.mu.RUnlock()
	return capability.For(p.Kind, m).Check(req, require)
}

type ModelInfo struct {
	ID               string             `json:"id"`
	Target           string             `json:"target"`
	Execution        string             `json:"execution"`
	LoopbackEndpoint bool               `json:"loopback_endpoint"`
	Availability     string             `json:"availability"`
	Capabilities     capability.Profile `json:"capabilities"`
	Discovered       adapter.ModelInfo  `json:"discovered"`
	PriceState       config.PriceState  `json:"price_state"`
}

func localEndpoint(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// ModelCatalog makes a bounded, read-only model listing and joins the
// configured model profiles. An advertised model is not proof of inference
// availability, capability, pricing or local execution.
func (r *Router) ModelCatalog(ctx context.Context, provider string) ([]ModelInfo, error) {
	p := r.prov(provider)
	if p == nil {
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	if !r.AllowsProvider(p, nil) {
		return nil, egress.ErrDenied
	}
	up := r.adapterOf(p)
	if r.Protected(nil) {
		up = p.ProtectedAdapter
	}
	a, ok := up.(adapter.ModelLister)
	if !ok {
		return nil, errors.New("this provider type cannot list models")
	}
	_, key, ok := p.Keys.Pick()
	if !ok {
		return nil, errors.New("no usable key (none configured, or all cooling down)")
	}
	list, err := a.ListModels(adapter.NoRedirects(ctx), p.BaseURL, key)
	if err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	// A provider changed during discovery; avoid associating data with a newer config.
	if r.providers[provider] != p {
		return nil, errors.New("provider changed during model discovery; retry")
	}
	execution := p.Execution
	if execution == "" {
		execution = "unknown"
	}
	out := make([]ModelInfo, 0, len(list))
	for _, model := range list {
		t := provider + "/" + model.ID
		price, known := r.pricing[t]
		out = append(out, ModelInfo{ID: model.ID, Target: t, Execution: execution, LoopbackEndpoint: localEndpoint(p.BaseURL), Availability: "advertised", Capabilities: capability.For(p.Kind, r.modelCapabilities[t]), Discovered: model, PriceState: price.State(known)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Models retains the string-list contract used by the existing admin UI.
func (r *Router) Models(ctx context.Context, provider string) ([]string, error) {
	list, err := r.ModelCatalog(ctx, provider)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, m.ID)
	}
	return out, nil
}

// RouteCapabilities is a configuration snapshot for an authorized logical
// model name. It makes no provider calls and exposes no upstream URLs or keys.
type RouteCapabilities struct {
	Model                     string            `json:"model"`
	RequireKnown              bool              `json:"require_known_capabilities"`
	NetworkPolicy             string            `json:"network_policy"`
	ClientNetworkPolicy       string            `json:"client_network_policy,omitempty"`
	RequireProtectedSupported bool              `json:"require_protected_supported"`
	RequireLocalSupported     bool              `json:"require_local_supported"`
	Targets                   []RouteCapability `json:"targets"`
}
type RouteCapability struct {
	Execution        string             `json:"execution"`
	LoopbackEndpoint bool               `json:"loopback_endpoint"`
	Capabilities     capability.Profile `json:"capabilities"`
}

func (r *Router) DescribeRoute(name string) (RouteCapabilities, bool) {
	return r.DescribeRouteFor(name, nil)
}
func (r *Router) DescribeRouteFor(name string, key *auth.Key) (RouteCapabilities, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.resolve(name)
	if !ok {
		for _, a := range r.aliases {
			if matchAlias(a.pat, name) {
				if c, ok = r.resolve(a.target); ok {
					break
				}
			}
		}
	}
	if !ok {
		return RouteCapabilities{}, false
	}
	out := RouteCapabilities{Model: name, RequireKnown: r.requireKnownCapabilities, NetworkPolicy: r.NetworkPolicy(), RequireLocalSupported: true, RequireProtectedSupported: true, Targets: []RouteCapability{}}
	if key != nil {
		out.ClientNetworkPolicy = key.NetworkPolicy
	}
	for _, t := range c.Targets {
		p := r.providers[t.Provider]
		if p == nil || !r.AllowsProvider(p, key) {
			continue
		}
		exec := p.Execution
		if exec == "" {
			exec = "unknown"
		}
		out.Targets = append(out.Targets, RouteCapability{Execution: exec, LoopbackEndpoint: localEndpoint(p.BaseURL), Capabilities: capability.For(p.Kind, r.modelCapabilities[t.String()])})
	}
	return out, true
}

// NetworkPolicy is startup-only, like strict budgeting.
func (r *Router) NetworkPolicy() string {
	if r.networkPolicy == "" {
		return egress.Legacy
	}
	return r.networkPolicy
}
func (r *Router) Protected(k *auth.Key) bool {
	return egress.Protected(r.networkPolicy) || (k != nil && egress.Protected(k.NetworkPolicy))
}
func (r *Router) AllowsProvider(p *Provider, k *auth.Key) bool {
	if !egress.Allows(r.networkPolicy, p.Execution) || !k.AllowsProvider(p.Name) {
		return false
	}
	if k != nil && !egress.Allows(k.NetworkPolicy, p.Execution) {
		return false
	}
	return !r.Protected(k) || p.ProtectedAdapter != nil
}
