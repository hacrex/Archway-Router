// Package agent implements an operator-mediated, bounded tool loop.
package agent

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
	"unicode/utf8"

	"github.com/example/archway/internal/capability"
	"github.com/example/archway/internal/egress"
)

var errContextBudget = errors.New("agent context byte budget exceeded")

type Gateway struct {
	origin, model, key string
	cloud              bool
	client             *http.Client
}

func NewGateway(endpoint, model, key string, cloud bool) (*Gateway, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.Port() == "" || u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/" && u.Path != "/v1" && u.Path != "/v1/") {
		return nil, errors.New("agent requires numeric HTTP loopback gateway origin with port")
	}
	if strings.TrimSpace(model) == "" || len(model) > 200 || strings.ContainsAny(model, "\r\n\t") || key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("explicit model and ARCHWAY_AGENT_GATEWAY_KEY required")
	}
	origin := u.Scheme + "://" + u.Host
	c, err := egress.Client("local", origin)
	if err != nil {
		return nil, err
	}
	c.Timeout = 90 * time.Second
	return &Gateway{origin, model, key, cloud, c}, nil
}
func (g *Gateway) request(ctx context.Context, method, path string, b []byte) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, method, g.origin+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+g.key)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Archway-Require-Protected", "1")
		if !g.cloud {
			r.Header.Set("X-Archway-Require-Local", "1")
		}
	}
	resp, err := g.client.Do(r)
	if err != nil {
		return nil, errors.New("agent gateway request failed or cancelled")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("agent gateway returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (128<<10)+1))
	if err != nil || len(raw) > 128<<10 || !utf8.Valid(raw) {
		return nil, errors.New("invalid or oversized gateway response")
	}
	return raw, nil
}

// preflight is repeated on every turn; the gateway independently enforces
// protected and local-only headers on the POST itself.
func (g *Gateway) preflight(ctx context.Context, mode string, bodyBytes, answerTokens int) error {
	raw, err := g.request(ctx, "GET", "/v1/archway/capabilities?"+url.Values{"model": {g.model}}.Encode(), nil)
	if err != nil {
		return err
	}
	var cap struct {
		Model     string `json:"model"`
		Protected bool   `json:"require_protected_supported"`
		Local     bool   `json:"require_local_supported"`
		Gateway   string `json:"network_policy"`
		Client    string `json:"client_network_policy"`
		Targets   []struct {
			Execution string             `json:"execution"`
			Loopback  bool               `json:"loopback_endpoint"`
			Caps      capability.Profile `json:"capabilities"`
		} `json:"targets"`
	}
	if json.Unmarshal(raw, &cap) != nil || cap.Model != g.model || !cap.Protected || !egress.Valid(cap.Gateway) || !egress.Valid(cap.Client) || (!egress.Protected(cap.Gateway) && !egress.Protected(cap.Client)) || len(cap.Targets) == 0 {
		return errors.New("protected agent gateway required")
	}
	if !g.cloud && (!cap.Local || (cap.Gateway != egress.LocalOnly && cap.Client != egress.LocalOnly)) {
		return errors.New("local-only policy required")
	}
	for _, t := range cap.Targets {
		if (t.Execution != "local" && t.Execution != "cloud") || (t.Execution == "local" && !t.Loopback) || (!g.cloud && t.Execution != "local") {
			return errors.New("unapproved generation target")
		}
		if t.Caps.Adapter["chat"] == "unsupported" || t.Caps.Effective["chat"] == "unsupported" || (mode == "native" && t.Caps.Effective["tools"] != "supported") {
			return errors.New("route lacks required chat/tool capability; select JSON mode explicitly if appropriate")
		}
		if (t.Caps.MaxInputTokens > 0 && int64(bodyBytes) > t.Caps.MaxInputTokens) || (t.Caps.MaxOutputTokens > 0 && int64(answerTokens) > t.Caps.MaxOutputTokens) || (t.Caps.ContextWindow > 0 && int64(bodyBytes+answerTokens+256) > t.Caps.ContextWindow) {
			return errors.New("agent request exceeds advertised route bounds")
		}
	}
	return nil
}

type Message struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCalls  []Call `json:"tool_calls,omitempty"`
	ToolCallID string `json:"tool_call_id,omitempty"`
}
type Call struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type Definition struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}
type Reply struct {
	Message Message
	Finish  string
}

func (g *Gateway) complete(ctx context.Context, mode string, messages []Message, defs []Definition, tokens, bytesBudget int) (Reply, int, error) {
	var out Reply
	body := map[string]any{"model": g.model, "stream": false, "max_tokens": tokens, "messages": messages}
	if mode == "native" {
		body["tools"] = defs
		body["tool_choice"] = "auto"
	}
	b, err := json.Marshal(body)
	if err != nil || len(b) > bytesBudget {
		return out, 0, errContextBudget
	}
	if err = g.preflight(ctx, mode, len(b), tokens); err != nil {
		return out, 0, err
	}
	raw, err := g.request(ctx, "POST", "/v1/chat/completions", b)
	if err != nil {
		return out, len(b), err
	}
	var response struct {
		Choices []struct {
			Message Message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
	}
	// Legacy function_call is unsupported even if a provider also returns text.
	var envelope struct {
		Choices []struct {
			Message struct {
				FunctionCall json.RawMessage `json:"function_call"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &response) != nil || json.Unmarshal(raw, &envelope) != nil || len(response.Choices) != 1 || len(envelope.Choices) != 1 || response.Choices[0].Message.Role != "assistant" {
		return out, len(b), errors.New("invalid agent model response")
	}
	f := envelope.Choices[0].Message.FunctionCall
	if len(f) > 0 && string(f) != "null" {
		return out, len(b), errors.New("legacy function calls unsupported")
	}
	out = Reply{response.Choices[0].Message, response.Choices[0].Finish}
	if out.Message.ToolCallID != "" || len(out.Message.Content) > 16384 {
		return Reply{}, len(b), errors.New("invalid model message")
	}
	return out, len(b), nil
}
