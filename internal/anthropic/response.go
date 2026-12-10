package anthropic

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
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
}

func NewStreamConverter(w io.Writer, flush func(), model string) *StreamConverter {
	if flush == nil {
		flush = func() {}
	}
	return &StreamConverter{w: w, flush: flush, model: model, tools: map[int]int{}}
}

func (c *StreamConverter) emit(event string, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(c.w, "event: %s\ndata: %s\n\n", event, b)
	c.flush()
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

// Run consumes the upstream stream. A non-EOF read error means the upstream
// died mid-stream: an Anthropic error event is sent and the error returned.
func (c *StreamConverter) Run(r io.Reader) error {
	br := bufio.NewReaderSize(r, 64<<10)
	done := false
	for !done {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			done = c.handle(bytes.TrimSpace(line))
		}
		if err != nil {
			if err != io.EOF {
				c.begin()
				c.emit("error", map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": "upstream stream interrupted"}})
				return err
			}
			break
		}
	}
	c.finishStream()
	return nil
}

func (c *StreamConverter) handle(line []byte) (done bool) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return false
	}
	payload := bytes.TrimSpace(line[5:])
	if string(payload) == "[DONE]" {
		return true
	}
	var ch struct {
		Choices []struct {
			Delta struct {
				Content   *string       `json:"content"`
				ToolCalls []oaiToolCall `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *oaiUsage `json:"usage"`
	}
	if json.Unmarshal(payload, &ch) != nil {
		return false
	}
	if ch.Usage != nil {
		c.in, c.out = ch.Usage.Prompt, ch.Usage.Completion
	}
	if len(ch.Choices) == 0 {
		return false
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
	return false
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
