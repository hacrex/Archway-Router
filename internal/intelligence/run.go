package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/knowledge"
	"github.com/example/archway/internal/mcp"
)

type ChatResult struct {
	Answer string          `json:"answer,omitempty"`
	JSON   json.RawMessage `json:"json,omitempty"`
}
type RunOptions struct {
	Store                *knowledge.Store
	Registry             mcp.Registry
	Agent                agent.Options
	Approve              agent.Approver
	AllowCloudToolOutput bool
	Limit                int
}
type Result struct {
	Plan     Plan                 `json:"plan"`
	Chat     *ChatResult          `json:"chat,omitempty"`
	Document *knowledge.RAGResult `json:"document,omitempty"`
	Agent    *agent.Result        `json:"agent,omitempty"`
}

// Run performs exactly one selected workflow using existing protected engines.
// It does not silently choose a new route after a failure.
func (c *Client) Run(ctx context.Context, o Options, prompt string, opts RunOptions) (res Result, err error) {
	if strings.TrimSpace(prompt) == "" || len(prompt) > 8192 || !utf8.ValidString(prompt) {
		return res, errors.New("prompt must be nonempty bounded UTF-8")
	}
	// Fail before metadata if explicit resources are missing or contradictory.
	handler, _, err := taskClass(o.Task)
	if err != nil {
		return res, err
	}
	if handler == "plan-only" {
		return res, errors.New("vision requires an explicit image through intelligence productivity")
	}
	if handler == "rag" && (opts.Store == nil || opts.Limit < 1 || opts.Limit > 20) {
		return res, errors.New("document task requires a knowledge store and valid retrieval limit")
	}
	if handler != "rag" && opts.Store != nil {
		return res, errors.New("knowledge store valid only for document task")
	}
	isAgent := handler == "agent-native" || handler == "agent-json"
	if isAgent && (len(opts.Registry.Servers) == 0 || opts.Approve == nil) {
		return res, errors.New("agent task requires reviewed registry and interactive approval")
	}
	if !isAgent && (len(opts.Registry.Servers) != 0 || opts.AllowCloudToolOutput || opts.Approve != nil) {
		return res, errors.New("agent flags only valid for agent task")
	}
	if opts.AllowCloudToolOutput && !o.AllowCloud {
		return res, errors.New("cloud tool output requires cloud generation consent")
	}
	res.Plan, err = c.Plan(ctx, o)
	if err != nil {
		return res, err
	}
	if err = c.recheck(ctx, o, res.Plan); err != nil {
		return res, err
	}
	local := res.Plan.Execution == "local_only"
	switch handler {
	case "chat":
		a, e := c.chat(ctx, o, res.Plan, prompt)
		res.Chat = &a
		return res, e
	case "rag":
		g, e := knowledge.NewGatewayGenerator(c.origin, res.Plan.Selected, c.key, !local)
		if e != nil {
			return res, e
		}
		retrieval, e := opts.Store.LexicalSearch(ctx, prompt, opts.Limit)
		if e != nil {
			return res, e
		}
		// Offline lexical retrieval contains no embedding provider calls.
		a, e := g.Answer(ctx, prompt, retrieval, knowledge.GenerationOptions{ContextBytes: o.ContextBytes, AnswerTokens: o.AnswerTokens})
		res.Document = &a
		return res, e
	default:
		if local && opts.AllowCloudToolOutput {
			return res, errors.New("selected route is local; cloud tool-output flag not applicable")
		}
		g, e := agent.NewGateway(c.origin, res.Plan.Selected, c.key, !local)
		if e != nil {
			return res, e
		}
		aopts := opts.Agent
		aopts.Mode = "native"
		if handler == "agent-json" {
			aopts.Mode = "json"
		}
		aopts.ContextBytes = o.ContextBytes
		aopts.AnswerTokens = o.AnswerTokens
		aopts.AllowCloudOutput = opts.AllowCloudToolOutput
		a, e := agent.Run(ctx, g, opts.Registry, prompt, aopts, opts.Approve)
		res.Agent = &a
		return res, e
	}
}
func (c *Client) chat(ctx context.Context, o Options, p Plan, prompt string) (ChatResult, error) {
	var result ChatResult
	system := "Answer the user's task clearly. Do not claim tool execution or external access."
	if o.Task == "code" {
		system += " Provide code or development guidance; do not claim to have executed it."
	}
	if o.Task == "structured" {
		system += " Return a single valid JSON object."
	}
	body := map[string]any{"model": p.Selected, "stream": false, "max_tokens": o.AnswerTokens, "messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": prompt}}}
	if o.Task == "structured" {
		body["response_format"] = map[string]string{"type": "json_object"}
	}
	b, err := json.Marshal(body)
	if err != nil || len(b) > o.ContextBytes {
		return result, errors.New("chat request exceeds context bytes")
	}
	raw, err := c.request(ctx, "POST", "/v1/chat/completions", b, p.Execution == "local_only")
	if err != nil {
		return result, err
	}
	return parseChatReply(raw, o.Task == "structured")
}
func parseChatReply(raw []byte, structured bool) (ChatResult, error) {
	var result ChatResult
	var reply struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Role     string            `json:"role"`
				Content  string            `json:"content"`
				Calls    []json.RawMessage `json:"tool_calls"`
				Function json.RawMessage   `json:"function_call"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &reply) != nil || len(reply.Choices) != 1 {
		return result, errors.New("invalid chat reply")
	}
	choice := reply.Choices[0]
	if choice.Finish != "stop" || choice.Message.Role != "assistant" || strings.TrimSpace(choice.Message.Content) == "" || len(choice.Message.Content) > 16384 || len(choice.Message.Calls) > 0 || (len(choice.Message.Function) > 0 && string(choice.Message.Function) != "null") {
		return result, errors.New("incomplete or unrequested tool response")
	}
	if structured {
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(choice.Message.Content), &obj) != nil || obj == nil {
			return result, errors.New("model did not return a valid JSON object")
		}
		result.JSON = json.RawMessage(choice.Message.Content)
	} else {
		result.Answer = choice.Message.Content
	}
	return result, nil
}
