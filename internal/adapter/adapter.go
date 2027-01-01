// Package adapter turns a router request into an upstream HTTP call.
// Phase 1 ships one adapter: OpenAI-compatible chat completions.
// Phase B adds the Anthropic adapter and the Responses API path.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// Kind identifies the upstream API shape.
type Kind string

const (
	KindOpenAI     Kind = "openai"     // POST /v1/chat/completions
	KindAnthropic  Kind = "anthropic"  // POST /v1/messages
	KindResponses  Kind = "responses"  // POST /v1/responses
	KindEmbeddings Kind = "embeddings" // POST /v1/embeddings
	KindGemini     Kind = "gemini"     // POST /v1beta/models/{model}:generateContent
)

type Request struct {
	BaseURL string
	Key     string
	Body    []byte // already rewritten with the target model
	Kind    Kind   // defaults to KindOpenAI
	// ReasoningEffort is the effort level (off, low, medium, high) to pass to
	// models that support it. Empty means not set.
	ReasoningEffort string `json:"-"`
}

type Adapter interface {
	Do(ctx context.Context, r Request) (*http.Response, error)
}

type OpenAI struct {
	Client *http.Client
}

func NewOpenAI() *OpenAI {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &OpenAI{Client: &http.Client{Transport: tr, CheckRedirect: sameOriginRedirect}} // no overall timeout: streams are long-lived
}

func (a *OpenAI) Do(ctx context.Context, r Request) (*http.Response, error) {
	switch r.Kind {
	case KindResponses:
		return a.doResponses(ctx, r)
	case KindEmbeddings:
		return a.doEmbeddings(ctx, r)
	default:
		return a.doChat(ctx, r)
	}
}

func (a *OpenAI) doChat(ctx context.Context, r Request) (*http.Response, error) {
	url := strings.TrimRight(r.BaseURL, "/") + "/chat/completions"
	body := r.Body
	if r.ReasoningEffort != "" {
		var err error
		body, err = setReasoningEffort(body, r.ReasoningEffort)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	return a.Client.Do(req)
}

// setReasoningEffort injects a reasoning_effort value into a JSON chat body.
// It preserves all other fields.
func setReasoningEffort(body []byte, effort string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	m["reasoning_effort"] = json.RawMessage(`"` + effort + `"`)
	return json.Marshal(m)
}

func (a *OpenAI) doResponses(ctx context.Context, r Request) (*http.Response, error) {
	url := strings.TrimRight(r.BaseURL, "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	return a.Client.Do(req)
}

func (a *OpenAI) doEmbeddings(ctx context.Context, r Request) (*http.Response, error) {
	url := strings.TrimRight(r.BaseURL, "/") + "/embeddings"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	return a.Client.Do(req)
}

// Anthropic forwards requests to a provider's native Anthropic endpoint
// (POST /v1/messages). Tool calls and thinking blocks pass through without
// OpenAI conversion.
type Anthropic struct {
	Client *http.Client
}

func NewAnthropic() *Anthropic {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &Anthropic{Client: &http.Client{Transport: tr, CheckRedirect: sameOriginRedirect}}
}

func (a *Anthropic) Do(ctx context.Context, r Request) (*http.Response, error) {
	url := strings.TrimRight(r.BaseURL, "/") + "/v1/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("x-api-key", r.Key)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	return a.Client.Do(req)
}

// Models lists model ids from the provider's GET /models (OpenAI-style
// {"data":[{"id":...}]}, also used by Groq, OpenRouter, DeepSeek, Gemini's
// compatibility layer and Ollama). Gemini prefixes ids with "models/", which
// is stripped because its chat endpoint expects the bare name.
func (a *OpenAI) Models(ctx context.Context, baseURL, key string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("provider returned HTTP %d for /models", resp.StatusCode)
	}
	var out struct {
		Data *[]struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("provider /models is not OpenAI-style JSON: %w", err)
	}
	if out.Data == nil {
		return nil, fmt.Errorf("provider /models response has no data list")
	}
	ids := make([]string, 0, len(*out.Data))
	for _, d := range *out.Data {
		if id := strings.TrimPrefix(d.ID, "models/"); id != "" {
			ids = append(ids, id)
		}
		if len(ids) >= 3000 {
			break
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// sameOriginRedirect permits normal path redirects but prevents forwarding
// prompt bodies or provider credentials to a different origin.
type noRedirectKey struct{}

func NoRedirects(ctx context.Context) context.Context {
	return context.WithValue(ctx, noRedirectKey{}, true)
}
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 0 && via[0].Context().Value(noRedirectKey{}) == true {
		return fmt.Errorf("redirect refused in strict budget mode")
	}
	if len(via) >= 10 {
		return fmt.Errorf("too many upstream redirects")
	}
	if len(via) > 0 && (req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host)) {
		return fmt.Errorf("cross-origin upstream redirect refused")
	}
	return nil
}

// NewAdapter creates an adapter for the given provider type.
func NewAdapter(kind Kind) Adapter {
	switch kind {
	case KindAnthropic:
		return NewAnthropic()
	case KindGemini:
		return NewGemini()
	default:
		return NewOpenAI()
	}
}
