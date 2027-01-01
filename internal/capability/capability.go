// Package capability describes gateway translation support separately from
// operator-declared model support. Discovery is informational, not authorization.
package capability

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/config"
)

type Profile struct {
	Adapter         map[string]string `json:"adapter"`
	Model           map[string]string `json:"model"`
	Effective       map[string]string `json:"effective"`
	MaxInputTokens  int64             `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int64             `json:"max_output_tokens,omitempty"`
	ContextWindow   int64             `json:"context_window,omitempty"`
}

func For(kind adapter.Kind, m config.ModelCapabilities) Profile {
	p := Profile{Adapter: map[string]string{}, Model: map[string]string{}, Effective: map[string]string{}, MaxInputTokens: m.MaxInputTokens, MaxOutputTokens: m.MaxOutputTokens, ContextWindow: m.ContextWindow}
	for _, f := range config.Features() {
		a := config.Supported // passthrough is protocol support, not model support
		switch kind {
		case adapter.KindGemini:
			if f != "chat" {
				a = config.Unsupported
			}
		case adapter.KindAnthropic:
			if f == "chat" || f == "responses" || f == "embeddings" || f == "audio" {
				a = config.Unsupported
			}
		default:
			if f == "messages" {
				a = config.Unsupported
			} // translated by API before dispatch
		}
		v := m.Features[f]
		if v == "" {
			v = config.Unknown
		}
		e := v
		if a == config.Unsupported {
			e = a
		}
		p.Adapter[f], p.Model[f], p.Effective[f] = a, v, e
	}
	return p
}

type Requirements struct {
	Features     []string
	OutputTokens int64
}

// Inspect observes the request actually going upstream (after translation).
// It is not a tokenizer and does not estimate image/audio context size.
func Inspect(kind adapter.Kind, body []byte) (Requirements, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil || m == nil {
		return Requirements{}, fmt.Errorf("invalid request JSON")
	}
	f := map[string]bool{}
	switch kind {
	case adapter.KindAnthropic:
		f["messages"] = true
	case adapter.KindResponses:
		f["responses"] = true
	case adapter.KindEmbeddings:
		f["embeddings"] = true
	default:
		f["chat"] = true
	}
	present := func(k string) bool {
		v, ok := m[k]
		return ok && string(v) != "null" && string(v) != "[]" && string(v) != "{}" && string(v) != "false"
	}
	if string(m["stream"]) == "true" {
		f["streaming"] = true
	}
	for _, k := range []string{"tools", "functions", "tool_choice", "function_call"} {
		if present(k) && string(m[k]) != "\"none\"" {
			f["tools"] = true
		}
	}
	if present("response_format") {
		var format struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(m["response_format"], &format) != nil || format.Type != "text" {
			f["structured_output"] = true
		}
	}
	if present("output_format") {
		f["structured_output"] = true
	}
	var outputConfig map[string]json.RawMessage
	if json.Unmarshal(m["output_config"], &outputConfig) == nil {
		if len(outputConfig["format"]) > 0 && string(outputConfig["format"]) != "null" {
			f["structured_output"] = true
		}
		if len(outputConfig["effort"]) > 0 && string(outputConfig["effort"]) != "null" {
			f["reasoning"] = true
		}
	}
	if present("reasoning") || present("thinking") || (present("reasoning_effort") && string(m["reasoning_effort"]) != "\"off\"" && string(m["reasoning_effort"]) != "\"none\"") {
		f["reasoning"] = true
	}
	if present("audio") {
		f["audio"] = true
	}
	var modalities []string
	_ = json.Unmarshal(m["modalities"], &modalities)
	for _, v := range modalities {
		if v == "audio" {
			f["audio"] = true
		}
	}
	// Only inspect protocol content blocks; never scan arbitrary tool payloads
	// or user text for keywords. No URL dereferencing.
	var scan func(json.RawMessage, int)
	scan = func(raw json.RawMessage, depth int) {
		if depth > 6 || len(raw) == 0 {
			return
		}
		switch raw[0] {
		case '[':
			var a []json.RawMessage
			if json.Unmarshal(raw, &a) == nil {
				for _, x := range a {
					scan(x, depth+1)
				}
			}
		case '{':
			var o map[string]json.RawMessage
			if json.Unmarshal(raw, &o) != nil {
				return
			}
			var typ, role string
			_ = json.Unmarshal(o["type"], &typ)
			_ = json.Unmarshal(o["role"], &role)
			switch typ {
			case "image", "image_url", "input_image":
				f["vision"] = true
			case "audio", "input_audio", "audio_url":
				f["audio"] = true
			case "tool_use", "tool_result", "function_call", "function_call_output":
				f["tools"] = true
			case "thinking", "redacted_thinking":
				f["reasoning"] = true
			}
			var tc []json.RawMessage
			_ = json.Unmarshal(o["tool_calls"], &tc)
			if role == "tool" || role == "function" || len(tc) > 0 || len(o["function_call"]) > 2 && string(o["function_call"]) != "null" {
				f["tools"] = true
			}
			if role != "" || typ == "message" {
				scan(o["content"], depth+1)
			}
		}
	}
	scan(m["messages"], 0)
	if kind == adapter.KindResponses {
		scan(m["input"], 0)
		var t map[string]json.RawMessage
		if json.Unmarshal(m["text"], &t) == nil && len(t["format"]) > 0 {
			var format struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(t["format"], &format) != nil || format.Type != "text" {
				f["structured_output"] = true
			}
		}
	}
	var req Requirements
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v, ok := m[k]; ok && string(v) != "null" {
			var n int64
			if json.Unmarshal(v, &n) != nil || n < 0 {
				return Requirements{}, fmt.Errorf("invalid %s", k)
			}
			if n > req.OutputTokens {
				req.OutputTokens = n
			}
		}
	}
	for k := range f {
		req.Features = append(req.Features, k)
	}
	sort.Strings(req.Features)
	return req, nil
}

func (p Profile) Check(req Requirements, requireKnown bool) error {
	for _, f := range req.Features {
		s := p.Effective[f]
		if s == config.Unsupported {
			return fmt.Errorf("capability %s unsupported", f)
		}
		if requireKnown && s != config.Supported {
			return fmt.Errorf("capability %s not verified in model configuration", f)
		}
	}
	if p.MaxOutputTokens > 0 && req.OutputTokens > p.MaxOutputTokens {
		return fmt.Errorf("requested output exceeds model limit")
	}
	if p.ContextWindow > 0 && req.OutputTokens > p.ContextWindow {
		return fmt.Errorf("requested output exceeds model context window")
	}
	return nil
}
