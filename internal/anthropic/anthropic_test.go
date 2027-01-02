package anthropic

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func conv(t *testing.T, js string) map[string]any {
	t.Helper()
	var r Request
	if err := json.Unmarshal([]byte(js), &r); err != nil {
		t.Fatal(err)
	}
	b, err := ToOpenAI(&r, true)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(b, &m)
	return m
}

func TestToOpenAIToolConversation(t *testing.T) {
	m := conv(t, `{
	 "model":"hermes","max_tokens":100,"system":[{"type":"text","text":"be brief"}],
	 "tools":[{"name":"ls","description":"list","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}],
	 "tool_choice":{"type":"any"},
	 "messages":[
	  {"role":"user","content":"list files"},
	  {"role":"assistant","content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"t1","name":"ls","input":{"path":"."}}]},
	  {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"a.txt"}]},{"type":"text","text":"thanks"}]}
	 ]}`)
	msgs := m["messages"].([]any)
	roles := []string{}
	for _, x := range msgs {
		roles = append(roles, x.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool,user" {
		t.Fatalf("roles = %v", roles)
	}
	asst := msgs[2].(map[string]any)
	call := asst["tool_calls"].([]any)[0].(map[string]any)
	fn := call["function"].(map[string]any)
	if call["id"] != "t1" || fn["name"] != "ls" || fn["arguments"] != `{"path":"."}` {
		t.Fatalf("call = %v", call)
	}
	tool := msgs[3].(map[string]any)
	if tool["tool_call_id"] != "t1" || tool["content"] != "a.txt" {
		t.Fatalf("tool msg = %v", tool)
	}
	if len(m["tools"].([]any)) != 1 || m["tool_choice"] != "required" {
		t.Fatalf("tools/choice wrong: %v %v", m["tools"], m["tool_choice"])
	}
	if m["max_tokens"].(float64) != 100 {
		t.Fatal("max_tokens lost")
	}
}

func TestToOpenAIImageAndErrors(t *testing.T) {
	m := conv(t, `{"model":"x","messages":[{"role":"user","content":[{"type":"text","text":"see"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`)
	parts := m["messages"].([]any)[0].(map[string]any)["content"].([]any)
	img := parts[1].(map[string]any)["image_url"].(map[string]any)["url"]
	if img != "data:image/png;base64,AAAA" {
		t.Fatalf("img = %v", img)
	}
	if _, err := ToOpenAI(&Request{}, false); err == nil {
		t.Fatal("empty messages should fail")
	}
}

func TestConvertResponseText(t *testing.T) {
	out, err := ConvertResponse([]byte(`{"choices":[{"message":{"content":"hello"},"finish_reason":"length"}],"usage":{"prompt_tokens":3,"completion_tokens":4}}`), "hermes")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(out, &m)
	c := m["content"].([]any)[0].(map[string]any)
	u := m["usage"].(map[string]any)
	if m["type"] != "message" || m["model"] != "hermes" || c["text"] != "hello" || m["stop_reason"] != "max_tokens" ||
		u["input_tokens"].(float64) != 3 || u["output_tokens"].(float64) != 4 {
		t.Fatalf("%s", out)
	}
}

func TestConvertResponseToolCall(t *testing.T) {
	out, _ := ConvertResponse([]byte(`{"choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","function":{"name":"ls","arguments":"{\"p\":1}"}}]},"finish_reason":"stop"}]}`), "m")
	var m map[string]any
	json.Unmarshal(out, &m)
	c := m["content"].([]any)[0].(map[string]any)
	if c["type"] != "tool_use" || c["name"] != "ls" || c["input"].(map[string]any)["p"].(float64) != 1 || m["stop_reason"] != "tool_use" {
		t.Fatalf("%s", out)
	}
}

type event struct {
	name string
	data map[string]any
}

func parseSSE(t *testing.T, s string) []event {
	var evs []event
	for _, blk := range strings.Split(strings.TrimSpace(s), "\n\n") {
		lines := strings.Split(blk, "\n")
		var e event
		e.name = strings.TrimPrefix(lines[0], "event: ")
		if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &e.data); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, e)
	}
	return evs
}

func names(evs []event) string {
	var n []string
	for _, e := range evs {
		n = append(n, e.name)
	}
	return strings.Join(n, ",")
}

func TestStreamTextThenTool(t *testing.T) {
	up := "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"ls\",\"arguments\":\"\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"{\\\"p\\\":\"}}]}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n" +
		"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":6}}\n\ndata: [DONE]\n\n"
	var buf bytes.Buffer
	if err := NewStreamConverter(&buf, nil, "hermes").Run(strings.NewReader(up)); err != nil {
		t.Fatal(err)
	}
	evs := parseSSE(t, buf.String())
	want := "message_start,content_block_start,content_block_delta,content_block_delta,content_block_stop," +
		"content_block_start,content_block_delta,content_block_delta,content_block_stop,message_delta,message_stop"
	if names(evs) != want {
		t.Fatalf("events:\n got %s\nwant %s", names(evs), want)
	}
	if evs[1].data["content_block"].(map[string]any)["type"] != "text" || evs[5].data["content_block"].(map[string]any)["type"] != "tool_use" {
		t.Fatal("block types wrong")
	}
	if evs[5].data["index"].(float64) != 1 {
		t.Fatal("tool block should be index 1")
	}
	var args string
	for _, e := range evs[6:8] {
		args += e.data["delta"].(map[string]any)["partial_json"].(string)
	}
	if args != `{"p":1}` {
		t.Fatalf("args = %q", args)
	}
	md := evs[9].data
	u := md["usage"].(map[string]any)
	if md["delta"].(map[string]any)["stop_reason"] != "tool_use" || u["input_tokens"].(float64) != 5 || u["output_tokens"].(float64) != 6 {
		t.Fatalf("message_delta = %v", md)
	}
}

func TestStreamEmptyStillWellFormed(t *testing.T) {
	var buf bytes.Buffer
	NewStreamConverter(&buf, nil, "m").Run(strings.NewReader("data: [DONE]\n\n"))
	if got := names(parseSSE(t, buf.String())); got != "message_start,content_block_start,content_block_stop,message_delta,message_stop" {
		t.Fatal(got)
	}
}

type brokenReader struct{ sent bool }

func (b *brokenReader) Read(p []byte) (int, error) {
	if !b.sent {
		b.sent = true
		return copy(p, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"), nil
	}
	return 0, bytes.ErrTooLarge // any non-EOF error
}

func TestStreamUpstreamBreakSendsErrorEvent(t *testing.T) {
	var buf bytes.Buffer
	err := NewStreamConverter(&buf, nil, "m").Run(&brokenReader{})
	if err == nil || !strings.Contains(buf.String(), "event: error") || strings.Contains(buf.String(), "message_stop") {
		t.Fatalf("err=%v out=%s", err, buf.String())
	}
}

func TestTruncatedOrErrorStreamNeverSignalsSuccess(t *testing.T) {
	for _, input := range []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n",
		"data: [DONE]\n",
		"data: {\"error\":{\"message\":\"secret upstream diagnostic\"}}\n\ndata: [DONE]\n\n",
		"data: invalid\n\n",
	} {
		var b bytes.Buffer
		err := NewStreamConverter(&b, nil, "m").Run(strings.NewReader(input))
		if err == nil || strings.Contains(b.String(), "message_stop") || !strings.Contains(b.String(), "event: error") || strings.Contains(b.String(), "secret upstream diagnostic") {
			t.Fatalf("err=%v stream=%s", err, b.String())
		}
	}
}
