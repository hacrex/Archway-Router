package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeCLI(t *testing.T) {
	var out, stderr bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/version" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"version":"test"}`)
	}))
	defer srv.Close()
	ctx := context.Background()
	for _, args := range [][]string{{"pull", "-model", "test"}, {"delete", "-model", "test"}, {"load"}, {"list", "-model", "test"}, {"status", "trailing"}, {"status", "-timeout", "0s"}, {"unknown"}} {
		if err := runRuntime(ctx, args, &out, &stderr); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := runRuntime(ctx, []string{"status", "-endpoint", srv.URL}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"offline_verified":false`) {
		t.Fatal(out.String())
	}
}
