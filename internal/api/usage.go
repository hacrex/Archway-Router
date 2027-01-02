package api

import (
	"bytes"
	"encoding/json"
	"math"
)

const maxTapBody = 4 << 20

type streamProtocol uint8

const (
	protocolChat streamProtocol = iota
	protocolResponses
	protocolAnthropic
)

// usageTap watches the response bytes as they stream to the client and pulls
// out the OpenAI "usage" object. It never alters or delays the stream.
type usageTap struct {
	stream                                                   bool
	protocol                                                 streamProtocol
	body                                                     bytes.Buffer // non-stream: capped copy of the JSON body
	line                                                     []byte       // stream: current partial SSE line
	skip                                                     bool         // stream: current line exceeded the cap
	in, out                                                  int64
	seenIn, seenOut, terminal, finalUsage, invalid, overflow bool
}

type usageFields struct {
	Prompt        *int64 `json:"prompt_tokens"`
	Completion    *int64 `json:"completion_tokens"`
	Input         *int64 `json:"input_tokens"`
	Output        *int64 `json:"output_tokens"`
	CacheCreation *int64 `json:"cache_creation_input_tokens"`
	CacheRead     *int64 `json:"cache_read_input_tokens"`
	PromptDetails *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputDetails *struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

// usageObj covers both the chat completions usage shape (prompt_tokens and
// completion_tokens) and the Responses API shape (input_tokens and
// output_tokens, nested under "response" in stream events).
type usageObj struct {
	Usage    *usageFields `json:"usage"`
	Response *struct {
		Usage *usageFields `json:"usage"`
	} `json:"response"`
	// Anthropic streams nest usage under "message" (message_start) and
	// "delta" (message_delta).
	Message *struct {
		Usage *usageFields `json:"usage"`
	} `json:"message"`
	Delta *struct {
		Usage *usageFields `json:"usage"`
	} `json:"delta"`
}

func (o *usageObj) fields() *usageFields {
	if o.Usage != nil {
		return o.Usage
	}
	if o.Response != nil && o.Response.Usage != nil {
		return o.Response.Usage
	}
	if o.Message != nil && o.Message.Usage != nil {
		return o.Message.Usage
	}
	if o.Delta != nil && o.Delta.Usage != nil {
		return o.Delta.Usage
	}
	return nil
}

func (u *usageTap) Write(p []byte) (int, error) {
	if !u.stream {
		if len(p) <= maxTapBody-u.body.Len() && !u.overflow {
			u.body.Write(p)
		} else {
			u.overflow = true
		}
		return len(p), nil
	}
	for _, b := range p {
		if b == '\n' {
			u.handleLine()
			u.line, u.skip = u.line[:0], false
			continue
		}
		if u.skip {
			continue
		}
		if len(u.line) >= 1<<20 {
			u.skip = true
			u.overflow = true
			continue
		}
		u.line = append(u.line, b)
	}
	return len(p), nil
}

func (u *usageTap) handleLine() {
	if u.skip || !bytes.HasPrefix(u.line, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(u.line[5:])
	if bytes.Equal(data, []byte("[DONE]")) {
		u.terminal = u.protocol == protocolChat
		if !u.terminal {
			u.invalid = true
		}
		return
	}
	var e struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil {
		u.invalid = true
		return
	}
	if e.Type == "error" || e.Type == "response.failed" || e.Type == "response.incomplete" || (len(e.Error) > 0 && !bytes.Equal(e.Error, []byte("null"))) {
		u.invalid = true
	}
	switch e.Type {
	case "response.completed":
		if u.protocol == protocolResponses {
			u.terminal = true
		} else {
			u.invalid = true
		}
	case "message_stop":
		if u.protocol == protocolAnthropic {
			u.terminal = true
		} else {
			u.invalid = true
		}
	}
	if bytes.Contains(data, []byte(`"usage"`)) {
		u.set(data)
		var obj usageObj
		if json.Unmarshal(data, &obj) == nil {
			f := obj.fields()
			validFinal := (u.protocol == protocolChat && (e.Type == "" || e.Type == "chat.completion.chunk")) ||
				(u.protocol == protocolResponses && e.Type == "response.completed") ||
				(u.protocol == protocolAnthropic && e.Type == "message_delta")
			if f != nil && (f.Output != nil || f.Completion != nil) && validFinal {
				u.finalUsage = true
			}
		}
	}
}

// Keep the largest valid count across events. Presence (including explicit
// zero) is separate from value; partial or unknown usage never releases a hold.
func (u *usageTap) set(b []byte) {
	var o usageObj
	if json.Unmarshal(b, &o) != nil {
		u.invalid = true
		return
	}
	f := o.fields()
	if f == nil {
		return
	}
	in, out := f.Prompt, f.Completion
	if in == nil {
		in = f.Input
	}
	if out == nil {
		out = f.Output
	}
	if in != nil {
		n := *in
		if n < 0 {
			u.invalid = true
			return
		}
		for _, x := range []*int64{f.CacheCreation, f.CacheRead} {
			if x != nil {
				if *x < 0 || *x > math.MaxInt64-n {
					u.invalid = true
					return
				}
				n += *x
			}
		}
		if n > u.in {
			u.in = n
		}
		u.seenIn = true
	}
	if out != nil {
		if *out < 0 {
			u.invalid = true
			return
		}
		if *out > u.out {
			u.out = *out
		}
		u.seenOut = true
	}
	// Cache charges have a different tariff; strict settlement must retain full
	// configured reservation unless the operator reconciles actual billing.
	if f.CacheCreation != nil || f.CacheRead != nil || (f.PromptDetails != nil && f.PromptDetails.Cached != nil && *f.PromptDetails.Cached != 0) || (f.InputDetails != nil && f.InputDetails.Cached != nil && *f.InputDetails.Cached != 0) {
		u.invalid = true
	}
}

func (u *usageTap) Complete(embedding bool) bool {
	return !u.invalid && !u.overflow && u.seenIn && (embedding || u.seenOut) && (!u.stream || (u.terminal && u.finalUsage))
}

// Result returns the token counts found, (0, 0) when the provider sent none.
func (u *usageTap) Result() (in, out int64) {
	if u.stream {
		u.handleLine() // last line may lack a trailing newline
		u.line = u.line[:0]
	} else if u.body.Len() > 0 && !u.overflow {
		u.set(u.body.Bytes())
	}
	return u.in, u.out
}

// withStreamUsage asks the provider for a final usage chunk unless the client
// already set stream_options.
func withStreamUsage(raw []byte) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	if _, has := m["stream_options"]; has {
		return raw
	}
	m["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}
