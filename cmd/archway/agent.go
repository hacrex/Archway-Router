package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/mcp"
)

const agentUsage = `archway agent run [flags]
archway agent workspace help   encrypted profiles, memory and workflows
  -registry PATH       reviewed MCP registry
  -task-file PATH      explicit local UTF-8 task file (max 8 KiB)
  -gateway URL         numeric loopback Archway gateway
  -chat-model NAME     logical model route
  -audit DIR           existing absolute private audit directory
  -mode native|json    native model tool calls (default) or JSON decision mode
  -max-turns N         1–12 model requests (default 5)
  -max-calls N         0–8 approved tool attempts (default 3)
  -answer-tokens N     64–2048 per model request (default 512)
  -context-bytes N     1024–32768 per request (default 16384)
  -total-bytes N       cumulative request byte limit (default 65536)
  -timeout DURATION    total run deadline (default 5m, max 10m)
  -allow-cloud-generation    explicit cloud generation consent
  -allow-cloud-tool-output   separate consent to allow reviewed tool results
ARCHWAY_AGENT_GATEWAY_KEY: scoped client key. Local-only policy by default.
Interactive terminal required. Every tool call and result disclosure requires
a fresh typed confirmation; no automatic execution, retries or UI changes.
`

func agentCmd(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Print(agentUsage)
		return err
	}
	if args[0] == "workspace" {
		return agentWorkspaceCmd(args[1:])
	}
	if args[0] != "run" {
		return errors.New("unknown agent action")
	}
	fs := flag.NewFlagSet("agent run", flag.ContinueOnError)
	registry := fs.String("registry", "", "reviewed registry")
	taskFile := fs.String("task-file", "", "UTF-8 task file")
	gateway := fs.String("gateway", "", "protected gateway")
	model := fs.String("chat-model", "", "gateway route")
	audit := fs.String("audit", "", "private audit dir")
	mode := fs.String("mode", "native", "native or json")
	turns := fs.Int("max-turns", 5, "model request limit")
	calls := fs.Int("max-calls", 3, "tool attempt limit")
	tokens := fs.Int("answer-tokens", 512, "output token allowance per turn")
	contextBytes := fs.Int("context-bytes", 16384, "request byte limit")
	totalBytes := fs.Int("total-bytes", 65536, "cumulative request bytes")
	timeout := fs.Duration("timeout", 5*time.Minute, "run deadline")
	cloud := fs.Bool("allow-cloud-generation", false, "allow cloud model generation")
	cloudOutput := fs.Bool("allow-cloud-tool-output", false, "allow reviewed tool outputs to cloud generation")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *registry == "" || *taskFile == "" || *audit == "" {
		return errors.New("registry, task-file, audit required; no positional arguments")
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("interactive terminal required for agent approvals")
	}
	task, err := agentTask(*taskFile)
	if err != nil {
		return err
	}
	r, err := mcp.Load(*registry)
	if err != nil {
		return err
	}
	g, err := agent.NewGateway(*gateway, *model, os.Getenv("ARCHWAY_AGENT_GATEWAY_KEY"), *cloud)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	reader := bufio.NewReaderSize(os.Stdin, 256)
	approve := func(ctx context.Context, review agent.Review) (bool, error) {
		return interactiveApproval(ctx, reader, review)
	}
	res, err := agent.Run(ctx, g, r, task, agent.Options{Mode: *mode, MaxTurns: *turns, MaxCalls: *calls, AnswerTokens: *tokens, ContextBytes: *contextBytes, TotalBytes: *totalBytes, Timeout: *timeout, AllowCloudOutput: *cloudOutput, AuditDir: *audit}, approve)
	if res.AuditID != "" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if e := enc.Encode(res); e != nil {
			return e
		}
	}
	return err
}
func interactiveApproval(ctx context.Context, reader *bufio.Reader, review any) (bool, error) {
	// JSON encoding escapes control characters from untrusted tool arguments/output.
	b, err := json.MarshalIndent(review, "", "  ")
	if err != nil {
		return false, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return false, err
	}
	phrase := "approve " + hex.EncodeToString(nonce[:])
	if _, err = fmt.Fprintf(os.Stderr, "\nReview the following operation/data carefully:\n%s\nType %s to approve, or anything else to stop: ", terminalJSON(string(b)), phrase); err != nil {
		return false, err
	}
	type line struct {
		value string
		err   error
	}
	ch := make(chan line, 1)
	go func() { v, e := reader.ReadSlice('\n'); ch <- line{string(v), e} }()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case v := <-ch:
		if v.err != nil {
			return false, errors.New("approval input closed or too long")
		}
		return strings.TrimRight(v.value, "\r\n") == phrase, nil
	}
}
func agentTask(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
		return "", errors.New("task must be a bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return "", errors.New("task file changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(b) > 8192 || !utf8.Valid(b) {
		return "", errors.New("task file invalid or exceeds limit")
	}
	return string(b), nil
}

// Render untrusted review text without terminal control or bidirectional glyphs.
func terminalJSON(s string) string {
	var out strings.Builder
	for _, r := range s {
		if r > 127 {
			q := strconv.QuoteRuneToASCII(r)
			out.WriteString(q[1 : len(q)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
