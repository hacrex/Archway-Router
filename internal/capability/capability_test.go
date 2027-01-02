package capability

import (
	"github.com/example/archway/internal/adapter"
	"github.com/example/archway/internal/config"
	"reflect"
	"testing"
)

func TestInspectProtocolFeatures(t *testing.T) {
	tests := []struct {
		kind     adapter.Kind
		body     string
		features []string
		max      int64
	}{
		{adapter.KindOpenAI, `{"messages":[{"role":"user","content":[{"type":"text","text":"image_url tool_call"},{"type":"image_url","image_url":{"url":"https://example.test/x"}}]}],"stream":true,"tools":[{"type":"function"}],"max_completion_tokens":32}`, []string{"chat", "streaming", "tools", "vision"}, 32},
		{adapter.KindResponses, `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"x"}]},{"type":"function_call_output","output":"ok"}],"text":{"format":{"type":"json_schema"}},"max_output_tokens":20}`, []string{"responses", "structured_output", "tools", "vision"}, 20},
		{adapter.KindAnthropic, `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"a"},{"type":"tool_use","input":{"type":"image"}}]}],"output_config":{"effort":"low"}}`, []string{"messages", "reasoning", "tools"}, 0},
		{adapter.KindEmbeddings, `{"input":["tools","image_url"]}`, []string{"embeddings"}, 0},
		{adapter.KindOpenAI, `{"messages":[{"role":"user","content":"image_url tools"}],"response_format":{"type":"text"},"tools":[],"reasoning_effort":"off"}`, []string{"chat"}, 0},
	}
	for _, tt := range tests {
		req, err := Inspect(tt.kind, []byte(tt.body))
		if err != nil || !reflect.DeepEqual(req.Features, tt.features) || req.OutputTokens != tt.max {
			t.Fatalf("%v: %+v, %v", tt.kind, req, err)
		}
	}
}
func TestUnknownAndAdapterIntersection(t *testing.T) {
	p := For(adapter.KindOpenAI, config.ModelCapabilities{Features: map[string]string{"chat": config.Supported, "tools": config.Unsupported}, MaxOutputTokens: 10})
	if err := p.Check(Requirements{Features: []string{"chat", "vision"}}, false); err != nil {
		t.Fatal(err)
	}
	if p.Check(Requirements{Features: []string{"chat", "vision"}}, true) == nil {
		t.Fatal("unknown admitted in strict mode")
	}
	if p.Check(Requirements{Features: []string{"tools"}}, false) == nil {
		t.Fatal("unsupported admitted")
	}
	if p.Check(Requirements{Features: []string{"chat"}, OutputTokens: 11}, false) == nil {
		t.Fatal("output limit ignored")
	}
	g := For(adapter.KindGemini, config.ModelCapabilities{Features: map[string]string{"streaming": config.Supported}})
	if g.Effective["streaming"] != config.Unsupported || g.Check(Requirements{Features: []string{"streaming"}}, false) == nil {
		t.Fatal("configuration overrode adapter limitation")
	}
}
