package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Gemini adapts OpenAI chat completions requests to Gemini's generateContent
// API, and converts Gemini responses back to the OpenAI chat shape. This lets
// OpenAI-compatible clients (and the router's OpenAI path) use a Gemini model
// as a provider target.
type Gemini struct {
	Client *http.Client
}

func NewGemini() *Gemini {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &Gemini{Client: &http.Client{Transport: tr, CheckRedirect: sameOriginRedirect}}
}

func (a *Gemini) Do(ctx context.Context, r Request) (*http.Response, error) {
	var in struct {
		Model       string      `json:"model"`
		Messages    []omMessage `json:"messages"`
		Temperature *float64    `json:"temperature"`
		MaxTokens   int         `json:"max_tokens"`
		Stream      bool        `json:"stream"`
	}
	if err := json.Unmarshal(r.Body, &in); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	model := strings.TrimSpace(in.Model)
	if model == "" || strings.ContainsAny(model, "/?#") {
		return nil, fmt.Errorf("model is required")
	}
	if err := GeminiCapability(r.Kind, r.Body); err != nil {
		return nil, err
	}
	contents := []map[string]any{}
	var systems []map[string]any
	for _, m := range in.Messages {
		role := m.Role
		if role == "system" {
			systems = append(systems, map[string]any{"text": m.Content})
			continue
		}
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{"role": role, "parts": []map[string]any{{"text": m.Content}}})
	}
	reqBody := map[string]any{"contents": contents}
	if len(systems) > 0 {
		reqBody["systemInstruction"] = map[string]any{"parts": systems}
	}
	if in.Temperature != nil {
		reqBody["generationConfig"] = map[string]any{"temperature": *in.Temperature}
	}
	if in.MaxTokens > 0 {
		if gc, ok := reqBody["generationConfig"].(map[string]any); ok {
			gc["maxOutputTokens"] = in.MaxTokens
		} else {
			reqBody["generationConfig"] = map[string]any{"maxOutputTokens": in.MaxTokens}
		}
	}
	b, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(r.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Key != "" {
		req.Header.Set("Authorization", "Bearer "+r.Key)
	}
	resp, err := a.Client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return resp, nil // pass provider errors through unchanged
	}
	gb, err := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(gb) > 16<<20 {
		return nil, fmt.Errorf("Gemini response exceeds size limit")
	}
	var gr struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		Usage *struct {
			Prompt     int64 `json:"promptTokenCount"`
			Completion int64 `json:"candidatesTokenCount"`
			Thoughts   int64 `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(gb, &gr); err != nil {
		return nil, fmt.Errorf("invalid Gemini response: %w", err)
	}
	text := ""
	if len(gr.Candidates) > 0 && len(gr.Candidates[0].Content.Parts) > 0 {
		for _, part := range gr.Candidates[0].Content.Parts {
			text += part.Text
		}
	}
	out := map[string]any{
		"id":     "chatcmpl-gemini",
		"object": "chat.completion",
		"model":  model,
		"choices": []map[string]any{
			{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"},
		},
	}
	if gr.Usage != nil {
		out["usage"] = map[string]int64{"prompt_tokens": gr.Usage.Prompt, "completion_tokens": gr.Usage.Completion + gr.Usage.Thoughts, "total_tokens": gr.Usage.Prompt + gr.Usage.Completion + gr.Usage.Thoughts}
	}
	ob, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Request:       req,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(ob)),
		ContentLength: int64(len(ob)),
	}, nil
}

// omMessage mirrors an OpenAI chat message for decoding the inbound body.
type omMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// GeminiCapability is a conservative guard until native streaming, tools and
// multimodal messages are implemented. Unsupported requests must not be silently
// downgraded to plain text or counted as provider failures.
func GeminiCapability(kind Kind, body []byte) error {
	if kind != "" && kind != KindOpenAI && kind != KindGemini {
		return fmt.Errorf("native Gemini currently supports non-streaming chat only")
	}
	var in struct {
		Stream         bool              `json:"stream"`
		Tools          []json.RawMessage `json:"tools"`
		Functions      []json.RawMessage `json:"functions"`
		ResponseFormat json.RawMessage   `json:"response_format"`
		Messages       []struct {
			Role      string            `json:"role"`
			Content   string            `json:"content"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return fmt.Errorf("native Gemini requires text messages: %w", err)
	}
	if in.Stream || len(in.Tools) > 0 || len(in.Functions) > 0 || len(in.ResponseFormat) > 0 {
		return fmt.Errorf("native Gemini currently supports non-streaming plain text chat only")
	}
	seenConversation := false
	for _, m := range in.Messages {
		if m.Role == "system" && !seenConversation && len(m.ToolCalls) == 0 {
			continue
		}
		if (m.Role != "user" && m.Role != "assistant") || len(m.ToolCalls) > 0 {
			return fmt.Errorf("native Gemini supports leading system instructions and user/assistant text messages only")
		}
		seenConversation = true
	}
	return nil
}
