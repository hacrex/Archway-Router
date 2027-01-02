package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"time"
	"unicode/utf8"
)

const Protocol = "2025-03-26"
const maxMessage = 256 << 10

type client struct {
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	scan     *bufio.Scanner
	cmd      *exec.Cmd
	seq      int
	received int
	stop     func() bool
	dir      string
}

func start(ctx context.Context, s Server) (*client, error) {
	if err := s.verify(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "archway-mcp-")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, s.Executable, s.Args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "TEMP=" + dir, "TMP=" + dir, "USERPROFILE=" + dir}
	if runtime.GOOS == "windows" {
		if root := os.Getenv("SystemRoot"); root != "" {
			cmd.Env = append(cmd.Env, "SystemRoot="+root)
		}
	}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		os.RemoveAll(dir)
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		os.RemoveAll(dir)
		return nil, errors.New("MCP process start failed")
	}
	c := &client{stdin: in, stdout: out, cmd: cmd, dir: dir, scan: bufio.NewScanner(out)}
	c.scan.Buffer(make([]byte, 4096), maxMessage)
	c.stop = context.AfterFunc(ctx, func() { in.Close(); out.Close() })
	return c, nil
}
func (c *client) close() {
	c.stop()
	c.stdin.Close()
	c.stdout.Close()
	// One-shot session; never keep an untrusted server running after the operation.
	_ = c.cmd.Process.Kill()
	_ = c.cmd.Wait()
	_ = os.RemoveAll(c.dir)
}
func (c *client) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil || len(b) >= maxMessage {
		return errors.New("MCP request too large")
	}
	if _, err = c.stdin.Write(append(b, '\n')); err != nil {
		return errors.New("MCP write failed")
	}
	return nil
}
func (c *client) request(method string, params any) (json.RawMessage, error) {
	c.seq++
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": c.seq, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for c.received < 128 && c.scan.Scan() {
		c.received++
		line := c.scan.Bytes()
		if !utf8.Valid(line) {
			return nil, errors.New("invalid MCP UTF-8")
		}
		var m struct {
			Version string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Result  json.RawMessage `json:"result"`
			Error   json.RawMessage `json:"error"`
		}
		if json.Unmarshal(line, &m) != nil || m.Version != "2.0" {
			return nil, errors.New("invalid MCP message")
		}
		if m.Method != "" {
			// Server requests (sampling, roots, etc.) are intentionally unsupported.
			if len(m.ID) != 0 || len(m.Result) != 0 || len(m.Error) != 0 {
				return nil, errors.New("unsupported server request")
			}
			continue
		}
		expected, _ := json.Marshal(c.seq)
		if !bytes.Equal(m.ID, expected) || len(m.Error) != 0 || len(m.Result) == 0 || bytes.Equal(m.Result, []byte("null")) {
			return nil, errors.New("invalid or failed MCP response")
		}
		return m.Result, nil
	}
	return nil, errors.New("MCP response missing, timed out or exceeds bounds")
}
func (c *client) initialize() error {
	r, err := c.request("initialize", map[string]any{"protocolVersion": Protocol, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "Archway AI", "version": "0.1"}})
	if err != nil {
		return err
	}
	var response struct {
		Version      string                     `json:"protocolVersion"`
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	if json.Unmarshal(r, &response) != nil || response.Version != Protocol || len(response.Capabilities["tools"]) == 0 || bytes.Equal(response.Capabilities["tools"], []byte("null")) {
		return errors.New("unsupported MCP version or tools capability")
	}
	return c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

func (c *client) list() ([]Tool, error) {
	all := []Tool{}
	names := map[string]bool{}
	cursors := map[string]bool{}
	cursor := ""
	for page := 0; page < 8; page++ {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		r, err := c.request("tools/list", params)
		if err != nil {
			return nil, err
		}
		var data struct {
			Tools []Tool `json:"tools"`
			Next  string `json:"nextCursor"`
		}
		if json.Unmarshal(r, &data) != nil || data.Tools == nil || len(all)+len(data.Tools) > 128 {
			return nil, errors.New("invalid or oversized tool list")
		}
		for _, t := range data.Tools {
			var schema map[string]json.RawMessage
			if !safeName.MatchString(t.Name) || names[t.Name] || len(t.Description) > 8192 || len(t.InputSchema) > 32768 || json.Unmarshal(t.InputSchema, &schema) != nil || string(schema["type"]) != "\"object\"" {
				return nil, errors.New("invalid tool definition")
			}
			names[t.Name] = true
			all = append(all, t)
		}
		if data.Next == "" {
			return all, nil
		}
		if len(data.Next) > 1024 || cursors[data.Next] {
			return nil, errors.New("invalid tool pagination")
		}
		cursor = data.Next
		cursors[cursor] = true
	}
	return nil, errors.New("too many tool pages")
}
func (c *client) call(name string, args json.RawMessage) (json.RawMessage, bool, error) {
	r, err := c.request("tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, false, err
	}
	var res struct {
		Content []json.RawMessage `json:"content"`
		IsError bool              `json:"isError"`
	}
	if json.Unmarshal(r, &res) != nil || res.Content == nil {
		return nil, false, errors.New("invalid tool result")
	}
	return r, res.IsError, nil
}
