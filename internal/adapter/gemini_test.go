package adapter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeminiAdapterConvertsOpenAIToGenerateContent(t *testing.T) {
	var gotPath, gotBody, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"Hello from Gemini"}]}}]}`)
	}))
	defer srv.Close()

	a := NewGemini()
	resp, err := a.Do(context.Background(), Request{
		BaseURL: srv.URL,
		Key:     "k1",
		Body:    []byte(`{"model":"gemini-pro","messages":[{"role":"user","content":"hi"}]}`),
		Kind:    KindGemini,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d body %s", resp.StatusCode, out)
	}
	if !strings.Contains(gotPath, "/v1beta/models/gemini-pro:generateContent") {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer k1" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"contents"`) || !strings.Contains(gotBody, `"text":"hi"`) {
		t.Fatalf("body = %s", gotBody)
	}
	var oai struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &oai); err != nil {
		t.Fatalf("not openai-shaped: %s", out)
	}
	if len(oai.Choices) != 1 || oai.Choices[0].Message.Content != "Hello from Gemini" {
		t.Fatalf("converted response = %s", out)
	}
}

func TestGeminiAdapterPassesProviderErrorsThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"bad model"}}`)
	}))
	defer srv.Close()
	a := NewGemini()
	resp, err := a.Do(context.Background(), Request{
		BaseURL: srv.URL,
		Body:    []byte(`{"model":"gemini-pro","messages":[{"role":"user","content":"hi"}]}`),
		Kind:    KindGemini,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("expected provider error passed through, got %d", resp.StatusCode)
	}
}

func TestNewAdapterMapsGemini(t *testing.T) {
	if _, ok := NewAdapter(KindGemini).(*Gemini); !ok {
		t.Fatal("NewAdapter(KindGemini) did not return a Gemini adapter")
	}
}
