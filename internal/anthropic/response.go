package anthropic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/example/archway/internal/sse"
)

type oaiToolCall struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaiUsage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
}

func validJSONObject(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" {
		return json.RawMessage(`{}`)
	}
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(map[string]string{"_raw": s})
	return b
}

// ConvertResponse turns a non-streaming OpenAI response into an Anthropic message.
func ConvertResponse(body []byte, model string) ([]byte, error) {
	var r struct {
		Choices []struct {
			Message struct {
				Content   *string       `json:"content"`
				ToolCalls []oaiToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *oaiUsage `json:"usage"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("upstream returned invalid JSON: %w", err)
	}
	content := []any{}
	finish, hasTool := "", false
	if len(r.Choices) > 0 {
		ch := r.Choices[0]
		finish = ch.FinishReason
		if ch.Message.Content != nil && *ch.Message.Content != "" {
			content = append(content, map[string]any{"type": "text", "text": *ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			id := tc.ID
			if id == "" {
				id = randID("toolu_")
			}
			hasTool = true
			content = append(content, map[string]any{"type": "tool_use", "id": id, "name": tc.Function.Name, "input": validJSONObject(tc.Function.Arguments)})
		}
	}
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}
	var in, out int64
	if r.Usage != nil {
		in, out = r.Usage.Prompt, r.Usage.Completion
	}
	return json.Marshal(map[string]any{
		"id": randID("msg_"), "type": "message", "role": "assistant", "model": model,
		"content": content, "stop_reason": stopReason(finish, hasTool), "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": in, "output_tokens": out},
	})
}

// StreamConverter rewrites an OpenAI SSE stream as an Anthropic SSE stream.
type StreamConverter struct {
	w     io.Writer
	flush func()
	model string

	started  bool
	open     bool
	idx      int         // next block index
	tools    map[int]int // OpenAI tool index -> Anthropic block index
	hasTool  bool
	finish   string
	textOpen bool
	in, out  int64
	writeErr error
}

func NewStreamConverter(w io.Writer, flush func(), model string) *StreamConverter {
	if flush == nil {
		flush = func() {}
	}
	return &StreamConverter{w: w, flush: flush, model: model, tools: map[int]int{}}
}

func (c *StreamConverter) emit(event string, v any) {
	b, _ := json.Marshal(v)
	if c.writeErr != nil {
		return
	}
	_, c.writeErr = fmt.Fprintf(c.w, "event: %s\ndata: %s\n\n", event, b)
	if c.writeErr == nil {
		c.flush()
	}
}

func (c *StreamConverter) begin() {
	if c.started {
		return
	}
	c.started = true
	c.emit("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": randID("msg_"), "type": "message", "role": "assistant", "model": c.model,
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
	}})
}

func (c *StreamConverter) closeBlock() {
	if c.open {
		c.emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": c.idx - 1})
		c.open = false
		c.textOpen = false
	}
}

func (c *StreamConverter) openBlock(block map[string]any) int {
	c.closeBlock()
	c.begin()
	c.emit("content_block_start", map[string]any{"type": "content_block_start", "index": c.idx, "content_block": block})
	c.open = true
	c.idx++
	return c.idx - 1
}

// ErrInvalidStream identifies protocol failures, not downstream write errors.
var ErrInvalidStream = errors.New("invalid or incomplete upstream SSE stream")
var errDone = errors.New("SSE terminal received")

// Run converts only complete SSE events; a truncated upstream never emits a
// synthetic message_stop. The error is intentionally generic (no provider body).
func (c *StreamConverter) Run(r io.Reader) error {
	var decoder sse.Decoder
	buf := make([]byte, 32<<10)
	interrupt := func(err error) error {
		c.begin()
		c.emit("error", map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": "upstream stream interrupted"}})
		if c.writeErr != nil {
			return c.writeErr
		}
		return err
	}
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			err := decoder.Feed(buf[:n], func(e sse.Event) error {
				if c.writeErr != nil {
					return c.writeErr
				}
				if e.Type != "" && e.Type != "message" {
					return ErrInvalidStream
				}
				payload := bytes.TrimSpace(e.Data)
				if string(payload) == "[DONE]" {
					return errDone
				}
				if err := c.handle(payload); err != nil {
					return err
				}
				return c.writeErr
			})
			if c.writeErr != nil {
				return c.writeErr
			}
			if errors.Is(err, errDone) {
				c.finishStream()
				return c.writeErr
			}
			if err != nil {
				return interrupt(ErrInvalidStream)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return interrupt(ErrInvalidStream)
			}
			return interrupt(readErr)
		}
	}
}

func (c *StreamConverter) handle(payload []byte) error {
	var ch struct {
		Choices []struct {
			Delta struct {
				Content   *string       `json:"content"`
				ToolCalls []oaiToolCall `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *oaiUsage       `json:"usage"`
		Error json.RawMessage `json:"error"`
		Type  string          `json:"type"`
	}
	if len(payload) == 0 || payload[0] != '{' || json.Unmarshal(payload, &ch) != nil || (len(ch.Error) > 0 && string(ch.Error) != "null") || ch.Type == "error" {
		return ErrInvalidStream
	}
	if ch.Usage != nil {
		c.in, c.out = ch.Usage.Prompt, ch.Usage.Completion
	}
	if len(ch.Choices) == 0 {
		return nil
	}
	d := ch.Choices[0]
	if d.Delta.Content != nil && *d.Delta.Content != "" {
		if !c.open || !c.isTextOpen() {
			c.openBlock(map[string]any{"type": "text", "text": ""})
			c.textOpen = true
		}
		c.emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": c.idx - 1,
			"delta": map[string]any{"type": "text_delta", "text": *d.Delta.Content}})
	}
	for _, tc := range d.Delta.ToolCalls {
		key := 0
		if tc.Index != nil {
			key = *tc.Index
		}
		bi, seen := c.tools[key]
		if !seen || tc.ID != "" || tc.Function.Name != "" {
			id := tc.ID
			if id == "" {
				id = randID("toolu_")
			}
			bi = c.openBlock(map[string]any{"type": "tool_use", "id": id, "name": tc.Function.Name, "input": map[string]any{}})
			c.textOpen = false
			c.tools[key] = bi
			c.hasTool = true
		}
		if tc.Function.Arguments != "" && c.open && bi == c.idx-1 {
			c.emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": bi,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Function.Arguments}})
		}
	}
	if d.FinishReason != nil && *d.FinishReason != "" {
		c.finish = *d.FinishReason
	}
	return nil
}

func (c *StreamConverter) isTextOpen() bool { return c.textOpen }

func (c *StreamConverter) finishStream() {
	if c.idx == 0 {
		c.openBlock(map[string]any{"type": "text", "text": ""})
	}
	c.closeBlock()
	c.begin()
	c.emit("message_delta", map[string]any{"type": "message_delta",
		"delta": map[string]any{"stop_reason": stopReason(c.finish, c.hasTool), "stop_sequence": nil},
		"usage": map[string]any{"input_tokens": c.in, "output_tokens": c.out}})
	c.emit("message_stop", map[string]any{"type": "message_stop"})
}
