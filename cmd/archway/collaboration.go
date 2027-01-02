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

	"github.com/example/archway/internal/agentworkspace"
	"github.com/example/archway/internal/intelligence"
	"github.com/example/archway/internal/knowledge"
)

const collaborationUsage = `archway intelligence collaborate [flags]
  -participants A,B[,C,D]     2–4 distinct reviewed logical routes
  -reviewer ROUTE             optional independent critique route
  -synthesizer ROUTE          optional synthesis route
  -task chat|code|reasoning    explicit task class (default chat)
  -task-file PATH             bounded UTF-8 question
  -gateway URL                numeric HTTP loopback gateway
  -audit DIR                  existing absolute private audit directory
  -memory-store DIR           optional encrypted agent workspace
  -memory-profile NAME        explicit profile memory (no other profile data)
  -store DIR                  optional encrypted knowledge store
  -limit N                    1–4 lexical excerpts (default 3)
  -context-bytes N             per-request byte limit (default 8192)
  -answer-tokens N             requested output tokens per stage (default 512)
  -max-requests N              2–6 logical model requests (default 6)
  -total-bytes N               cumulative request bytes (default 65536)
  -total-output-tokens N       cumulative requested tokens (default 4096)
  -timeout DURATION           total collaboration deadline (default 5m)
  -allow-cloud-generation      explicit cloud generation consent
  -allow-cloud-context         separate memory/document disclosure consent
  -allow-cloud-collaboration   separate prior-model-output disclosure consent
Set ARCHWAY_INTELLIGENCE_GATEWAY_KEY; optional stores require their existing
ARCHWAY_AGENT_WORKSPACE_KEY / ARCHWAY_KNOWLEDGE_KEY. Every outgoing payload
requires a fresh interactive review, even for local routes. Local-only
profile memory cannot be sent to cloud-authorized routes. No automatic retry.
`

func collaborationCmd(args []string, single bool) error {
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usage := collaborationUsage
		if single {
			lines := strings.Split(collaborationUsage, "\n")
			out := []string{"archway intelligence contextual [flags]", "  -route ROUTE                one reviewed logical route"}
			for _, line := range lines[1:] {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "-participants") || strings.HasPrefix(trimmed, "-reviewer") || strings.HasPrefix(trimmed, "-synthesizer") || strings.HasPrefix(trimmed, "-allow-cloud-collaboration") || strings.HasPrefix(trimmed, "-max-requests") {
					continue
				}
				out = append(out, line)
			}
			out = append(out, "Explicit memory or knowledge context required; exactly one request.")
			usage = strings.Join(out, "\n") + "\n"
		}
		_, err := fmt.Print(usage)
		return err
	}
	command := "intelligence collaborate"
	if single {
		command = "intelligence contextual"
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	participants := fs.String("participants", "", "distinct logical routes")
	route := fs.String("route", "", "contextual single route")
	reviewer := fs.String("reviewer", "", "independent critique route")
	synthesizer := fs.String("synthesizer", "", "synthesis route")
	task := fs.String("task", "chat", "chat, code, reasoning")
	file := fs.String("task-file", "", "local prompt file")
	gateway := fs.String("gateway", "", "protected gateway")
	audit := fs.String("audit", "", "private audit directory")
	memoryStore := fs.String("memory-store", "", "encrypted agent workspace")
	memoryProfile := fs.String("memory-profile", "", "explicit profile memory")
	store := fs.String("store", "", "encrypted knowledge store")
	limit := fs.Int("limit", 3, "context excerpts")
	contextBytes := fs.Int("context-bytes", 8192, "request bytes")
	tokens := fs.Int("answer-tokens", 512, "requested output per stage")
	defaultRequests := 6
	if single {
		defaultRequests = 1
	}
	maxRequests := fs.Int("max-requests", defaultRequests, "model request limit")
	total := fs.Int("total-bytes", 65536, "cumulative request bytes")
	totalTokens := fs.Int("total-output-tokens", 4096, "cumulative requested output tokens")
	timeout := fs.Duration("timeout", 5*time.Minute, "collaboration deadline")
	cloud := fs.Bool("allow-cloud-generation", false, "cloud generation consent")
	cloudContext := fs.Bool("allow-cloud-context", false, "memory/document sharing consent")
	cloudCollab := fs.Bool("allow-cloud-collaboration", false, "prior model output sharing consent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if single {
		if *route == "" || *participants != "" || *reviewer != "" || *synthesizer != "" || *cloudCollab {
			return errors.New("contextual mode requires only -route and context; no collaboration flags")
		}
		*participants = *route
	} else if *route != "" {
		return errors.New("route is contextual-only")
	}
	if fs.NArg() != 0 || *participants == "" || *file == "" || *audit == "" || (*memoryStore == "") != (*memoryProfile == "") {
		return errors.New("participants, task-file, audit and paired memory-store/profile flags required; no positional arguments")
	}
	bad := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" && *store == "" {
			bad = true
		}
	})
	if bad {
		return errors.New("limit requires knowledge store")
	}
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("interactive terminal required for collaboration disclosures")
	}
	prompt, err := agentTask(*file)
	if err != nil {
		return err
	}
	c, err := intelligence.New(*gateway, os.Getenv("ARCHWAY_INTELLIGENCE_GATEWAY_KEY"))
	if err != nil {
		return err
	}
	var memory []string
	localMemory := false
	if *memoryStore != "" {
		s, e := agentworkspace.Open(*memoryStore, os.Getenv("ARCHWAY_AGENT_WORKSPACE_KEY"), false)
		if e != nil {
			return e
		}
		defer s.Close()
		p, e := s.Profile(*memoryProfile)
		if e != nil {
			return e
		}
		if len(p.Memory) == 0 {
			return errors.New("selected profile contains no memory notes")
		}
		if p.Execution != "local" && p.Execution != "cloud" {
			return errors.New("invalid profile memory policy")
		}
		memory = append([]string(nil), p.Memory...)
		localMemory = p.Execution == "local"
	}
	var k *knowledge.Store
	if *store != "" {
		k, err = knowledge.Open(*store, os.Getenv("ARCHWAY_KNOWLEDGE_KEY"), false)
		if err != nil {
			return err
		}
		defer k.Close()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	b, err := intelligence.LoadContext(ctx, k, prompt, *limit, memory, localMemory)
	if err != nil {
		return err
	}
	reader := bufio.NewReaderSize(os.Stdin, 256)
	o := intelligence.CollaborationOptions{Single: single, Task: *task, Participants: strings.Split(*participants, ","), Reviewer: *reviewer, Synthesizer: *synthesizer, AllowCloud: *cloud, AllowCloudContext: *cloudContext, AllowCloudCollaboration: *cloudCollab, ContextBytes: *contextBytes, AnswerTokens: *tokens, MaxRequests: *maxRequests, TotalBytes: *total, TotalOutputTokens: *totalTokens, Timeout: *timeout, AuditDir: *audit}
	result, e := c.Collaborate(ctx, o, prompt, b, func(ctx context.Context, r intelligence.CollaborationReview) (bool, error) {
		return interactiveApproval(ctx, reader, r)
	})
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err = enc.Encode(result); err != nil {
		return err
	}
	return e
}
