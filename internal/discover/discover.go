// Package discover finds local model servers (Ollama, LM Studio, llama.cpp)
// that expose an OpenAI-style /v1/models endpoint on their default ports.
package discover

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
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
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 900 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, p := range probes {
		wg.Add(1)
		go func(p Probe) {
			defer wg.Done()
			u, err := url.Parse(p.BaseURL)
			if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
				return
			}
			ip := net.ParseIP(u.Hostname())
			if ip == nil || !ip.IsLoopback() {
				return
			}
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
			raw, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
			if err != nil || len(raw) > 8<<20 || json.Unmarshal(raw, &body) != nil || body.Data == nil {
				return
			}
			f := Found{Name: p.Name, BaseURL: p.BaseURL, Models: []string{}}
			seen := map[string]bool{}
			for _, m := range body.Data {
				if m.ID == "" || seen[m.ID] {
					continue
				}
				seen[m.ID] = true
				f.Models = append(f.Models, m.ID)
				if len(f.Models) >= 3000 {
					break
				}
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
