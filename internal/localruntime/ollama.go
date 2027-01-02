// Package localruntime manages operator-selected, loopback local runtime servers.
// It does not route inference or certify that the daemon itself is offline.
package localruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultEndpoint = "http://127.0.0.1:11434"
const maxResponse = 8 << 20

// Only simple registry model names are supported; no URLs or custom registry hosts.
var modelPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)?(:[A-Za-z0-9_.-]+)?$`)

type Model struct {
	Name        string `json:"name"`
	Model       string `json:"model,omitempty"`
	Digest      string `json:"digest,omitempty"`
	Size        int64  `json:"size"`
	SizeVRAM    int64  `json:"size_vram,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	RemoteModel string `json:"remote_model,omitempty"`
	RemoteHost  string `json:"remote_host,omitempty"`
	Details     struct {
		Format            string `json:"format,omitempty"`
		Family            string `json:"family,omitempty"`
		ParameterSize     string `json:"parameter_size,omitempty"`
		QuantizationLevel string `json:"quantization_level,omitempty"`
	} `json:"details"`
}
type Progress struct {
	Status    string `json:"status"`
	Digest    string `json:"digest,omitempty"`
	Total     int64  `json:"total,omitempty"`
	Completed int64  `json:"completed,omitempty"`
}
type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

func New(endpoint string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("runtime endpoint must be a plain HTTP loopback origin")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.Atoi(u.Port())
	if ip == nil || !ip.IsLoopback() || err != nil || port < 1 || port > 65535 {
		return nil, errors.New("runtime endpoint requires a numeric loopback IP and explicit port")
	}
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, DisableKeepAlives: true, MaxConnsPerHost: 8}
	return &Client{endpoint: "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port)), http: &http.Client{
		Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func validModel(name string) error {
	if (strings.Contains(name, "/") && strings.Contains(strings.SplitN(name, "/", 2)[0], ".")) || len(name) > 200 || !modelPattern.MatchString(name) || strings.Contains(name, "..") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") || strings.Contains(strings.ToLower(name), "cloud") {
		return errors.New("unsupported model name: use a simple local model identifier (cloud aliases and registry URLs are not supported)")
	}
	return nil
}

type httpStatusError struct {
	Path string
	Code int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("runtime %s returned HTTP %d", e.Path, e.Code)
}
func (c *Client) request(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("runtime %s: %w", path, err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, &httpStatusError{Path: path, Code: res.StatusCode}
	}
	return res, nil
}
func (c *Client) json(ctx context.Context, method, path string, payload, out any) error {
	res, err := c.request(ctx, method, path, payload)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(data) > maxResponse {
		return errors.New("runtime response exceeds limit")
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("invalid Ollama response: %w", err)
	}
	return nil
}
func (c *Client) Version(ctx context.Context) (string, error) {
	var v struct {
		Version string `json:"version"`
	}
	err := c.json(ctx, http.MethodGet, "/api/version", nil, &v)
	if err == nil && v.Version == "" {
		err = errors.New("Ollama version missing")
	}
	return v.Version, err
}
func (c *Client) Inventory(ctx context.Context, running bool) ([]Model, error) {
	path := "/api/tags"
	if running {
		path = "/api/ps"
	}
	var v struct {
		Models []Model `json:"models"`
	}
	err := c.json(ctx, http.MethodGet, path, nil, &v)
	if err == nil && v.Models == nil {
		err = errors.New("Ollama model inventory missing")
	}
	return v.Models, err
}
func canonical(name string) string {
	if !strings.Contains(name, ":") {
		return name + ":latest"
	}
	return name
}

// CheckInstalledLocal rejects known remote models before sending user content.
// Daemon metadata cannot prove that the daemon itself is offline.
func (c *Client) CheckInstalledLocal(ctx context.Context, name string) error {
	return c.installed(ctx, name)
}
func (c *Client) installed(ctx context.Context, name string) error {
	if err := validModel(name); err != nil {
		return err
	}
	models, err := c.Inventory(ctx, false)
	if err != nil {
		return err
	}
	for _, m := range models {
		n := m.Name
		if n == "" {
			n = m.Model
		}
		if canonical(n) == canonical(name) {
			if m.RemoteHost != "" || m.RemoteModel != "" {
				return errors.New("remote model is not supported")
			}
			// /api/show exposes remote metadata on versions that supply it.
			var detail struct {
				RemoteHost  string `json:"remote_host"`
				RemoteModel string `json:"remote_model"`
			}
			if err := c.json(ctx, http.MethodPost, "/api/show", map[string]string{"model": name}, &detail); err != nil {
				return err
			}
			if detail.RemoteHost != "" || detail.RemoteModel != "" {
				return errors.New("remote model is not supported")
			}
			return nil
		}
	}
	return errors.New("model is not in the installed inventory")
}

// SetLoaded sends only an empty prompt, with bounded keep_alive (or immediate unload).
func (c *Client) SetLoaded(ctx context.Context, name string, load bool) error {
	if err := c.installed(ctx, name); err != nil {
		return err
	}
	var keep any = 0
	if load {
		keep = "5m"
	}
	var reply struct {
		Done  bool   `json:"done"`
		Error string `json:"error"`
	}
	err := c.json(ctx, http.MethodPost, "/api/generate", map[string]any{"model": name, "prompt": "", "stream": false, "keep_alive": keep}, &reply)
	if err != nil {
		return err
	}
	if !reply.Done || reply.Error != "" {
		return errors.New("Ollama did not confirm lifecycle operation")
	}
	return nil
}
func (c *Client) Delete(ctx context.Context, name string) error {
	if err := c.installed(ctx, name); err != nil {
		return err
	}
	return c.json(ctx, http.MethodDelete, "/api/delete", map[string]string{"model": name}, nil)
}

// Pull streams bounded individual NDJSON records; caller supplies cancellation/deadline.
func (c *Client) Pull(ctx context.Context, name string, progress func(Progress) error) error {
	if err := validModel(name); err != nil {
		return err
	}
	res, err := c.request(ctx, http.MethodPost, "/api/pull", map[string]any{"model": name, "stream": true})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	success := false
	for scanner.Scan() {
		var entry struct {
			Progress
			Error string `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			return errors.New("invalid Ollama pull progress")
		}
		if entry.Error != "" || entry.Status == "" || entry.Total < 0 || entry.Completed < 0 {
			return errors.New("Ollama pull failed or returned invalid progress")
		}
		if progress != nil {
			if err := progress(entry.Progress); err != nil {
				return err
			}
		}
		success = entry.Status == "success"
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !success {
		return errors.New("Ollama pull ended without success")
	}
	return nil
}
