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
	"runtime"
	"time"

	"github.com/example/archway/internal/hardware"
	"github.com/example/archway/internal/localruntime"
)

const runtimeUsage = `archway runtime <status|hardware|fit|list|running|pull|load|unload|delete> [flags]
  -endpoint URL  numeric HTTP loopback origin (default http://127.0.0.1:11434)
  -model NAME    required for pull, load, unload and delete
  -size-bytes N  stored model bytes (required for fit)
  -confirm       required for pull (network/disk use) and delete (destructive)
  -timeout D     operation timeout (default 15s; pull 30m, load 5m)
Output is JSON; pull progress is newline-delimited JSON.
Only an existing Ollama daemon is contacted. No runtime is installed or started.
Loopback does not guarantee that the daemon is offline.
`

func runtimeCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runRuntime(ctx, args, os.Stdout, os.Stderr)
}
func runRuntime(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(out, runtimeUsage)
		return err
	}
	action := args[0]
	switch action {
	case "status", "hardware", "fit", "list", "running", "pull", "load", "unload", "delete":
	default:
		return errors.New("unknown runtime action")
	}
	fs := flag.NewFlagSet("runtime "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	endpoint := fs.String("endpoint", localruntime.DefaultEndpoint, "Ollama loopback endpoint")
	name := fs.String("model", "", "model identifier")
	size := fs.Int64("size-bytes", 0, "stored model size for fit estimate")
	confirm := fs.Bool("confirm", false, "confirm download or deletion")
	timeout := 15 * time.Second
	if action == "pull" {
		timeout = 30 * time.Minute
	}
	if action == "load" {
		timeout = 5 * time.Minute
	}
	duration := fs.Duration("timeout", timeout, "operation timeout")
	// Accepted for compatibility with global CLI conventions; runtime uses no gateway config.
	fs.String("config", "", "unused by runtime (endpoint is explicit)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *duration <= 0 {
		return errors.New("unexpected arguments or invalid timeout")
	}
	mutation := action == "pull" || action == "load" || action == "unload" || action == "delete"
	if mutation != (*name != "") {
		return errors.New("-model is required only for model lifecycle actions")
	}
	if (action == "pull" || action == "delete") && !*confirm {
		return errors.New("explicit -confirm required")
	}
	if action != "fit" && *size != 0 {
		return errors.New("-size-bytes is only for fit")
	}
	if action == "fit" && (*size <= 0 || *size > 1<<60) {
		return errors.New("fit requires a positive -size-bytes")
	}
	if action == "hardware" || action == "fit" {
		ctx, cancel := context.WithTimeout(ctx, *duration)
		defer cancel()
		h := hardware.Probe(ctx)
		if action == "hardware" {
			return json.NewEncoder(out).Encode(h)
		}
		return json.NewEncoder(out).Encode(hardware.Estimate(h, *size))
	}
	client, err := localruntime.New(*endpoint)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	enc := json.NewEncoder(out)
	switch action {
	case "status":
		version, err := client.Version(ctx)
		if err != nil {
			return err
		}
		return enc.Encode(map[string]any{"runtime": "ollama", "version": version, "os": runtime.GOOS, "architecture": runtime.GOARCH, "logical_cpus": runtime.NumCPU(), "offline_verified": false})
	case "list", "running":
		models, err := client.Inventory(ctx, action == "running")
		if err != nil {
			return err
		}
		return enc.Encode(models)
	case "pull":
		fmt.Fprintln(errOut, "Ollama may download model data using the network; review the model license and disk requirements.")
		return client.Pull(ctx, *name, func(p localruntime.Progress) error { return enc.Encode(p) })
	case "load", "unload":
		err = client.SetLoaded(ctx, *name, action == "load")
	case "delete":
		err = client.Delete(ctx, *name)
	}
	if err != nil {
		return err
	}
	return enc.Encode(map[string]any{"action": action, "model": *name, "success": true})
}
