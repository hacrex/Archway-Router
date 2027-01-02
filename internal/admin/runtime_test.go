package admin

import (
	"fmt"
	"github.com/example/archway/internal/localruntime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeAuthorization(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected upstream call") }))
	defer up.Close()
	c, _ := localruntime.New(up.URL)
	svc := localruntime.NewService(c, false)
	defer svc.Close()
	h := (&Server{Token: tok, Runtime: svc}).Handler()
	for _, tc := range []struct {
		path, method, token, body string
		want                      int
	}{
		{"/admin/api/runtime/operation", "GET", "", "", 401},
		{"/admin/api/runtime/operation", "GET", tok, "", 200},
		{"/admin/api/runtime/start", "POST", tok, `{"action":"pull","model":"qwen:7b","confirm":true}`, 403},
		{"/admin/api/runtime/start", "POST", tok, `{"action":"delete","model":"qwen:7b"}`, 400},
		{"/admin/api/runtime/start", "POST", tok, `{"action":"load","model":"qwen","endpoint":"http://example.com"}`, 400},
		{"/admin/api/runtime/cancel", "POST", tok, `{"id":99}`, 400},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s: %d want %d: %s", tc.method, tc.path, w.Code, tc.want, w.Body)
		}
	}
	disabled := (&Server{Token: tok}).Handler()
	r := httptest.NewRequest("GET", "/admin/api/runtime/status", nil)
	r.Header.Set("Authorization", fmt.Sprintf("Bearer %s", tok))
	w := httptest.NewRecorder()
	disabled.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
