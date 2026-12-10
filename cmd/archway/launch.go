package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/example/archway/internal/auth"
	"github.com/example/archway/internal/config"
)

// launchEnv returns the environment and extra arguments that point a client
// at the router. Only settings the client documents are used.
func launchEnv(client, url, key, model string) (env, args []string, bin string, err error) {
	switch client {
	case "claude":
		return []string{"ANTHROPIC_BASE_URL=" + url, "ANTHROPIC_AUTH_TOKEN=" + key, "ANTHROPIC_MODEL=" + model,
			"ANTHROPIC_DEFAULT_OPUS_MODEL=" + model, "ANTHROPIC_DEFAULT_SONNET_MODEL=" + model,
			"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model, "ANTHROPIC_SMALL_FAST_MODEL=" + model}, nil, "claude", nil
	case "aider":
		return []string{"OPENAI_API_BASE=" + url + "/v1", "OPENAI_API_KEY=" + key}, []string{"--model", "openai/" + model}, "aider", nil
	case "codex", "hermes", "opencode":
		// These read the standard OpenAI variables; pick the model name inside the client.
		return []string{"OPENAI_BASE_URL=" + url + "/v1", "OPENAI_API_BASE=" + url + "/v1", "OPENAI_API_KEY=" + key}, nil, client, nil
	}
	return nil, nil, "", fmt.Errorf("unknown client %q (try: claude, aider, codex, hermes, opencode)", client)
}

// exitCode is returned when the client exits non-zero; main passes it on silently.
type exitCode int

func (c exitCode) Error() string { return fmt.Sprintf("exit status %d", int(c)) }

func healthy(url string) bool {
	c := http.Client{Timeout: 600 * time.Millisecond}
	resp, err := c.Get(url + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// launcherKey returns the key archway launch uses, creating it on first use.
func launcherKey(cfg *config.Config) (string, error) {
	p := filepath.Join(cfg.DataDir, "launch.key")
	if b, err := os.ReadFile(p); err == nil && strings.HasPrefix(strings.TrimSpace(string(b)), "lr-") {
		return strings.TrimSpace(string(b)), nil
	}
	ks, err := auth.Open(cfg.DataDir)
	if err != nil {
		return "", err
	}
	tok, _, err := ks.Create("launcher", nil)
	if err != nil {
		return "", err
	}
	return tok, os.WriteFile(p, []byte(tok+"\n"), 0o600)
}

func launchCmd(args []string) error {
	fs := flag.NewFlagSet("launch", flag.ExitOnError)
	model := fs.String("model", "", "model or combo to use (default: your first combo, else auto)")
	path := fs.String("config", "", "config file")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: archway launch [-model NAME] claude|aider|codex|hermes|opencode [client args...]")
	}
	client, rest := args[0], args[1:]
	fs.Parse(rest)
	rest = fs.Args()

	p := resolveConfigPath(*path)
	if err := loadEnvFile(filepath.Join(filepath.Dir(p), "archway.env")); err != nil {
		return err
	}
	base, err := config.Load(p)
	if err != nil {
		return fmt.Errorf("%w (run `archway setup` first)", err)
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	m := *model
	if m == "" {
		m = "auto"
		if len(cfg.Combos) > 0 {
			m = cfg.Combos[0].Name
		}
	}
	url := "http://" + dialAddr(cfg.Listen)
	key, err := launcherKey(cfg)
	if err != nil {
		return err
	}
	env, extra, bin, err := launchEnv(client, url, key, m)
	if err != nil {
		return err
	}
	clientPath, err := exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("%s is not installed or not on your PATH", bin)
	}

	if !healthy(url) {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		srv := exec.Command(exe, "serve", "-config", p)
		if logf, err := os.OpenFile(filepath.Join(cfg.DataDir, "launch-server.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			srv.Stdout, srv.Stderr = logf, logf
			defer logf.Close()
		}
		detach(srv) // Ctrl-C in the client must not stop the router first
		if err := srv.Start(); err != nil {
			return err
		}
		defer srv.Process.Kill()
		for i := 0; i < 40 && !healthy(url); i++ {
			time.Sleep(200 * time.Millisecond)
		}
		if !healthy(url) {
			return fmt.Errorf("the router did not start; see %s", filepath.Join(cfg.DataDir, "launch-server.log"))
		}
		fmt.Fprintln(os.Stderr, "archway: started the router for this session")
	}
	fmt.Fprintf(os.Stderr, "archway: %s -> %s (model %s)\n", client, url, m)

	cmd := exec.Command(clientPath, append(extra, rest...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return exitCode(ee.ExitCode()) // returned, not os.Exit, so the router started above is stopped first
		}
		return err
	}
	return nil
}
