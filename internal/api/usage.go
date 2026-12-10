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

type usageObj struct {
	Usage *struct {
		Prompt     int64 `json:"prompt_tokens"`
		Completion int64 `json:"completion_tokens"`
	} `json:"usage"`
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

func (u *usageTap) set(b []byte) {
	var o usageObj
	if json.Unmarshal(b, &o) == nil && o.Usage != nil {
		u.in, u.out = o.Usage.Prompt, o.Usage.Completion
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
