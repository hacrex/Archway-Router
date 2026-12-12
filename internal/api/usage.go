package api

import (
	"bytes"
	"encoding/json"
)

const maxTapBody = 4 << 20

// usageTap watches the response bytes as they stream to the client and pulls
// out the OpenAI "usage" object. It never alters or delays the stream.
type usageTap struct {
	stream  bool
	body    bytes.Buffer // non-stream: capped copy of the JSON body
	line    []byte       // stream: current partial SSE line
	skip    bool         // stream: current line exceeded the cap
	in, out int64
}

type usageFields struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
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
		if u.body.Len() < maxTapBody {
			u.body.Write(p)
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
			continue
		}
		u.line = append(u.line, b)
	}
	return len(p), nil
}

func (u *usageTap) handleLine() {
	if u.skip || !bytes.HasPrefix(u.line, []byte("data:")) || !bytes.Contains(u.line, []byte(`"usage"`)) {
		return
	}
	u.set(bytes.TrimSpace(u.line[5:]))
}

// set keeps the largest counts seen. Token counts only grow within one
// response, and Anthropic splits them across message_start (input) and
// message_delta (output), so overwriting would lose the input count.
func (u *usageTap) set(b []byte) {
	var o usageObj
	if json.Unmarshal(b, &o) != nil {
		return
	}
	f := o.fields()
	if f == nil {
		return
	}
	in, out := f.Prompt, f.Completion
	if in == 0 && out == 0 { // Responses API field names
		in, out = f.Input, f.Output
	}
	if in > u.in {
		u.in = in
	}
	if out > u.out {
		u.out = out
	}
}

// Result returns the token counts found, (0, 0) when the provider sent none.
func (u *usageTap) Result() (in, out int64) {
	if u.stream {
		u.handleLine() // last line may lack a trailing newline
		u.line = u.line[:0]
	} else if u.body.Len() > 0 && u.body.Len() < maxTapBody {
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
