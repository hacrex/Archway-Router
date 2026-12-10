// Package anthropic translates the Anthropic Messages API to and from the
// OpenAI chat format, so Claude Code and other Anthropic clients can use any
// OpenAI-compatible provider (DeepSeek, Groq, OpenRouter, Ollama, ...).
package anthropic

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Request struct {
	Model         string          `json:"model"`
	System        json.RawMessage `json:"system"`
	Messages      []Message       `json:"messages"`
	MaxTokens     int             `json:"max_tokens"`
	Temperature   *float64        `json:"temperature"`
	TopP          *float64        `json:"top_p"`
	StopSequences []string        `json:"stop_sequences"`
	Stream        bool            `json:"stream"`
	Tools         []Tool          `json:"tools"`
	ToolChoice    json.RawMessage `json:"tool_choice"`
}

type Message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type Tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type Block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

// blocks accepts either a plain string or an array of content blocks.
func blocks(raw json.RawMessage) ([]Block, error) {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return nil, nil
	}
	if t[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return []Block{{Type: "text", Text: s}}, nil
	}
	var bl []Block
	if err := json.Unmarshal(raw, &bl); err != nil {
		return nil, fmt.Errorf("bad content: %w", err)
	}
	return bl, nil
}

func joinText(bl []Block) string {
	var parts []string
	for _, b := range bl {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func randID(prefix string) string {
	b := make([]byte, 12)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// ToOpenAI converts an Anthropic request into an OpenAI chat completions body.
func ToOpenAI(r *Request, includeUsage bool) ([]byte, error) {
	if len(r.Messages) == 0 {
		return nil, errors.New("messages must not be empty")
	}
	var msgs []map[string]any
	if sb, err := blocks(r.System); err != nil {
		return nil, err
	} else if s := joinText(sb); s != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": s})
	}

	for _, m := range r.Messages {
		bl, err := blocks(m.Content)
		if err != nil {
			return nil, err
		}
		switch m.Role {
		case "assistant":
			var calls []map[string]any
			for _, b := range bl {
				if b.Type != "tool_use" {
					continue
				}
				args := strings.TrimSpace(string(b.Input))
				if args == "" || args == "null" {
					args = "{}"
				}
				calls = append(calls, map[string]any{
					"id": b.ID, "type": "function",
					"function": map[string]any{"name": b.Name, "arguments": args},
				})
			}
			text := joinText(bl)
			if text == "" && len(calls) == 0 {
				continue
			}
			msg := map[string]any{"role": "assistant"}
			if text != "" {
				msg["content"] = text
			} else {
				msg["content"] = nil
			}
			if len(calls) > 0 {
				msg["tool_calls"] = calls
			}
			msgs = append(msgs, msg)
		case "user":
			var parts []map[string]any
			var toolMsgs []map[string]any
			allText := true
			for _, b := range bl {
				switch b.Type {
				case "text":
					parts = append(parts, map[string]any{"type": "text", "text": b.Text})
				case "image":
					if b.Source == nil {
						continue
					}
					url := b.Source.URL
					if b.Source.Type == "base64" {
						url = "data:" + b.Source.MediaType + ";base64," + b.Source.Data
					}
					parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
					allText = false
				case "tool_result":
					rb, err := blocks(b.Content)
					if err != nil {
						return nil, err
					}
					toolMsgs = append(toolMsgs, map[string]any{"role": "tool", "tool_call_id": b.ToolUseID, "content": joinText(rb)})
				}
			}
			// Tool results must directly follow the assistant tool_calls message.
			msgs = append(msgs, toolMsgs...)
			if len(parts) > 0 {
				if allText {
					var texts []string
					for _, p := range parts {
						texts = append(texts, p["text"].(string))
					}
					msgs = append(msgs, map[string]any{"role": "user", "content": strings.Join(texts, "\n\n")})
				} else {
					msgs = append(msgs, map[string]any{"role": "user", "content": parts})
				}
			}
		default:
			return nil, fmt.Errorf("unsupported role %q", m.Role)
		}
	}

	out := map[string]any{"model": r.Model, "messages": msgs}
	if r.MaxTokens > 0 {
		out["max_tokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if r.TopP != nil {
		out["top_p"] = *r.TopP
	}
	if len(r.StopSequences) > 0 {
		out["stop"] = r.StopSequences
	}
	if r.Stream {
		out["stream"] = true
		if includeUsage {
			out["stream_options"] = map[string]any{"include_usage": true}
		}
	}
	var tools []map[string]any
	for _, t := range r.Tools {
		if (t.Type != "" && t.Type != "custom") || len(t.InputSchema) == 0 {
			continue // Anthropic server tools (web search etc.) have no OpenAI equivalent
		}
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.InputSchema,
		}})
	}
	if len(tools) > 0 {
		out["tools"] = tools
		if tc := toolChoice(r.ToolChoice); tc != nil {
			out["tool_choice"] = tc
		}
	}
	return json.Marshal(out)
}

func toolChoice(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var tc struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &tc) != nil {
		return nil
	}
	switch tc.Type {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		return map[string]any{"type": "function", "function": map[string]any{"name": tc.Name}}
	}
	return nil
}

func stopReason(finish string, hasTool bool) string {
	switch {
	case hasTool || finish == "tool_calls" || finish == "function_call":
		return "tool_use"
	case finish == "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}
