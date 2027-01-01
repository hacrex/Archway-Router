package auth

import (
	"os"
	"testing"
)

func TestAuthenticateFailsClosedOnCorruptKeyFile(t *testing.T) {
	k, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := k.Create("test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := k.Authenticate(token); !ok {
		t.Fatal("valid token rejected")
	}
	if err := os.WriteFile(k.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := k.Authenticate(token); ok {
		t.Fatal("stale credentials accepted after key-file failure")
	}
}
