// Package discover finds local model servers (Ollama, LM Studio, llama.cpp)
// that expose an OpenAI-style /v1/models endpoint on their default ports.
package discover

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type Probe struct{ Name, BaseURL string }

var Defaults = []Probe{
	{"ollama", "http://127.0.0.1:11434/v1"},
	{"lmstudio", "http://127.0.0.1:1234/v1"},
	{"llamacpp", "http://127.0.0.1:8080/v1"},
}

type Found struct {
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"`
	Models  []string `json:"models"`
}

// Detect probes every candidate in parallel with a short timeout. Anything that
// does not answer with an OpenAI-style model list is ignored.
func Detect(ctx context.Context, probes []Probe) []Found {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []Found{}
	client := &http.Client{Timeout: 900 * time.Millisecond}
	for _, p := range probes {
		wg.Add(1)
		go func(p Probe) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+"/models", nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var body struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if json.NewDecoder(resp.Body).Decode(&body) != nil || body.Data == nil {
				return
			}
			f := Found{Name: p.Name, BaseURL: p.BaseURL, Models: []string{}}
			for _, m := range body.Data {
				f.Models = append(f.Models, m.ID)
			}
			sort.Strings(f.Models)
			mu.Lock()
			out = append(out, f)
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
