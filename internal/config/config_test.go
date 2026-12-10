package config

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsAreSafe(t *testing.T) {
	c, err := Load(write(t, `{"providers":[{"name":"p","base_url":"http://x"}],"combos":[{"name":"c","targets":[{"provider":"p","model":"m"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsLoopback() || c.Listen != "127.0.0.1:8787" {
		t.Fatalf("default listen must be loopback, got %s", c.Listen)
	}
	if c.Combos[0].Strategy != "priority" {
		t.Fatal("default strategy should be priority")
	}
}

func TestValidationErrors(t *testing.T) {
	bad := map[string]string{
		"unknown field":    `{"nope":1}`,
		"bad strategy":     `{"providers":[{"name":"p","base_url":"http://x"}],"combos":[{"name":"c","strategy":"random","targets":[{"provider":"p","model":"m"}]}]}`,
		"unknown provider": `{"providers":[{"name":"p","base_url":"http://x"}],"combos":[{"name":"c","targets":[{"provider":"q","model":"m"}]}]}`,
		"slash in combo":   `{"providers":[{"name":"p","base_url":"http://x"}],"combos":[{"name":"a/b","targets":[{"provider":"p","model":"m"}]}]}`,
		"bad url":          `{"providers":[{"name":"p","base_url":"ftp://x"}]}`,
	}
	for name, js := range bad {
		if _, err := Load(write(t, js)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestKeysFromEnv(t *testing.T) {
	t.Setenv("K1", "a")
	t.Setenv("K3", "c")
	p := Provider{KeyEnvs: []string{"K1", "K2", "K3"}}
	if k := p.Keys(); len(k) != 2 || k[0] != "a" || k[1] != "c" {
		t.Fatalf("keys = %v", k)
	}
	if k := (Provider{}).Keys(); len(k) != 1 || k[0] != "" {
		t.Fatalf("keyless provider keys = %v", k)
	}
}
