// Package api provides token trimming for oversized requests.
//
// Trimming is optional and configured per combo via config.Combo.TrimTokens
// (maximum estimated input tokens, 0 = disabled). When a combo has a limit and
// the client does not send the bypass header X-Archway-Bypass-Trimming, older
// messages are dropped from the request body until it fits, keeping the system
// message and the last message. Token counts are a rough heuristic (about 4
// bytes per token), sufficient for a safety valve; they are not used for
// billing.
package api

import (
	"encoding/json"
	"fmt"
)

const bypassTrimHeader = "X-Archway-Bypass-Trimming"

// estimateTokens returns a rough token count for a JSON request body.
func estimateTokens(body []byte) int {
	return len(body)/4 + 1
}

// trimOpenAI drops the oldest non-system messages from an OpenAI-style chat
// completions body until the estimated token count is at or under maxTokens.
// The system message and the last message are always kept.
func trimOpenAI(body []byte, maxTokens int) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	rawMsgs, ok := m["messages"]
	if !ok || len(rawMsgs) == 0 {
		return body, nil
	}
	var msgs []map[string]json.RawMessage
	if err := json.Unmarshal(rawMsgs, &msgs); err != nil {
		return nil, fmt.Errorf("invalid messages array: %w", err)
	}
	msgTokens := make([]int, len(msgs))
	total := 0
	for i, msg := range msgs {
		b, _ := json.Marshal(msg)
		msgTokens[i] = estimateTokens(b)
		total += msgTokens[i]
	}
	if total <= maxTokens {
		return body, nil
	}
	keep := make([]bool, len(msgs))
	for i := range keep {
		keep[i] = true
	}
	roleOf := func(msg map[string]json.RawMessage) string {
		var role string
		if r, ok := msg["role"]; ok {
			_ = json.Unmarshal(r, &role)
		}
		return role
	}
	// Drop oldest non-system messages, never the last one.
	for i := 0; i < len(msgs)-1 && total > maxTokens; i++ {
		if roleOf(msgs[i]) == "system" {
			continue
		}
		total -= msgTokens[i]
		keep[i] = false
	}
	// If still over, drop everything except system messages and the last message.
	if total > maxTokens {
		for i := 0; i < len(msgs)-1 && total > maxTokens; i++ {
			if roleOf(msgs[i]) == "system" || keep[i] == false {
				continue
			}
			total -= msgTokens[i]
			keep[i] = false
		}
	}
	var kept []map[string]json.RawMessage
	for i, k := range keep {
		if k {
			kept = append(kept, msgs[i])
		}
	}
	if len(kept) == 0 {
		kept = append(kept, msgs[len(msgs)-1])
	}
	m["messages"], _ = json.Marshal(kept)
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return out, nil
}
