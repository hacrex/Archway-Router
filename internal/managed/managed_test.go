package managed

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/router"
)

func key(t *testing.T) []byte {
	k, err := ParseMasterKey(NewMasterKey())
	if err != nil || len(k) != 32 {
		t.Fatal(err)
	}
	return k
}

func base() *config.Config {
	c := &config.Config{
		Providers: []config.Provider{{Name: "filep", Type: "openai", BaseURL: "http://127.0.0.1:1"}},
		Combos:    []config.Combo{{Name: "filec", Strategy: "priority", Targets: []config.Target{{Provider: "filep", Model: "m"}}}},
	}
	c.ApplyDefaults()
	return c
}

func TestVaultRoundTripAADAndTamper(t *testing.T) {
	k := key(t)
	blob, err := Encrypt(k, "sk-secret", "groq")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blob, "sk-secret") {
		t.Fatal("plaintext in blob")
	}
	if pt, err := Decrypt(k, blob, "groq"); err != nil || pt != "sk-secret" {
		t.Fatalf("%q %v", pt, err)
	}
	if _, err := Decrypt(k, blob, "other"); err == nil {
		t.Fatal("blob must not decrypt under another provider name (AAD)")
	}
	if _, err := Decrypt(key(t), blob, "groq"); err == nil {
		t.Fatal("wrong master key must fail")
	}
	b2, _ := Encrypt(k, "sk-secret", "groq")
	if b2 == blob {
		t.Fatal("nonce must be random")
	}
	if _, err := ParseMasterKey("not-base64!"); err == nil {
		t.Fatal("bad master key accepted")
	}
	if k, err := ParseMasterKey(""); k != nil || err != nil {
		t.Fatal("empty key means disabled")
	}
}

func TestProviderAndComboLifecycleWithLiveReload(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir, base(), key(t))
	if err != nil {
		t.Fatal(err)
	}
	rt := router.New(m.Effective(), router.Options{})
	m.Attach(rt)

	if err := m.UpsertProvider(ProviderInput{Name: "groq", BaseURL: "https://api.groq.com/openai/v1", Keys: []string{"gsk_abcdefgh1234", "gsk_second5678"}, DailyRequests: 50}); err != nil {
		t.Fatal(err)
	}
	ps := rt.Providers()
	var groq *router.ProviderStatus
	for i := range ps {
		if ps[i].Name == "groq" {
			groq = &ps[i]
		}
	}
	if groq == nil || groq.Keys != 2 || groq.DailyRequests != 50 {
		t.Fatalf("router not reloaded: %+v", ps)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "managed.json"))
	if strings.Contains(string(raw), "gsk_abcdefgh1234") || strings.Contains(string(raw), "gsk_second5678") {
		t.Fatal("plaintext key on disk")
	}
	// os.Chmod on Windows only toggles the read-only attribute, so a 0600 write
	// is reported back as 0666. The mode is only meaningful on Unix.
	if st, _ := os.Stat(filepath.Join(dir, "managed.json")); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("managed.json perms %v", st.Mode().Perm())
	}
	v := m.View()
	for _, p := range v.Providers {
		if p.Name == "groq" && (len(p.KeyHints) != 2 || p.KeyHints[0] != "...1234") {
			t.Fatalf("hints: %v", p.KeyHints)
		}
	}

	// A different origin must not implicitly inherit provider credentials.
	if err := m.UpsertProvider(ProviderInput{Name: "groq", BaseURL: "https://other.example/v1"}); err == nil {
		t.Fatal("origin change silently retained credentials")
	}
	// Update without keys keeps the stored ones.
	if err := m.UpsertProvider(ProviderInput{Name: "groq", BaseURL: "https://api.groq.com/openai/v1", DailyRequests: 80}); err != nil {
		t.Fatal(err)
	}
	for _, p := range rt.Providers() {
		if p.Name == "groq" && (p.Keys != 2 || p.DailyRequests != 80) {
			t.Fatalf("update should keep keys: %+v", p)
		}
	}

	// Combo using the new provider; router resolves it immediately.
	if err := m.UpsertCombo(config.Combo{Name: "free", Strategy: "last-good", Targets: []config.Target{{Provider: "groq", Model: "llama"}, {Provider: "filep", Model: "m"}}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.Resolve("free"); !ok {
		t.Fatal("new combo not live")
	}
	// Cannot delete a provider in use.
	if err := m.DeleteProvider("groq"); err == nil || !strings.Contains(err.Error(), "free") {
		t.Fatalf("delete in-use provider should fail, got %v", err)
	}
	if err := m.DeleteCombo("free"); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteProvider("groq"); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Dispatch(context.Background(), "groq/x", []byte(`{}`)); err == nil {
		t.Fatal("deleted provider should be gone")
	}

	// Reopen from disk with the same key works; state persisted.
	if err := m.UpsertProvider(ProviderInput{Name: "p2", BaseURL: "http://x.test/v1", Keys: []string{"abcd-key-9999"}}); err != nil {
		t.Fatal(err)
	}
	m2, err := Open(dir, base(), m.master)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range m2.Effective().Providers {
		if p.Name == "p2" && len(p.Keys()) == 1 && p.Keys()[0] == "abcd-key-9999" {
			found = true
		}
	}
	if !found {
		t.Fatal("key did not survive restart")
	}
	// Wrong master key refuses to open rather than silently dropping keys.
	if _, err := Open(dir, base(), key(t)); err == nil {
		t.Fatal("wrong master key must fail to open")
	}
	if _, err := Open(dir, base(), nil); err == nil {
		t.Fatal("stored keys without a master key must fail to open")
	}
}

func TestGuardrails(t *testing.T) {
	m, _ := Open(t.TempDir(), base(), nil) // no master key
	if m.KeyStorage() {
		t.Fatal("no master key, no key storage")
	}
	cases := map[string]error{
		"keys without master":  m.UpsertProvider(ProviderInput{Name: "a", BaseURL: "http://x/v1", Keys: []string{"k"}}),
		"bad name":             m.UpsertProvider(ProviderInput{Name: "Bad Name", BaseURL: "http://x/v1"}),
		"bad url":              m.UpsertProvider(ProviderInput{Name: "a", BaseURL: "ftp://x"}),
		"file provider edit":   m.UpsertProvider(ProviderInput{Name: "filep", BaseURL: "http://x/v1"}),
		"file provider delete": m.DeleteProvider("filep"),
		"file combo edit":      m.UpsertCombo(config.Combo{Name: "filec", Targets: []config.Target{{Provider: "filep", Model: "m"}}}),
		"file combo delete":    m.DeleteCombo("filec"),
		"unknown provider":     m.UpsertCombo(config.Combo{Name: "x", Targets: []config.Target{{Provider: "nope", Model: "m"}}}),
		"empty combo":          m.UpsertCombo(config.Combo{Name: "x"}),
		"negative limit":       m.UpsertProvider(ProviderInput{Name: "a", BaseURL: "http://x/v1", RPM: -1}),
		"delete missing":       m.DeleteCombo("ghost"),
		"key with whitespace": func() error {
			mm, _ := Open(t.TempDir(), base(), key(t))
			return mm.UpsertProvider(ProviderInput{Name: "a", BaseURL: "http://x/v1", Keys: []string{"a b"}})
		}(),
	}
	for name, err := range cases {
		if err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// Keyless provider (Ollama style) is fine without a master key.
	if err := m.UpsertProvider(ProviderInput{Name: "ollama", BaseURL: "http://127.0.0.1:11434/v1"}); err != nil {
		t.Fatal(err)
	}
}
