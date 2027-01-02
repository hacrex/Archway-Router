package intelligence

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func samplePNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestSanitizeMedia(t *testing.T) {
	raw := samplePNG(t)
	m, err := SanitizeImage(append(append([]byte{}, raw...), []byte("hidden trailing data")...))
	if err != nil || m.info.Width != 2 || m.info.Height != 3 || m.info.MIME != "image/png" || bytes.Contains(m.data, []byte("hidden trailing data")) {
		t.Fatalf("%+v %v", m.info, err)
	}
	again, err := SanitizeImage(raw)
	if err != nil || again.info.SHA256 != m.info.SHA256 {
		t.Fatal("not deterministic")
	}
	var jpg bytes.Buffer
	if err = jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if j, e := SanitizeImage(jpg.Bytes()); e != nil || j.info.MIME != "image/jpeg" {
		t.Fatal(e)
	}
	var oversized bytes.Buffer
	_ = png.Encode(&oversized, image.NewRGBA(image.Rect(0, 0, 2049, 1)))
	for _, bad := range [][]byte{nil, []byte("https://example.test/image.png"), []byte("<svg/>"), raw[:20], make([]byte, MaxImageBytes+1), oversized.Bytes()} {
		if _, e := SanitizeImage(bad); e == nil {
			t.Fatal("accepted invalid image")
		}
	}
	path := filepath.Join(t.TempDir(), "image.png")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadImage(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path, path+".link"); err == nil {
		if _, err = LoadImage(path + ".link"); err == nil {
			t.Fatal("symlink accepted")
		}
	}
}
func TestProductivityPolicyAndApproval(t *testing.T) {
	media, err := SanitizeImage(samplePNG(t))
	if err != nil {
		t.Fatal(err)
	}
	var posts atomic.Int32
	var drift atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			name := r.URL.Query().Get("model")
			p := route(name, "local_only", "local", "chat", "vision")
			if name == "cloud" {
				p = route(name, "hybrid", "cloud", "chat", "vision")
			}
			if name == "unknown" || drift.Load() {
				p = route(name, "local_only", "local", "chat")
			}
			json.NewEncoder(w).Encode(p)
			return
		}
		posts.Add(1)
		if r.Header.Get("X-Archway-Require-Protected") != "1" {
			t.Error("missing protection")
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "private prompt") || !strings.Contains(string(body), "data:image/png;base64,") {
			t.Error("missing inline input")
		}
		if strings.Contains(string(body), `"model":"local"`) && r.Header.Get("X-Archway-Require-Local") != "1" {
			t.Error("missing local guard")
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer s.Close()
	c, _ := New(s.URL, "key")
	ctx := context.Background()
	approve := func(_ context.Context, r ProductivityReview) (bool, error) {
		if r.Image == nil || r.Image.SHA256 != media.info.SHA256 || r.Prompt != "private prompt" || r.System == "" {
			t.Error("review is incomplete")
		}
		return true, nil
	}
	o := opts("vision", "local")
	for _, id := range []string{"summarize", "invalid"} {
		if _, e := c.Productivity(ctx, o, id, "private prompt", media, false, approve); e == nil {
			t.Fatal("invalid template accepted")
		}
	}
	if _, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, false, func(context.Context, ProductivityReview) (bool, error) { return false, nil }); e == nil || posts.Load() != 0 {
		t.Fatal("denial bypass")
	}
	if _, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, false, func(context.Context, ProductivityReview) (bool, error) { drift.Store(true); return true, nil }); e == nil || posts.Load() != 0 {
		t.Fatal("route drift bypass")
	}
	drift.Store(false)
	if res, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, false, approve); e != nil || res.Chat == nil || posts.Load() != 1 {
		t.Fatalf("%+v %v", res, e)
	}
	o.Candidates = []string{"unknown"}
	if _, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, false, approve); e == nil || posts.Load() != 1 {
		t.Fatal("unknown vision bypass")
	}
	o.Candidates = []string{"cloud"}
	o.AllowCloud = true
	if _, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, false, approve); e == nil || posts.Load() != 1 {
		t.Fatal("cloud image consent bypass")
	}
	if _, e := c.Productivity(ctx, o, "image-analysis", "private prompt", media, true, approve); e != nil || posts.Load() != 2 {
		t.Fatal("authorized cloud failed", e)
	}
}

func TestTextProductivity(t *testing.T) {
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			json.NewEncoder(w).Encode(route("text", "local_only", "local", "chat"))
			return
		}
		posts.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "Extract decisions") || !strings.Contains(string(raw), "meeting notes") || strings.Contains(string(raw), "image_url") {
			t.Error("incorrect text template payload")
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"actions"}}]}`)
	}))
	defer s.Close()
	c, _ := New(s.URL, "key")
	approve := func(_ context.Context, r ProductivityReview) (bool, error) {
		if r.Image != nil || r.Template.ID != "action-items" || r.Prompt != "meeting notes" {
			t.Error("wrong review")
		}
		return true, nil
	}
	o := opts("chat", "text")
	if _, err := c.Productivity(context.Background(), o, "action-items", "meeting notes", Media{}, true, approve); err == nil || posts.Load() != 0 {
		t.Fatal("irrelevant consent accepted")
	}
	res, err := c.Productivity(context.Background(), o, "action-items", "meeting notes", Media{}, false, approve)
	if err != nil || res.Chat == nil || res.Chat.Answer != "actions" || posts.Load() != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}
