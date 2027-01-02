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

	"github.com/example/archway/internal/agent"
	"github.com/example/archway/internal/agentworkspace"
	"github.com/example/archway/internal/mcp"
)

const workspaceUsage = `archway agent workspace <action> [flags]
  keygen                             create separate workspace encryption key
  init -store DIR                    initialize private encrypted workspace
  list -store DIR                    list profiles, workflows and job status
  profile-put -store DIR -file JSON   add/replace reviewed profile
  profile-show -store DIR -name NAME print decrypted profile (including memory)
  memory-add -store DIR -name NAME -file TEXT   add explicit note (max 512 bytes)
  memory-clear -store DIR -name NAME -confirm
  workflow-put -store DIR -file JSON  save reusable 1–6 stage workflow
  workflow-show -store DIR -name NAME
  job-create -store DIR -id ID -profile NAME -workflow NAME -registry PATH
  job-show -store DIR -id ID          print decrypted stage history
  job-run -store DIR -id ID -registry PATH -audit DIR
      [-allow-cloud-generation] [-allow-cloud-tool-output]
  job-resolve -store DIR -id ID -file TEXT -confirm
      record operator-verified result for blocked/interrupted stage; never retry it
  delete -store DIR -kind profile|workflow|job -name NAME -confirm
Set ARCHWAY_AGENT_WORKSPACE_KEY (64 hex digits); use separate scoped
ARCHWAY_AGENT_GATEWAY_KEY for job-run. Interactive approval required for
each next stage, tool call, and result disclosure. No automatic retries.
See docs/MILESTONE_4.md for reviewed JSON examples and limits.
`

func agentWorkspaceCmd(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, e := fmt.Print(workspaceUsage)
		return e
	}
	action := args[0]
	if action == "keygen" {
		if len(args) != 1 {
			return errors.New("unexpected keygen flags")
		}
		k, e := agentworkspace.NewKey()
		if e != nil {
			return e
		}
		_, e = fmt.Println("ARCHWAY_AGENT_WORKSPACE_KEY=" + k)
		return e
	}
	allowed := map[string][]string{
		"init": {}, "list": {}, "profile-put": {"file"}, "profile-show": {"name"},
		"memory-add": {"name", "file"}, "memory-clear": {"name", "confirm"},
		"workflow-put": {"file"}, "workflow-show": {"name"},
		"job-create": {"id", "profile", "workflow", "registry"}, "job-show": {"id"},
		"job-run":     {"id", "registry", "audit", "allow-cloud-generation", "allow-cloud-tool-output"},
		"job-resolve": {"id", "file", "confirm"}, "delete": {"kind", "name", "confirm"},
	}
	names, ok := allowed[action]
	if !ok {
		return errors.New("unknown agent workspace action")
	}
	fs := flag.NewFlagSet("agent workspace "+action, flag.ContinueOnError)
	dir := fs.String("store", "", "private workspace")
	file := fs.String("file", "", "local input file")
	name := fs.String("name", "", "profile/workflow name")
	id := fs.String("id", "", "job ID")
	profile := fs.String("profile", "", "profile name")
	workflow := fs.String("workflow", "", "workflow name")
	registry := fs.String("registry", "", "reviewed live MCP registry")
	audit := fs.String("audit", "", "private audit directory")
	kind := fs.String("kind", "", "resource kind")
	confirm := fs.Bool("confirm", false, "explicit confirmation")
	cloud := fs.Bool("allow-cloud-generation", false, "explicit generation consent")
	output := fs.Bool("allow-cloud-tool-output", false, "explicit result disclosure consent")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *dir == "" {
		return errors.New("explicit store required; no positional arguments")
	}
	accepted := map[string]bool{"store": true}
	for _, n := range names {
		accepted[n] = true
	}
	bad := false
	fs.Visit(func(f *flag.Flag) {
		if !accepted[f.Name] {
			bad = true
		}
	})
	if bad {
		return errors.New("unexpected flag for action")
	}
	if (action == "memory-clear" || action == "job-resolve" || action == "delete") && !*confirm {
		return errors.New("explicit -confirm required")
	}
	s, err := agentworkspace.Open(*dir, os.Getenv("ARCHWAY_AGENT_WORKSPACE_KEY"), action == "init")
	if err != nil {
		return err
	}
	defer s.Close()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	switch action {
	case "init":
		return enc.Encode(map[string]string{"state": "initialized"})
	case "list":
		return enc.Encode(s.List())
	case "profile-put":
		var p agentworkspace.Profile
		if err = agentworkspace.ReadJSON(*file, &p); err != nil {
			return err
		}
		return s.PutProfile(p)
	case "profile-show":
		p, e := s.Profile(*name)
		if e != nil {
			return e
		}
		return enc.Encode(p)
	case "memory-add":
		note, e := agentTask(*file)
		if e != nil {
			return e
		}
		return s.AddMemory(*name, note)
	case "memory-clear":
		return s.ClearMemory(*name)
	case "workflow-put":
		var w agentworkspace.Workflow
		if err = agentworkspace.ReadJSON(*file, &w); err != nil {
			return err
		}
		return s.PutWorkflow(w)
	case "workflow-show":
		w, e := s.Workflow(*name)
		if e != nil {
			return e
		}
		return enc.Encode(w)
	case "job-create":
		r, e := mcp.Load(*registry)
		if e != nil {
			return e
		}
		j, e := s.CreateJob(*id, *profile, *workflow, r)
		if e != nil {
			return e
		}
		return enc.Encode(jobStatus(j))
	case "job-show":
		j, e := s.Job(*id)
		if e != nil {
			return e
		}
		return enc.Encode(j)
	case "job-resolve":
		answer, e := agentTask(*file)
		if e != nil {
			return e
		}
		j, e := s.Resolve(*id, answer)
		if e != nil {
			return e
		}
		return enc.Encode(jobStatus(j))
	case "delete":
		return s.Delete(*kind, *name)
	case "job-run":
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
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		reader := bufio.NewReaderSize(os.Stdin, 256)
		j, e := s.RunNext(ctx, *id, r, os.Getenv("ARCHWAY_AGENT_GATEWAY_KEY"), *audit, *cloud, *output,
			func(ctx context.Context, p agentworkspace.Preview) (bool, error) {
				return interactiveApproval(ctx, reader, p)
			},
			func(ctx context.Context, r agent.Review) (bool, error) { return interactiveApproval(ctx, reader, r) })
		if j.ID != "" {
			if err = enc.Encode(jobStatus(j)); err != nil {
				return err
			}
		}
		return e
	}
	return errors.New("unknown action")
}
func jobStatus(j agentworkspace.Job) agentworkspace.JobSummary {
	state := "completed"
	if j.Next >= 0 && j.Next < len(j.Stages) {
		state = j.Stages[j.Next].State
	}
	return agentworkspace.JobSummary{ID: j.ID, Profile: j.Profile, Workflow: j.Workflow, Next: j.Next, Total: len(j.Stages), State: state}
}
