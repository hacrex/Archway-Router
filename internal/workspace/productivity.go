package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/example/archway/internal/intelligence"
)

func (b *bridge) productivityAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/productivity/templates" {
		if r.Method != "GET" {
			fail(w, 405, "method not allowed")
			return
		}
		json.NewEncoder(w).Encode(intelligence.Templates())
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "method not allowed")
		return
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		fail(w, 401, "gateway client key required")
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		fail(w, 415, "JSON required")
		return
	}
	var req struct {
		Model      string `json:"model"`
		Template   string `json:"template"`
		Prompt     string `json:"prompt"`
		Image      []byte `json:"image,omitempty"`
		Cloud      bool   `json:"allow_cloud_generation"`
		CloudImage bool   `json:"allow_cloud_image"`
		ReviewID   string `json:"review_id,omitempty"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid productivity request")
		return
	}
	if r.Header.Get("X-Archway-Require-Local") == "1" && (req.Cloud || req.CloudImage) {
		fail(w, 400, "local-only policy conflicts with cloud consent")
		return
	}
	var media intelligence.Media
	var err error
	if len(req.Image) > 0 {
		media, err = intelligence.SanitizeImage(req.Image)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	c, err := intelligence.New(b.gateway.String(), strings.TrimPrefix(auth, "Bearer "))
	if err != nil {
		fail(w, 401, "gateway client key required")
		return
	}
	var review intelligence.ProductivityReview
	var digest string
	result, err := c.Productivity(r.Context(), intelligence.Options{Candidates: []string{req.Model}, AllowCloud: req.Cloud, ContextBytes: 8192, AnswerTokens: 512}, req.Template, req.Prompt, media, req.CloudImage, func(_ context.Context, v intelligence.ProductivityReview) (bool, error) {
		review = v
		raw, _ := json.Marshal(v)
		digest = fmt.Sprintf("%x", sha256.Sum256(raw))
		return req.ReviewID != "" && req.ReviewID == digest, nil
	})
	if req.ReviewID == "" && digest != "" {
		// The callback denied the request; preview has made only metadata calls.
		json.NewEncoder(w).Encode(map[string]any{"review": review, "review_id": digest})
		return
	}
	if err != nil {
		if digest != "" && digest != req.ReviewID {
			fail(w, 409, "review changed; preview again")
			return
		}
		fail(w, 422, err.Error())
		return
	}
	json.NewEncoder(w).Encode(result)
}
