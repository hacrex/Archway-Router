// Package intelligence selects a protected logical route before task data is sent.
package intelligence

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/router"
)

type Client struct {
	origin, key string
	http        *http.Client
}

func New(endpoint, key string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.Port() == "" || u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/" && u.Path != "/v1" && u.Path != "/v1/") {
		return nil, errors.New("numeric HTTP loopback gateway origin required")
	}
	if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("ARCHWAY_INTELLIGENCE_GATEWAY_KEY required")
	}
	origin := u.Scheme + "://" + u.Host
	c, err := egress.Client("local", origin)
	if err != nil {
		return nil, err
	}
	c.Timeout = 90 * time.Second
	return &Client{origin, key, c}, nil
}

type Options struct {
	Task         string   `json:"task"`
	Candidates   []string `json:"candidates"`
	AllowCloud   bool     `json:"allow_cloud"`
	ContextBytes int      `json:"context_bytes"`
	AnswerTokens int      `json:"answer_tokens"`
}
type Candidate struct {
	Route       string `json:"route"`
	Eligible    bool   `json:"eligible"`
	Execution   string `json:"execution,omitempty"`
	TargetClass string `json:"target_class,omitempty"`
	Reason      string `json:"reason"`
}
type Plan struct {
	Task         string      `json:"task"`
	Handler      string      `json:"handler"`
	Required     []string    `json:"required_capabilities"`
	Selected     string      `json:"selected,omitempty"`
	Execution    string      `json:"execution,omitempty"`
	TargetClass  string      `json:"target_class,omitempty"`
	Candidates   []Candidate `json:"candidates"`
	ContextBytes int         `json:"context_bytes"`
	AnswerTokens int         `json:"answer_tokens"`
}

func taskClass(task string) (string, []string, error) {
	switch task {
	case "chat", "code":
		return "chat", []string{"chat"}, nil
	case "reasoning":
		return "chat", []string{"chat", "reasoning"}, nil
	case "structured":
		return "chat", []string{"chat", "structured_output"}, nil
	case "document":
		return "rag", []string{"chat"}, nil
	case "agent":
		return "agent-native", []string{"chat", "tools"}, nil
	case "agent-json":
		return "agent-json", []string{"chat"}, nil
	case "vision":
		return "plan-only", []string{"chat", "vision"}, nil
	default:
		return "", nil, errors.New("unknown task class")
	}
}
func validRoute(s string) bool {
	return strings.TrimSpace(s) == s && s != "" && len(s) <= 200 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}
func validate(o Options) (Plan, error) {
	h, req, err := taskClass(o.Task)
	p := Plan{Task: o.Task, Handler: h, Required: req, ContextBytes: o.ContextBytes, AnswerTokens: o.AnswerTokens, Candidates: []Candidate{}}
	if err != nil {
		return p, err
	}
	if len(o.Candidates) < 1 || len(o.Candidates) > 12 || o.ContextBytes < 1024 || o.ContextBytes > 32768 || o.AnswerTokens < 64 || o.AnswerTokens > 2048 {
		return p, errors.New("invalid plan bounds")
	}
	seen := map[string]bool{}
	for _, s := range o.Candidates {
		if !validRoute(s) || seen[s] {
			return p, errors.New("invalid or duplicate candidate route")
		}
		seen[s] = true
	}
	return p, nil
}
func (c *Client) request(ctx context.Context, method, path string, body []byte, local bool) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.key)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Archway-Require-Protected", "1")
		if local {
			r.Header.Set("X-Archway-Require-Local", "1")
		}
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, errors.New("gateway request failed or cancelled")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("gateway HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (128<<10)+1))
	if err != nil || len(b) > 128<<10 || !utf8.Valid(b) {
		return nil, errors.New("invalid or oversized gateway response")
	}
	return b, nil
}
func (c *Client) describe(ctx context.Context, name string) (router.RouteCapabilities, error) {
	var p router.RouteCapabilities
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, err := c.request(ctx, "GET", "/v1/archway/capabilities?"+url.Values{"model": {name}}.Encode(), nil, false)
	if err != nil {
		return p, err
	}
	if json.Unmarshal(b, &p) != nil || p.Model != name {
		return p, errors.New("invalid route metadata")
	}
	return p, nil
}
func evaluate(p router.RouteCapabilities, o Options, required []string) Candidate {
	c := Candidate{Route: p.Model}
	reject := func(reason string) Candidate { c.Reason = reason; return c }
	if !p.RequireProtectedSupported || !egress.Valid(p.NetworkPolicy) || !egress.Valid(p.ClientNetworkPolicy) || (!egress.Protected(p.NetworkPolicy) && !egress.Protected(p.ClientNetworkPolicy)) {
		return reject("protected_policy_required")
	}
	if len(p.Targets) == 0 || len(p.Targets) > 64 {
		return reject("no_or_excessive_authorized_targets")
	}
	enforcedLocal := p.RequireLocalSupported && (p.NetworkPolicy == egress.LocalOnly || p.ClientNetworkPolicy == egress.LocalOnly)
	if !enforcedLocal && !o.AllowCloud {
		return reject("enforced_local_policy_required")
	}
	if enforcedLocal {
		c.Execution = "local_only"
	} else {
		c.Execution = "cloud_authorized"
	}
	localCount := 0
	for _, t := range p.Targets {
		if (t.Execution != "local" && t.Execution != "cloud") || (t.Execution == "local" && !t.LoopbackEndpoint) || (enforcedLocal && t.Execution != "local") || !egress.Allows(p.NetworkPolicy, t.Execution) || !egress.Allows(p.ClientNetworkPolicy, t.Execution) {
			return reject("unclassified_or_disallowed_target")
		}
		if t.Execution == "local" {
			localCount++
		}
		for _, f := range required {
			if t.Capabilities.Effective[f] != config.Supported || t.Capabilities.Adapter[f] != config.Supported {
				return reject("capability_not_confirmed:" + f)
			}
		}
		cap := t.Capabilities
		if cap.MaxInputTokens < 0 || cap.MaxOutputTokens < 0 || cap.ContextWindow < 0 {
			return reject("invalid_advertised_limits")
		}
		if (cap.MaxInputTokens > 0 && int64(o.ContextBytes) > cap.MaxInputTokens) || (cap.MaxOutputTokens > 0 && int64(o.AnswerTokens) > cap.MaxOutputTokens) || (cap.ContextWindow > 0 && int64(o.ContextBytes+o.AnswerTokens+256) > cap.ContextWindow) {
			return reject("advertised_context_or_output_limit")
		}
	}
	if localCount == len(p.Targets) {
		c.TargetClass = "all_local"
	} else if localCount == 0 {
		c.TargetClass = "all_cloud"
	} else {
		c.TargetClass = "mixed"
	}
	c.Eligible = true
	c.Reason = "all_authorized_targets_pass"
	return c
}

func rank(execution, class string) int {
	if execution == "local_only" {
		return 3
	}
	if class == "all_local" {
		return 2
	}
	return 1
}

// Plan makes bounded metadata-only calls. Operator candidate order breaks ties;
// an enforced local route wins, then an all-local snapshot if cloud was consented.
func (c *Client) Plan(ctx context.Context, o Options) (Plan, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	p, err := validate(o)
	if err != nil {
		return p, err
	}
	for _, name := range o.Candidates {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		meta, e := c.describe(ctx, name)
		if e != nil {
			p.Candidates = append(p.Candidates, Candidate{Route: name, Reason: "route_metadata_unavailable"})
			continue
		}
		candidate := evaluate(meta, o, p.Required)
		p.Candidates = append(p.Candidates, candidate)
		if candidate.Eligible && (p.Selected == "" || rank(candidate.Execution, candidate.TargetClass) > rank(p.Execution, p.TargetClass)) {
			p.Selected = name
			p.Execution = candidate.Execution
			p.TargetClass = candidate.TargetClass
		}
	}
	if ctx.Err() != nil {
		return p, ctx.Err()
	}
	if p.Selected == "" {
		return p, errors.New("no eligible route; review candidate reasons")
	}
	return p, nil
}

// Recheck never switches to another route after a plan was selected.
func (c *Client) recheck(ctx context.Context, o Options, p Plan) error {
	meta, err := c.describe(ctx, p.Selected)
	if err != nil {
		return err
	}
	candidate := evaluate(meta, o, p.Required)
	if !candidate.Eligible || candidate.Execution != p.Execution || candidate.TargetClass != p.TargetClass {
		return errors.New("selected route changed or is no longer eligible")
	}
	return nil
}
