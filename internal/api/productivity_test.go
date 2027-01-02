package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/intelligence"
	"github.com/example/archway/internal/workspace"
)

func TestProductivityRealGateway(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "private prompt") || !strings.Contains(string(raw), "data:image/png;base64,") {
			t.Error("missing multimodal request")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"fixture"}}]}`)
	}))
	defer up.Close()
	e := setupWithConfig(t, &config.Config{
		Providers:         []config.Provider{{Name: "p", Type: "openai", Execution: "local", BaseURL: up.URL}},
		Combos:            []config.Combo{{Name: "vision", Strategy: "priority", Targets: []config.Target{{Provider: "p", Model: "m"}}}},
		ModelCapabilities: map[string]config.ModelCapabilities{"p/m": {Features: map[string]string{"chat": config.Supported, "vision": config.Supported}, ContextWindow: 16384}},
	})
	key, _, err := e.keys.CreateScoped("vision", []string{"vision"}, nil, "local_only")
	if err != nil {
		t.Fatal(err)
	}
	c, err := intelligence.New(e.srv.URL, key)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	m, err := intelligence.SanitizeImage(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	o := intelligence.Options{Candidates: []string{"vision"}, ContextBytes: 8192, AnswerTokens: 256}
	res, err := c.Productivity(context.Background(), o, "image-analysis", "private prompt", m, false, func(context.Context, intelligence.ProductivityReview) (bool, error) { return true, nil })
	if err != nil || res.Chat == nil || hits.Load() != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	// The workspace bridge uses the same actual gateway; preview must not generate.
	h, err := workspace.New(e.srv.URL, "127.0.0.1:9876")
	if err != nil {
		t.Fatal(err)
	}
	testWorkspaceProductivity(t, h, key, b.Bytes(), &hits)
}

func testWorkspaceProductivity(t *testing.T, h http.Handler, key string, media []byte, hits *atomic.Int32) {
	body := map[string]any{"model": "vision", "template": "image-analysis", "prompt": "private prompt", "image": media}
	call := func(origin, token string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "http://127.0.0.1:9876/api/productivity", bytes.NewReader(raw))
		r.Header.Set("X-Archway-Workspace", "1")
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call("https://other.test", key); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := call("", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := call("", key)
	var preview struct {
		ID string `json:"review_id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || preview.ID == "" || hits.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), hits.Load())
	}
	body["review_id"] = preview.ID
	body["prompt"] = "changed"
	if w = call("", key); w.Code != 409 || hits.Load() != 1 {
		t.Fatal("changed review sent", w.Code)
	}
	body["prompt"] = "private prompt"
	if w = call("", key); w.Code != 200 || hits.Load() != 2 {
		t.Fatal(w.Code, w.Body.String(), hits.Load())
	}
	body["image"] = []byte("https://example.test/image")
	if w = call("", key); w.Code != 400 || hits.Load() != 2 {
		t.Fatal("invalid media accepted", w.Code)
	}
}
