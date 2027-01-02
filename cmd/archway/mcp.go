package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/example/archway/internal/mcp"
)

const mcpUsage = `archway mcp <list|plan|discover|call> [flags]
  -registry PATH    explicit reviewed MCP registry JSON (required)
  -server ID        enabled server registration
  -operation MODE   discover or call (plan only)
  -tool NAME        allowed tool (call or call plan)
  -arguments PATH   local JSON object (call or call plan)
  -approve DIGEST   exact plan approval (discover/call)
  -audit DIR        existing absolute private audit directory (discover/call)
List and plan do not launch processes. Review registry and argument files
before approving. Only trusted local stdio executables; not OS sandboxed.
Tool results are untrusted data and printed to stdout.
`

func mcpCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runMCP(ctx, args, os.Stdout, os.Stderr)
}
func runMCP(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(out, mcpUsage)
		return err
	}
	action := args[0]
	if action != "list" && action != "plan" && action != "discover" && action != "call" {
		return errors.New("unknown MCP action")
	}
	fs := flag.NewFlagSet("mcp "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	registry := fs.String("registry", "", "reviewed local registry")
	server := fs.String("server", "", "server ID")
	operation := fs.String("operation", "", "discover or call")
	tool := fs.String("tool", "", "allowed tool name")
	arguments := fs.String("arguments", "", "JSON arguments file")
	approve := fs.String("approve", "", "matching approval digest")
	audit := fs.String("audit", "", "private audit directory")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *registry == "" {
		return errors.New("explicit registry required; unexpected positional arguments rejected")
	}
	r, err := mcp.Load(*registry)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if action == "list" {
		if *server != "" || *operation != "" || *tool != "" || *arguments != "" || *approve != "" || *audit != "" {
			return errors.New("unexpected list flags")
		}
		type item struct {
			ID           string   `json:"id"`
			Enabled      bool     `json:"enabled"`
			AllowedTools []string `json:"allowed_tools"`
		}
		items := []item{}
		for _, s := range r.Servers {
			items = append(items, item{s.ID, s.Enabled, s.AllowedTools})
		}
		return enc.Encode(items)
	}
	s, err := r.Select(*server)
	if err != nil {
		return err
	}
	op := action
	if action == "plan" {
		op = *operation
		if *approve != "" || *audit != "" {
			return errors.New("plan does not accept execution flags")
		}
	} else if *operation != "" {
		return errors.New("operation flag is plan-only")
	}
	var raw json.RawMessage
	if op == "call" {
		if *arguments == "" {
			return errors.New("explicit argument file required")
		}
		raw, err = mcp.Arguments(*arguments)
		if err != nil {
			return err
		}
	} else if *arguments != "" {
		return errors.New("unexpected arguments file")
	}
	if action == "plan" {
		p, err := mcp.MakePlan(s, op, *tool, raw)
		if err != nil {
			return err
		}
		return enc.Encode(p)
	}
	res, err := mcp.Execute(ctx, s, op, *tool, raw, *approve, *audit)
	if err != nil {
		return err
	}
	if err := enc.Encode(res); err != nil {
		return err
	}
	if res.ToolError {
		return errors.New("MCP server reported tool error")
	}
	return nil
}
