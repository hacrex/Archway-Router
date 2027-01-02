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

	"github.com/example/archway/internal/gguf"
	"github.com/example/archway/internal/hardware"
	"github.com/example/archway/internal/localruntime"
)

const runtimeUsage = `archway runtime <status|hardware|fit|list|running|pull|load|unload|delete|scan|inspect|hash|verify> [flags]
  -runtime KIND  ollama (default), llamacpp, lmstudio
  -endpoint URL  numeric HTTP loopback origin (default depends on runtime)
  -file PATH     local regular file (GGUF for inspect)
  -directory DIR local directory for non-recursive GGUF scan
  -sha256 HEX    trusted expected digest for verify
  -model NAME    required for pull, load, unload and delete
  -size-bytes N  stored model bytes (required for fit)
  -confirm       required for pull (network/disk use) and delete (destructive)
  -timeout D     operation timeout (default 15s; pull/hash/verify 30m, load 5m)
Output is JSON; pull progress is newline-delimited JSON.
Existing local servers only. Ollama supports lifecycle operations; compatible
servers expose read-only discovery. No runtime is installed or started.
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
	case "status", "hardware", "fit", "list", "running", "pull", "load", "unload", "delete", "scan", "inspect", "hash", "verify":
	default:
		return errors.New("unknown runtime action")
	}
	fs := flag.NewFlagSet("runtime "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	kind := fs.String("runtime", localruntime.Ollama, "runtime kind")
	endpoint := fs.String("endpoint", "", "loopback runtime endpoint")
	file := fs.String("file", "", "local regular file (GGUF for inspect)")
	directory := fs.String("directory", "", "GGUF directory")
	checksum := fs.String("sha256", "", "trusted expected SHA-256")
	name := fs.String("model", "", "model identifier")
	size := fs.Int64("size-bytes", 0, "stored model size for fit estimate")
	confirm := fs.Bool("confirm", false, "confirm download or deletion")
	timeout := 15 * time.Second
	if action == "hash" || action == "verify" {
		timeout = 30 * time.Minute
	}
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
	fileAction := action == "inspect" || action == "hash" || action == "verify"
	if fileAction != (*file != "") || (action == "scan") != (*directory != "") || (action == "verify") != (*checksum != "") {
		return errors.New("file, directory or expected checksum missing or not applicable")
	}
	if fileAction || action == "scan" {
		if *name != "" || *size != 0 || *confirm || *endpoint != "" || *kind != localruntime.Ollama {
			return errors.New("runtime flags not applicable to local file commands")
		}
		ctx, cancel := context.WithTimeout(ctx, *duration)
		defer cancel()
		enc := json.NewEncoder(out)
		switch action {
		case "scan":
			v, err := gguf.Scan(ctx, *directory)
			if err != nil {
				return err
			}
			return enc.Encode(v)
		case "inspect":
			v, err := gguf.Inspect(ctx, *file)
			if err != nil {
				return err
			}
			return enc.Encode(v)
		default:
			v, err := gguf.Hash(ctx, *file, *checksum)
			if err == nil || errors.Is(err, gguf.ErrMismatch) {
				if e := enc.Encode(v); e != nil {
					return e
				}
			}
			return err
		}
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
	adapter, err := localruntime.Open(*kind, *endpoint, os.Getenv("ARCHWAY_RUNTIME_API_TOKEN"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *duration)
	defer cancel()
	enc := json.NewEncoder(out)
	if *kind != localruntime.Ollama {
		if mutation {
			return localruntime.ErrUnsupported
		}
		view := adapter.Inspect(ctx)
		if view.State == "unavailable" {
			return errors.New("runtime unavailable or unauthorized")
		}
		switch action {
		case "status":
			return enc.Encode(view)
		case "list":
			if view.Capabilities.Catalog {
				return enc.Encode(view.Catalog)
			}
		case "running":
			if view.Capabilities.RunningKnown {
				return enc.Encode(view.Running)
			}
		}
		return localruntime.ErrUnsupported
	}
	client := adapter.(*localruntime.Client)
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
