package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/intelligence"
	"github.com/example/archway/internal/knowledge"
	"github.com/example/archway/internal/mcp"
)

const intelligenceUsage = `archway intelligence <plan|run> [flags]
archway intelligence collaborate help   compare, review and synthesize models
archway intelligence productivity list  reusable task templates
archway intelligence productivity run   approved text or image task
archway intelligence contextual help    one model with reviewed memory/documents
  -task CLASS             chat, code, reasoning, structured, document,
                          agent (native tools), agent-json, vision (plan; use productivity for execution)
  -candidates A,B         explicitly reviewed logical model routes, ordered
  -gateway URL            numeric HTTP loopback Archway gateway
  -context-bytes N        request byte ceiling (default 8192)
  -answer-tokens N        requested output tokens (default 512)
  -allow-cloud-generation explicit eligibility for protected cloud routes
Run-only:
  -task-file PATH         bounded UTF-8 prompt file
  -store DIR              encrypted knowledge store (document; lexical retrieval)
  -limit N                document search results (default 5)
  -registry PATH          reviewed MCP registry (agent)
  -audit DIR              existing private audit directory (agent)
  -max-turns N            model turn limit (agent; default 5)
  -max-calls N            tool attempt limit (agent; default 3)
  -total-bytes N          cumulative request bytes (agent; default 65536)
  -timeout DURATION       agent deadline (default 5m)
  -allow-cloud-tool-output separate approval eligibility (agent only)
Set ARCHWAY_INTELLIGENCE_GATEWAY_KEY to a scoped gateway key.
Document run also uses ARCHWAY_KNOWLEDGE_KEY. Agent runs require interactive
tool and result review. Plan sends only route metadata queries, never prompts.
`

func intelligenceCmd(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Print(intelligenceUsage)
		return err
	}
	action := args[0]
	if action == "productivity" {
		return productivityCmd(args[1:])
	}
	if action == "collaborate" || action == "contextual" {
		return collaborationCmd(args[1:], action == "contextual")
	}
	if action != "plan" && action != "run" {
		return errors.New("unknown intelligence action")
	}
	fs := flag.NewFlagSet("intelligence "+action, flag.ContinueOnError)
	task := fs.String("task", "", "explicit task class")
	candidates := fs.String("candidates", "", "ordered comma-separated routes")
	gateway := fs.String("gateway", "", "protected gateway")
	contextBytes := fs.Int("context-bytes", 8192, "request byte ceiling")
	tokens := fs.Int("answer-tokens", 512, "requested output tokens")
	cloud := fs.Bool("allow-cloud-generation", false, "cloud eligibility")
	file := fs.String("task-file", "", "local prompt file")
	store := fs.String("store", "", "knowledge store")
	limit := fs.Int("limit", 5, "retrieval result limit")
	registry := fs.String("registry", "", "reviewed MCP registry")
	audit := fs.String("audit", "", "private audit directory")
	turns := fs.Int("max-turns", 5, "agent turns")
	calls := fs.Int("max-calls", 3, "agent tool attempts")
	total := fs.Int("total-bytes", 65536, "agent cumulative bytes")
	timeout := fs.Duration("timeout", 5*time.Minute, "agent deadline")
	output := fs.Bool("allow-cloud-tool-output", false, "explicit output disclosure eligibility")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *task == "" || *candidates == "" {
		return errors.New("task and candidates required; no positional arguments")
	}
	common := map[string]bool{"task": true, "candidates": true, "gateway": true, "context-bytes": true, "answer-tokens": true, "allow-cloud-generation": true}
	runAgent := *task == "agent" || *task == "agent-json"
	if action == "run" {
		common["task-file"] = true
		if *task == "document" {
			common["store"] = true
			common["limit"] = true
		}
		if runAgent {
			for _, n := range []string{"registry", "audit", "max-turns", "max-calls", "total-bytes", "timeout", "allow-cloud-tool-output"} {
				common[n] = true
			}
		}
	}
	bad := false
	fs.Visit(func(f *flag.Flag) {
		if !common[f.Name] {
			bad = true
		}
	})
	if bad {
		return errors.New("unexpected flag for task/action")
	}
	client, err := intelligence.New(*gateway, os.Getenv("ARCHWAY_INTELLIGENCE_GATEWAY_KEY"))
	if err != nil {
		return err
	}
	o := intelligence.Options{Task: *task, Candidates: strings.Split(*candidates, ","), AllowCloud: *cloud, ContextBytes: *contextBytes, AnswerTokens: *tokens}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if action == "plan" {
		p, e := client.Plan(ctx, o)
		if err = enc.Encode(p); err != nil {
			return err
		}
		return e
	}
	if *file == "" {
		return errors.New("explicit task-file required")
	}
	prompt, err := agentTask(*file)
	if err != nil {
		return err
	}
	opts := intelligence.RunOptions{Limit: *limit, AllowCloudToolOutput: *output}
	if *task == "document" {
		s, e := knowledge.Open(*store, os.Getenv("ARCHWAY_KNOWLEDGE_KEY"), false)
		if e != nil {
			return e
		}
		defer s.Close()
		opts.Store = s
	}
	if runAgent {
		if *audit == "" {
			return errors.New("explicit audit directory required")
		}
		st, e := os.Stdin.Stat()
		if e != nil || st.Mode()&os.ModeCharDevice == 0 {
			return errors.New("interactive terminal required")
		}
		r, e := mcp.Load(*registry)
		if e != nil {
			return e
		}
		opts.Registry = r
		opts.Agent = agent.Options{MaxTurns: *turns, MaxCalls: *calls, TotalBytes: *total, Timeout: *timeout, AuditDir: *audit}
		reader := bufio.NewReaderSize(os.Stdin, 256)
		opts.Approve = func(ctx context.Context, r agent.Review) (bool, error) { return interactiveApproval(ctx, reader, r) }
	}
	res, e := client.Run(ctx, o, prompt, opts)
	if err = enc.Encode(res); err != nil {
		return err
	}
	return e
}
