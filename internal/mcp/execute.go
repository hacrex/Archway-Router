package mcp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type Result struct {
	Tools     []Tool          `json:"tools,omitempty"`
	Output    json.RawMessage `json:"output,omitempty"`
	ToolError bool            `json:"tool_error,omitempty"`
	AuditID   string          `json:"audit_id"`
}
type auditEvent struct {
	Time      time.Time `json:"time"`
	Server    string    `json:"server"`
	Operation string    `json:"operation"`
	Tool      string    `json:"tool,omitempty"`
	State     string    `json:"state"`
}

func auditOpen(dir string) (*os.File, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("explicit absolute audit directory required")
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("audit directory must already exist and not be a symlink")
	}
	// Windows permission bits do not represent ACLs; operator must protect ACLs.
	if os.PathSeparator == '/' && st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("audit directory must be private (0700)")
	}
	return os.CreateTemp(dir, "mcp-*.jsonl")
}
func record(f *os.File, p Plan, state string) error {
	if err := json.NewEncoder(f).Encode(auditEvent{time.Now().UTC(), p.Server, p.Operation, p.Tool, state}); err != nil {
		return err
	}
	return f.Sync()
}

// Execute requires an explicit matching plan digest and durable intent record.
// The digest is an operator confirmation mechanism, not authentication.
func Execute(ctx context.Context, s Server, op, tool string, args json.RawMessage, approval, auditDir string) (res Result, err error) {
	p, err := MakePlan(s, op, tool, args)
	if err != nil {
		return res, err
	}
	if subtle.ConstantTimeCompare([]byte(approval), []byte(p.Digest)) != 1 {
		return res, errors.New("explicit matching approval digest required")
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	f, err := auditOpen(auditDir)
	if err != nil {
		return res, err
	}
	defer f.Close()
	res.AuditID = filepath.Base(f.Name())
	if err = record(f, p, "approved"); err != nil {
		return res, errors.New("audit intent write failed")
	}
	defer func() {
		state := "completed"
		if err != nil {
			state = "failed"
		} else if res.ToolError {
			state = "tool_error"
		}
		if e := record(f, p, state); e != nil {
			err = errors.New("audit completion write failed; operation may have occurred; do not automatically retry")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
	defer cancel()
	c, err := start(ctx, s)
	if err != nil {
		return res, err
	}
	defer c.close()
	if err = c.initialize(); err != nil {
		return res, err
	}
	tools, err := c.list()
	if err != nil {
		return res, err
	}
	if op == "discover" {
		res.Tools = tools
		return res, nil
	}
	for _, t := range tools {
		if t.Name == tool {
			res.Output, res.ToolError, err = c.call(tool, args)
			return res, err
		}
	}
	return res, errors.New("approved tool not advertised in current session")
}
