package auth

import (
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkKeys(t *testing.T) (*Keys, string) {
	t.Helper()
	dir := t.TempDir()
	k, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return k, dir
}

func TestCreateStoresHashNotPlaintext(t *testing.T) {
	k, dir := mkKeys(t)
	token, key, err := k.Create("hermes", []string{"smart", "fast"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "lr-") {
		t.Fatalf("token prefix = %q", token)
	}
	if key.ID == "" || key.Name != "hermes" {
		t.Fatalf("key = %+v", key)
	}
	if key.Hash == "" || key.Hash == token {
		t.Fatalf("hash must be stored, not plaintext: %q", key.Hash)
	}
	if len(key.AllowedCombos) != 2 {
		t.Fatalf("combos = %v", key.AllowedCombos)
	}
	// the plaintext must not appear anywhere on disk
	raw, _ := os.ReadFile(filepath.Join(dir, "client_keys.json"))
	if strings.Contains(string(raw), token) {
		t.Fatal("plaintext token written to disk")
	}
}

func TestCreateDuplicateNamesAllowed(t *testing.T) {
	k, _ := mkKeys(t)
	if _, _, err := k.Create("hermes", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.Create("hermes", nil); err != nil {
		t.Fatalf("duplicate name should be allowed: %v", err)
	}
}

func TestListAndAuthenticate(t *testing.T) {
	k, _ := mkKeys(t)
	token, key, err := k.Create("hermes", []string{"smart"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := k.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != key.ID || list[0].Revoked {
		t.Fatalf("list = %+v", list)
	}
	got, ok := k.Authenticate(token)
	if !ok || got.ID != key.ID {
		t.Fatal("correct token should authenticate")
	}
	if _, ok := k.Authenticate("lr-" + hex.EncodeToString([]byte("wrong"))); ok {
		t.Fatal("wrong token must not authenticate")
	}
	if _, ok := k.Authenticate(""); ok {
		t.Fatal("empty token must not authenticate")
	}
	if got, _ := k.Authenticate(token); !got.Allows("smart") || got.Allows("fast") {
		t.Fatalf("combo allow-list = %v", got.AllowedCombos)
	}
}

func TestRevoke(t *testing.T) {
	k, _ := mkKeys(t)
	token, key, err := k.Create("hermes", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Revoke(key.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := k.Authenticate(token); ok {
		t.Fatal("revoked key must not authenticate")
	}
	if err := k.Revoke("no-such-id"); err == nil {
		t.Fatal("revoking unknown id should fail")
	}
}

func TestReloadPicksUpFileChanges(t *testing.T) {
	dir := t.TempDir()
	k, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := k.Create("hermes", nil)
	if err != nil {
		t.Fatal(err)
	}
	// rewrite the file from the outside to simulate another process (the CLI)
	raw := `[{"id":"other","name":"other","hash":"deadbeef","created":"2026-01-01T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(dir, "client_keys.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := k.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "other" {
		t.Fatalf("reload did not pick up file change: %+v", list)
	}
	if _, ok := k.Authenticate(token); ok {
		t.Fatal("old key must not authenticate after reload replaced the file")
	}
}

func TestTokenFromRequest(t *testing.T) {
	req, _ := http.NewRequest("POST", "/x", nil)
	req.Header.Set("Authorization", "Bearer lr-abcdef")
	if got := TokenFromRequest(req); got != "lr-abcdef" {
		t.Fatalf("bearer = %q", got)
	}
	req2, _ := http.NewRequest("POST", "/x", nil)
	req2.Header.Set("x-api-key", "lr-ghijkl")
	if got := TokenFromRequest(req2); got != "lr-ghijkl" {
		t.Fatalf("x-api-key = %q", got)
	}
	req3, _ := http.NewRequest("POST", "/x", nil)
	if got := TokenFromRequest(req3); got != "" {
		t.Fatalf("no auth = %q", got)
	}
	// Bearer takes precedence over x-api-key
	req4, _ := http.NewRequest("POST", "/x", nil)
	req4.Header.Set("Authorization", "Bearer lr-first")
	req4.Header.Set("x-api-key", "lr-second")
	if got := TokenFromRequest(req4); got != "lr-first" {
		t.Fatalf("precedence = %q", got)
	}
}

func TestRandHex(t *testing.T) {
	// randHex panics only on OS RNG failure; just check it returns distinct values
	a, b := randHex(16), randHex(16)
	if a == b || len(a) != 32 {
		t.Fatalf("randHex = %q %q", a, b)
	}
	if _, err := hex.DecodeString(a); err != nil {
		t.Fatal("randHex must be hex")
	}
}
