package config

import "testing"

func TestModelCapabilitiesValidation(t *testing.T) {
	c := Config{Providers: []Provider{{Name: "p", Type: "openai", BaseURL: "http://127.0.0.1:1234/v1"}}}
	for _, m := range []ModelCapabilities{{Features: map[string]string{"vision": "maybe"}}, {Features: map[string]string{"imaginary": Supported}}, {MaxOutputTokens: -1}} {
		c.ModelCapabilities = map[string]ModelCapabilities{"p/m": m}
		if c.Validate() == nil {
			t.Fatal("accepted invalid model capability")
		}
	}
	c.ModelCapabilities = map[string]ModelCapabilities{"missing/m": {}}
	if c.Validate() == nil {
		t.Fatal("accepted nonexistent provider")
	}
	c.ModelCapabilities = map[string]ModelCapabilities{"p/m": {Features: map[string]string{"vision": Unknown, "chat": Supported}, MaxOutputTokens: 100}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Providers[0].Execution = "automatic"
	if c.Validate() == nil {
		t.Fatal("accepted invalid execution")
	}
}
