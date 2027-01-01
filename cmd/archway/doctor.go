package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/discover"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/managed"
)

type finding struct{ Level, Name, Detail, Hint string } // Level: ok, info, warn, fail

func doctorChecks(cfgPath string, cfg *config.Config, cfgErr error, getenv func(string) string) []finding {
	var out []finding
	add := func(level, name, detail, hint string) { out = append(out, finding{level, name, detail, hint}) }

	if cfgErr != nil {
		add("fail", "config", cfgErr.Error(), "run `archway setup` to create one, or pass -config PATH")
		return out
	}
	add("ok", "config", cfgPath, "")

	envPath := filepath.Join(filepath.Dir(cfgPath), "archway.env")
	if fi, err := os.Stat(envPath); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		add("warn", "secrets file", envPath+" is readable by other users", "chmod 600 "+envPath)
	}

	switch tok := getenv("ARCHWAY_ADMIN_TOKEN"); {
	case tok == "":
		add("warn", "admin UI", "ARCHWAY_ADMIN_TOKEN is not set, so the admin UI is off", "run `archway setup`, or set a token of 16+ characters")
	case len(tok) < 16:
		add("fail", "admin UI", "ARCHWAY_ADMIN_TOKEN is shorter than 16 characters", "use a longer token")
	default:
		add("ok", "admin UI", "token set", "")
	}

	var mgr *managed.Manager
	switch mk := getenv("ARCHWAY_MASTER_KEY"); {
	case mk == "":
		add("warn", "key storage", "ARCHWAY_MASTER_KEY is not set, so provider keys cannot be saved from the UI", "run `archway keygen` and put the result in archway.env")
	default:
		if _, err := managed.ParseMasterKey(mk); err != nil {
			add("fail", "key storage", err.Error(), "run `archway keygen` for a valid key")
		} else {
			add("ok", "key storage", "master key valid", "")
		}
	}
	if m, err := loadAll(cfg); err != nil {
		add("fail", "UI-managed settings", err.Error(), "check ARCHWAY_MASTER_KEY is the key that encrypted them")
	} else {
		mgr = m
	}

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		add("fail", "data directory", err.Error(), "")
	} else if f, err := os.CreateTemp(cfg.DataDir, ".doctor-*"); err != nil {
		add("fail", "data directory", cfg.DataDir+" is not writable: "+err.Error(), "fix the folder permissions")
	} else {
		f.Close()
		os.Remove(f.Name())
		add("ok", "data directory", cfg.DataDir, "")
	}

	if host, _, err := net.SplitHostPort(cfg.Listen); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		add("warn", "network", "listening on all interfaces ("+cfg.Listen+")", "keep it on 127.0.0.1 unless a TLS reverse proxy is in front")
	}
	if ln, err := net.Listen("tcp", cfg.Listen); err != nil {
		c := http.Client{Timeout: 700 * time.Millisecond}
		if resp, herr := c.Get("http://" + dialAddr(cfg.Listen) + "/healthz"); herr == nil && resp.StatusCode == 200 {
			resp.Body.Close()
			add("ok", "port", cfg.Listen+": Archway is already running", "")
		} else {
			add("warn", "port", cfg.Listen+" is in use by something else", "change \"listen\" in config.json")
		}
	} else {
		ln.Close()
		add("ok", "port", cfg.Listen+" is free", "")
	}

	eff := cfg
	if mgr != nil {
		eff = mgr.Effective()
	}
	if len(eff.Providers) == 0 {
		add("warn", "providers", "none configured", "add one in the admin UI (Providers page)")
	}
	for _, p := range eff.Providers {
		if n := len(p.Keys()); n == 0 {
			add("warn", "provider "+p.Name, "no usable keys", "set "+strings.Join(p.KeyEnvs, " or ")+", or add keys in the UI")
		} else {
			add("ok", "provider "+p.Name, fmt.Sprintf("%d key(s)", n), "")
		}
	}
	if len(eff.Combos) == 0 {
		add("warn", "combos", "none configured", "create one on the Combos page; clients use its name as the model")
	}
	if ks, err := auth.Open(cfg.DataDir); err == nil {
		if list, _ := ks.List(); len(list) == 0 {
			add("warn", "client keys", "none yet, so every request is rejected", "run `archway keys create -name hermes`")
		} else {
			add("ok", "client keys", fmt.Sprintf("%d", len(list)), "")
		}
	}
	// archway launch caches a plaintext client key so it can start the router
	// without asking again. Say so, so it can be revoked deliberately.
	if p := filepath.Join(cfg.DataDir, "launch.key"); fileExists(p) {
		add("info", "launch key", p+" is a client key created by `archway launch`", "revoke it on the Client keys page if you no longer use the launcher")
	}
	return out
}

func dialAddr(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

func doctorCmd(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	live := fs.Bool("live", false, "also send one tiny request to every target (uses a little quota)")
	path := fs.String("config", "", "config file")
	fs.Parse(args)
	p := resolveConfigPath(*path)
	_ = loadEnvFile(filepath.Join(filepath.Dir(p), "archway.env"))
	cfg, cfgErr := config.Load(p)

	checks := doctorChecks(p, cfg, cfgErr, os.Getenv)
	fails := 0
	for _, c := range checks {
		mark := map[string]string{"ok": "ok  ", "info": "info", "warn": "warn", "fail": "FAIL"}[c.Level]
		fmt.Printf("%s  %-22s %s\n", mark, c.Name, c.Detail)
		if c.Hint != "" && c.Level != "ok" {
			fmt.Printf("      fix: %s\n", c.Hint)
		}
		if c.Level == "fail" {
			fails++
		}
	}
	if cfgErr == nil && cfg.NetworkPolicy != egress.CloudOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		for _, f := range discover.Detect(ctx, discover.Defaults) {
			fmt.Printf("info  %-22s %s (%d models)\n", "local "+f.Name, f.BaseURL, len(f.Models))
		}
		cancel()
	}
	if *live && cfgErr == nil {
		fmt.Println("\nLive check:")
		if err := ping([]string{"-config", p}); err != nil {
			fails++
		}
	}
	if fails > 0 {
		return fmt.Errorf("%d problem(s) need fixing", fails)
	}
	fmt.Println("\nNo blocking problems found.")
	return nil
}
