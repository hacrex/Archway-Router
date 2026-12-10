// Package adapter turns a router request into an upstream HTTP call.
// Phase 1 ships one adapter: OpenAI-compatible chat completions.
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

type Request struct {
	BaseURL string
	Key     string
	Body    []byte // already rewritten with the target model
}

type Adapter interface {
	Do(ctx context.Context, r Request) (*http.Response, error)
}

type OpenAI struct {
	Client *http.Client
}

func NewOpenAI() *OpenAI {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &OpenAI{Client: &http.Client{Transport: tr}} // no overall timeout: streams are long-lived
}

func (a *OpenAI) Do(ctx context.Context, r Request) (*http.Response, error) {
	url := strings.TrimRight(r.BaseURL, "/") + "/chat/completions"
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
