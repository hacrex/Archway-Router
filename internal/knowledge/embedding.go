// Embeddings are explicitly selected by the operator; no automatic provider
// fallback or background transmission of document contents.
package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/localruntime"
)

const MaxEmbeddingDimensions = 4096
const EmbeddingBatch = 8
const maxEmbeddingResponse = 8 << 20

type EmbeddingIdentity struct {
	Provider  string `json:"provider"`
	Endpoint  string `json:"endpoint"`
	Model     string `json:"model"`
	Execution string `json:"execution"`
}
type Embedder interface {
	Identity() EmbeddingIdentity
	Embed(context.Context, []string) ([][]float32, error)
}
type HTTPEmbedder struct {
	identity EmbeddingIdentity
	client   *http.Client
	token    string
	ollama   *localruntime.Client
}

func NewEmbedder(provider, endpoint, model, execution, token string, allowCloud bool) (*HTTPEmbedder, error) {
	if provider != "ollama" && provider != "openai" {
		return nil, errors.New("embedding provider must be ollama or openai")
	}
	if execution != "local" && execution != "cloud" {
		return nil, errors.New("embedding execution must be local or cloud")
	}
	if execution == "cloud" && !allowCloud {
		return nil, errors.New("cloud embeddings require explicit -allow-cloud (document/query text leaves this machine)")
	}
	if execution == "local" && allowCloud {
		return nil, errors.New("-allow-cloud is only valid for cloud execution")
	}
	if provider == "ollama" && execution != "local" {
		return nil, errors.New("native Ollama embedding adapter is loopback only")
	}
	if model == "" || len(model) > 200 || strings.TrimSpace(model) != model || !validText(model) || strings.ContainsAny(model, "\r\n\t ") {
		return nil, errors.New("explicit embedding model required")
	}
	if execution == "local" && strings.Contains(strings.ToLower(model), "cloud") {
		return nil, errors.New("cloud model aliases not supported with local execution")
	}
	if len(token) > 4096 || strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("invalid embedding token")
	}
	if endpoint == "" && provider == "ollama" {
		endpoint = "http://127.0.0.1:11434"
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.RawPath != "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Host == "" || (u.Path != "" && u.Path != "/" && !(provider == "openai" && (u.Path == "/v1" || u.Path == "/v1/"))) {
		return nil, errors.New("embedding endpoint must be an explicit origin (optional /v1 for OpenAI-compatible)")
	}
	origin := u.Scheme + "://" + strings.ToLower(u.Host)
	client, err := egress.Client(execution, origin)
	if err != nil {
		return nil, err
	}
	client.Timeout = 45 * time.Second
	var ollama *localruntime.Client
	if provider == "ollama" {
		if token != "" {
			return nil, errors.New("native loopback Ollama does not accept an embedding token")
		}
		ollama, err = localruntime.New(origin)
		if err != nil {
			return nil, err
		}
	}
	return &HTTPEmbedder{ollama: ollama, identity: EmbeddingIdentity{provider, origin, model, execution}, client: client, token: token}, nil
}
func (e *HTTPEmbedder) Identity() EmbeddingIdentity { return e.identity }
func (e *HTTPEmbedder) Embed(ctx context.Context, input []string) ([][]float32, error) {
	if len(input) == 0 || len(input) > EmbeddingBatch {
		return nil, errors.New("invalid embedding batch length")
	}
	for _, s := range input {
		if len(s) > 8192 || !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
			return nil, errors.New("invalid embedding input")
		}
	}
	if e.ollama != nil {
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := e.ollama.CheckInstalledLocal(check, e.identity.Model)
		cancel()
		if err != nil {
			return nil, errors.New("Ollama embedding model not confirmed installed and non-remote")
		}
	}
	payload := map[string]any{"model": e.identity.Model, "input": input}
	path := "/v1/embeddings"
	if e.identity.Provider == "ollama" {
		path = "/api/embed"
		payload["truncate"] = false
	} else {
		payload["encoding_format"] = "float"
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.identity.Endpoint+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.token != "" {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	res, err := e.client.Do(req)
	if err != nil {
		return nil, errors.New("embedding connection failed or cancelled")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embedding provider returned HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxEmbeddingResponse+1))
	if err != nil || len(data) > maxEmbeddingResponse {
		return nil, errors.New("embedding response exceeds limit or could not be read")
	}
	var vectors [][]float32
	if e.identity.Provider == "ollama" {
		var reply struct {
			Embeddings [][]float32 `json:"embeddings"`
		}
		if json.Unmarshal(data, &reply) != nil {
			return nil, errors.New("invalid Ollama embedding response")
		}
		vectors = reply.Embeddings
	} else {
		var reply struct {
			Data []struct {
				Index     *int      `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &reply) != nil || len(reply.Data) != len(input) {
			return nil, errors.New("invalid compatible embedding response")
		}
		vectors = make([][]float32, len(input))
		for _, v := range reply.Data {
			if v.Index == nil || *v.Index < 0 || *v.Index >= len(vectors) || vectors[*v.Index] != nil || len(v.Embedding) == 0 {
				return nil, errors.New("invalid or duplicate embedding index")
			}
			vectors[*v.Index] = v.Embedding
		}
	}
	if len(vectors) != len(input) {
		return nil, errors.New("embedding response count mismatch")
	}
	return normalize(vectors)
}
func normalize(vectors [][]float32) ([][]float32, error) {
	if len(vectors) == 0 {
		return nil, errors.New("empty embeddings")
	}
	dim := len(vectors[0])
	if dim == 0 || dim > MaxEmbeddingDimensions {
		return nil, errors.New("embedding dimensions out of range")
	}
	out := make([][]float32, len(vectors))
	for i, v := range vectors {
		if len(v) != dim {
			return nil, errors.New("embedding dimensions differ")
		}
		var sum float64
		for _, x := range v {
			f := float64(x)
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, errors.New("nonfinite embedding")
			}
			sum += f * f
		}
		if sum <= 0 || math.IsInf(sum, 0) {
			return nil, errors.New("zero or invalid embedding norm")
		}
		norm := math.Sqrt(sum)
		out[i] = make([]float32, dim)
		for j, x := range v {
			out[i][j] = float32(float64(x) / norm)
		}
	}
	return out, nil
}
