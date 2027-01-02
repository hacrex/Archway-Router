package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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
		Model               string          `json:"model"`
		Messages            []omMessage     `json:"messages"`
		Temperature         *float64        `json:"temperature"`
		MaxTokens           int             `json:"max_tokens"`
		MaxCompletionTokens int             `json:"max_completion_tokens"`
		TopP                *float64        `json:"top_p"`
		Stop                json.RawMessage `json:"stop"`
		Stream              bool            `json:"stream"`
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
	gc := map[string]any{}
	if in.Temperature != nil {
		gc["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		gc["topP"] = *in.TopP
	}
	limit := in.MaxTokens
	if in.MaxCompletionTokens > 0 {
		limit = in.MaxCompletionTokens
	}
	if limit > 0 {
		gc["maxOutputTokens"] = limit
	}
	if len(in.Stop) > 0 && string(in.Stop) != "null" {
		stop, err := geminiStop(in.Stop)
		if err != nil {
			return nil, err
		}
		if len(stop) > 0 {
			gc["stopSequences"] = stop
		}
	}
	if len(gc) > 0 {
		reqBody["generationConfig"] = gc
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
	req.Header = authHeaders(KindGemini, r.BaseURL, r.Key)
	req.Header.Set("Content-Type", "application/json")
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
			FinishReason string `json:"finishReason"`
			Content      struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
		Usage *struct {
			Prompt     *int64 `json:"promptTokenCount"`
			Completion *int64 `json:"candidatesTokenCount"`
			Cached     int64  `json:"cachedContentTokenCount"`
			Thoughts   int64  `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(gb, &gr); err != nil {
		return nil, fmt.Errorf("invalid Gemini response: %w", err)
	}
	text, finish := "", "stop"
	if len(gr.Candidates) == 0 {
		if gr.PromptFeedback.BlockReason == "" || gr.PromptFeedback.BlockReason == "BLOCK_REASON_UNSPECIFIED" {
			return nil, fmt.Errorf("Gemini response has no candidates")
		}
		finish = "content_filter"
	} else {
		if len(gr.Candidates) > 1 {
			return nil, fmt.Errorf("unexpected multiple Gemini candidates")
		}
		switch gr.Candidates[0].FinishReason {
		case "", "STOP":
			finish = "stop" // empty allowed for older compatible servers
		case "MAX_TOKENS":
			finish = "length"
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "MODEL_ARMOR":
			finish = "content_filter"
		default:
			return nil, fmt.Errorf("unsupported Gemini finish reason")
		}
		for _, part := range gr.Candidates[0].Content.Parts {
			if !part.Thought {
				text += part.Text
			}
		}
	}
	out := map[string]any{
		"id":     "chatcmpl-gemini",
		"object": "chat.completion",
		"model":  model,
		"choices": []map[string]any{
			{"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": finish},
		},
	}
	if u := gr.Usage; u != nil && u.Prompt != nil && u.Completion != nil && *u.Prompt >= 0 && *u.Completion >= 0 && u.Thoughts >= 0 && u.Cached >= 0 && *u.Completion <= math.MaxInt64-u.Thoughts && *u.Prompt <= math.MaxInt64-(*u.Completion+u.Thoughts) {
		// Retain cache metadata so strict accounting does not settle against
		// a tariff that may differ from the configured token-only prices.
		usage := map[string]any{"prompt_tokens": *u.Prompt, "completion_tokens": *u.Completion + u.Thoughts, "total_tokens": *u.Prompt + *u.Completion + u.Thoughts}
		if u.Cached > 0 {
			usage["prompt_tokens_details"] = map[string]int64{"cached_tokens": u.Cached}
		}
		out["usage"] = usage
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
	if in.Stream || len(in.Tools) > 0 || len(in.Functions) > 0 {
		return fmt.Errorf("native Gemini currently supports non-streaming plain text chat only")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return err
	}
	if v := fields["response_format"]; len(v) > 0 && string(v) != "null" {
		var f struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(v, &f) != nil || f.Type != "text" {
			return fmt.Errorf("native Gemini does not support structured output translation")
		}
	}
	for _, k := range []string{"n", "best_of"} {
		if v := fields[k]; len(v) > 0 && string(v) != "null" {
			var n int
			if json.Unmarshal(v, &n) != nil || n != 1 {
				return fmt.Errorf("native Gemini does not support multiple completions")
			}
		}
	}
	for _, k := range []string{"logprobs", "top_logprobs", "logit_bias", "audio", "modalities", "prediction", "web_search_options", "reasoning_effort", "frequency_penalty", "presence_penalty"} {
		if v := fields[k]; len(v) > 0 && string(v) != "null" && string(v) != "false" && string(v) != "0" && string(v) != `"off"` && string(v) != `"none"` {
			return fmt.Errorf("native Gemini does not translate %s", k)
		}
	}
	if v := fields["stop"]; len(v) > 0 && string(v) != "null" {
		if _, err := geminiStop(v); err != nil {
			return err
		}
	}
	var limits []int
	for _, k := range []string{"max_tokens", "max_completion_tokens"} {
		if v := fields[k]; len(v) > 0 && string(v) != "null" {
			var n int
			if json.Unmarshal(v, &n) != nil || n < 0 {
				return fmt.Errorf("invalid Gemini output limit")
			}
			if n > 0 {
				limits = append(limits, n)
			}
		}
	}
	if len(limits) == 2 && limits[0] != limits[1] {
		return fmt.Errorf("conflicting output token limits")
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

func geminiStop(raw json.RawMessage) ([]string, error) {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		if one == "" {
			return nil, fmt.Errorf("empty stop sequence")
		}
		return []string{one}, nil
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil || len(many) > 5 {
		return nil, fmt.Errorf("Gemini stop must be a string or up to five strings")
	}
	for _, s := range many {
		if s == "" {
			return nil, fmt.Errorf("empty stop sequence")
		}
	}
	return many, nil
}
