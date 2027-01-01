package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ModelInfo contains provider-advertised facts only. Missing fields are
// unknown, and a listed model is not necessarily loaded or runnable.
type ModelInfo struct {
	ID                string   `json:"id"`
	DisplayName       string   `json:"display_name,omitempty"`
	MaxInputTokens    int64    `json:"max_input_tokens,omitempty"`
	MaxOutputTokens   int64    `json:"max_output_tokens,omitempty"`
	GenerationMethods []string `json:"generation_methods,omitempty"`
}

type ModelLister interface {
	ListModels(context.Context, string, string) ([]ModelInfo, error)
}

const maxModels = 3000
const maxModelPages = 32

func modelPage(ctx context.Context, client *http.Client, endpoint string, headers http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("invalid model listing endpoint")
	}
	req.Header = headers
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("provider model listing request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("provider returned HTTP %d for model listing", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(b) > 8<<20 {
		return fmt.Errorf("model listing unreadable or too large")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("invalid provider model listing JSON")
	}
	return nil
}

func authHeaders(kind Kind, base, key string) http.Header {
	h := http.Header{}
	if kind == KindAnthropic {
		upstreamAnthropicHeaders(h, key)
		return h
	}
	if key != "" {
		u, _ := url.Parse(base)
		if kind == KindGemini && u != nil && strings.EqualFold(u.Hostname(), "generativelanguage.googleapis.com") {
			h.Set("x-goog-api-key", key)
		} else {
			h.Set("Authorization", "Bearer "+key)
		}
	}
	return h
}
func upstreamAnthropicHeaders(h http.Header, key string) {
	if key != "" {
		h.Set("x-api-key", key)
	}
	h.Set("anthropic-version", "2023-06-01")
}

func normalizedModels(in []ModelInfo) []ModelInfo {
	seen := map[string]bool{}
	out := make([]ModelInfo, 0, len(in))
	for _, m := range in {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		if m.MaxInputTokens < 0 {
			m.MaxInputTokens = 0
		}
		if m.MaxOutputTokens < 0 {
			m.MaxOutputTokens = 0
		}
		seen[m.ID] = true
		out = append(out, m)
		if len(out) >= maxModels {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (a *OpenAI) ListModels(ctx context.Context, base, key string) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(NoRedirects(ctx), 15*time.Second)
	defer cancel()
	var page struct {
		Data *[]struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := modelPage(ctx, a.Client, strings.TrimRight(base, "/")+"/models", authHeaders(KindOpenAI, base, key), &page); err != nil {
		return nil, err
	}
	if page.Data == nil {
		return nil, fmt.Errorf("provider model listing missing data")
	}
	list := make([]ModelInfo, 0, len(*page.Data))
	for _, m := range *page.Data {
		list = append(list, ModelInfo{ID: strings.TrimPrefix(m.ID, "models/")})
	}
	return normalizedModels(list), nil
}

func (a *Anthropic) ListModels(ctx context.Context, base, key string) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(NoRedirects(ctx), 15*time.Second)
	defer cancel()
	base = strings.TrimRight(base, "/") + "/v1/models"
	cursor := ""
	seen := map[string]bool{}
	list := []ModelInfo{}
	for i := 0; i < maxModelPages; i++ {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("after_id", cursor)
		}
		var page struct {
			Data *[]struct {
				ID             string `json:"id"`
				DisplayName    string `json:"display_name"`
				MaxInputTokens int64  `json:"max_input_tokens"`
				MaxTokens      int64  `json:"max_tokens"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := modelPage(ctx, a.Client, base+"?"+q.Encode(), authHeaders(KindAnthropic, base, key), &page); err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, fmt.Errorf("provider model listing missing data")
		}
		for _, m := range *page.Data {
			list = append(list, ModelInfo{ID: m.ID, DisplayName: m.DisplayName, MaxInputTokens: m.MaxInputTokens, MaxOutputTokens: m.MaxTokens})
		}
		if !page.HasMore {
			return normalizedModels(list), nil
		}
		if page.LastID == "" || seen[page.LastID] {
			return nil, fmt.Errorf("invalid model listing pagination")
		}
		if len(list) >= maxModels {
			return normalizedModels(list), nil
		}
		cursor = page.LastID
		seen[cursor] = true
	}
	return nil, fmt.Errorf("model listing exceeded pagination limit")
}

func (a *Gemini) ListModels(ctx context.Context, base, key string) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(NoRedirects(ctx), 15*time.Second)
	defer cancel()
	base = strings.TrimRight(base, "/") + "/v1beta/models"
	cursor := ""
	seen := map[string]bool{}
	list := []ModelInfo{}
	for i := 0; i < maxModelPages; i++ {
		q := url.Values{"pageSize": {"100"}}
		if cursor != "" {
			q.Set("pageToken", cursor)
		}
		var page struct {
			Models *[]struct {
				Name        string   `json:"name"`
				DisplayName string   `json:"displayName"`
				InputLimit  int64    `json:"inputTokenLimit"`
				OutputLimit int64    `json:"outputTokenLimit"`
				Methods     []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		if err := modelPage(ctx, a.Client, base+"?"+q.Encode(), authHeaders(KindGemini, base, key), &page); err != nil {
			return nil, err
		}
		if page.Models == nil {
			return nil, fmt.Errorf("provider model listing missing models")
		}
		for _, m := range *page.Models {
			list = append(list, ModelInfo{ID: strings.TrimPrefix(m.Name, "models/"), DisplayName: m.DisplayName, MaxInputTokens: m.InputLimit, MaxOutputTokens: m.OutputLimit, GenerationMethods: m.Methods})
		}
		if page.Next == "" {
			return normalizedModels(list), nil
		}
		if seen[page.Next] {
			return nil, fmt.Errorf("invalid model listing pagination")
		}
		if len(list) >= maxModels {
			return normalizedModels(list), nil
		}
		cursor = page.Next
		seen[cursor] = true
	}
	return nil, fmt.Errorf("model listing exceeded pagination limit")
}
