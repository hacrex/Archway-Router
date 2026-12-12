package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	return &Gemini{Client: &http.Client{Transport: tr}}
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
	if model == "" {
		return nil, fmt.Errorf("model is required")
	}
	contents := []map[string]any{}
	for _, m := range in.Messages {
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{"role": role, "parts": []map[string]any{{"text": m.Content}}})
	}
	reqBody := map[string]any{"contents": contents}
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
	url := strings.TrimRight(r.BaseURL, "/") + "/v1beta/models/" + model + ":generateContent"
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
	gb, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	var gr struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(gb, &gr); err != nil {
		return nil, fmt.Errorf("invalid Gemini response: %w", err)
	}
	text := ""
	if len(gr.Candidates) > 0 && len(gr.Candidates[0].Content.Parts) > 0 {
		text = gr.Candidates[0].Content.Parts[0].Text
	}
	out := map[string]any{
		"id":     "chatcmpl-gemini",
		"object": "chat.completion",
		"model":  model,
		"choices": []map[string]any{
			{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"},
		},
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
