// Package mcp implements an opt-in, operator-only MCP stdio client.
package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxConfig = 64 << 10
const maxExecutable = 1 << 30

var safeName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,100}$`)
var digestRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Server struct {
	ID             string   `json:"id"`
	Executable     string   `json:"executable"`
	SHA256         string   `json:"sha256"`
	Args           []string `json:"args"`
	Enabled        bool     `json:"enabled"`
	AllowedTools   []string `json:"allowed_tools"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}
type Registry struct {
	Servers []Server `json:"servers"`
}

func readBounded(path string, max int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > max {
		return nil, errors.New("expected bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, errors.New("file changed while opening")
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("file exceeds read limit")
	}
	return b, nil
}
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errors.New("invalid JSON")
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func Load(path string) (Registry, error) {
	var r Registry
	b, err := readBounded(path, maxConfig)
	if err != nil {
		return r, err
	}
	if err := strict(b, &r); err != nil {
		return r, err
	}
	if len(r.Servers) > 32 {
		return r, errors.New("too many servers")
	}
	seen := map[string]bool{}
	for _, s := range r.Servers {
		if seen[s.ID] {
			return r, errors.New("duplicate server ID")
		}
		if err := s.validate(); err != nil {
			return r, err
		}
		seen[s.ID] = true
	}
	return r, nil
}
func (s Server) validate() error {
	if !safeName.MatchString(s.ID) || !filepath.IsAbs(s.Executable) || strings.ContainsRune(s.Executable, 0) || !digestRE.MatchString(s.SHA256) || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 120 || len(s.Args) > 32 || len(s.AllowedTools) > 128 {
		return errors.New("invalid server registration")
	}
	for _, a := range s.Args {
		if len(a) > 4096 || strings.ContainsRune(a, 0) {
			return errors.New("invalid server argument")
		}
	}
	names := map[string]bool{}
	for _, n := range s.AllowedTools {
		if !safeName.MatchString(n) || names[n] {
			return errors.New("invalid allowlist")
		}
		names[n] = true
	}
	return nil
}
func (r Registry) Select(id string) (Server, error) {
	for _, s := range r.Servers {
		if s.ID == id && s.Enabled {
			return s, nil
		}
	}
	return Server{}, errors.New("server missing or disabled")
}
func (s Server) allowed(name string) bool {
	for _, n := range s.AllowedTools {
		if n == name {
			return true
		}
	}
	return false
}
func (s Server) verify() error {
	st, err := os.Lstat(s.Executable)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxExecutable {
		return errors.New("invalid pinned executable")
	}
	f, err := os.Open(s.Executable)
	if err != nil {
		return errors.New("cannot open pinned executable")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return errors.New("executable changed")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxExecutable+1))
	if err != nil || n > maxExecutable || hex.EncodeToString(h.Sum(nil)) != s.SHA256 {
		return errors.New("executable SHA256 mismatch")
	}
	return nil
}

// Arguments loads a bounded JSON object from an operator-selected file.
func Arguments(path string) (json.RawMessage, error) {
	b, err := readBounded(path, maxConfig)
	if err != nil {
		return nil, err
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj == nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	b, err = json.Marshal(obj)
	return b, err
}

type Plan struct {
	Server    string `json:"server"`
	Operation string `json:"operation"`
	Tool      string `json:"tool,omitempty"`
	Digest    string `json:"approval_digest"`
}

func MakePlan(s Server, op, tool string, args json.RawMessage) (Plan, error) {
	p := Plan{Server: s.ID, Operation: op, Tool: tool}
	if err := s.validate(); err != nil {
		return p, err
	}
	if !s.Enabled {
		return p, errors.New("server disabled")
	}
	if op == "discover" {
		if tool != "" || len(args) != 0 {
			return p, errors.New("unexpected discovery arguments")
		}
	} else if op == "call" {
		var obj map[string]json.RawMessage
		if !s.allowed(tool) || len(args) > maxConfig || json.Unmarshal(args, &obj) != nil || obj == nil {
			return p, errors.New("tool not allowed or invalid arguments")
		}
	} else {
		return p, errors.New("invalid operation")
	}
	b, err := json.Marshal(struct {
		Server          Server
		Operation, Tool string
		Args            json.RawMessage
	}{s, op, tool, args})
	if err != nil {
		return p, err
	}
	sum := sha256.Sum256(b)
	p.Digest = hex.EncodeToString(sum[:])
	return p, nil
}
