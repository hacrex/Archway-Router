package config

import (
	"fmt"
	"testing"
)

func TestStrictProviderURLValidation(t *testing.T) {
	for _, url := range []string{"http://", "http://user:secret@example.com", "https://example.com/v1?x=1", "https://example.com/v1#fragment"} {
		t.Run(url, func(t *testing.T) {
			if _, err := Load(write(t, fmt.Sprintf(`{"providers":[{"name":"p","base_url":%q}]}`, url))); err == nil {
				t.Fatal("invalid URL accepted")
			}
		})
	}
	for _, url := range []string{"http://127.0.0.1:11434/v1", "http://[::1]:11434/v1", "https://example.com/v1"} {
		if _, err := Load(write(t, fmt.Sprintf(`{"providers":[{"name":"p","base_url":%q}]}`, url))); err != nil {
			t.Fatal(err)
		}
	}
}
