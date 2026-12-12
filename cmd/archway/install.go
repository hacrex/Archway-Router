package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/example/archway/internal/managed"
)

// version is set at release time: -ldflags "-X main.version=v0.9.0".
var version = "dev"

// userDir is where "archway setup" keeps config, secrets and state:
// ~/.config/archway on Linux, ~/Library/Application Support/archway on macOS,
// %AppData%\archway on Windows.
func userDir() (string, error) {
	if d := os.Getenv("ARCHWAY_HOME"); d != "" {
		return filepath.Abs(d)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "archway"), nil
}

// resolveConfigPath picks the config file. An explicit -config wins, then
// ARCHWAY_CONFIG, then ./config.json when it exists (source checkouts and
// Docker), then the per-user directory created by "archway setup".
func resolveConfigPath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if p := os.Getenv("ARCHWAY_CONFIG"); p != "" {
		return p
	}
	if _, err := os.Stat("config.json"); err == nil {
		return "config.json"
	}
	if d, err := userDir(); err == nil {
		if p := filepath.Join(d, "config.json"); fileExists(p) {
			return p
		}
	}
	return "config.json"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// loadEnvFile reads KEY=VALUE lines from archway.env next to the config file.
// Variables already set in the environment win, so Docker and CI still work.
func loadEnvFile(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if k != "" && os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func randomToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---- setup ----

type setupResult struct {
	Dir, Config, EnvFile string
	Created              []string
}

// setup creates the per-user directory with a config, a private env file with
// a fresh admin token and master key, and a state directory. It never
// overwrites a file that exists, so running it again is safe.
func setup(dir string) (*setupResult, error) {
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		return nil, err
	}
	res := &setupResult{Dir: dir, Config: filepath.Join(dir, "config.json"), EnvFile: filepath.Join(dir, "archway.env")}
	if !fileExists(res.Config) {
		cfg := map[string]any{"listen": "127.0.0.1:8787", "data_dir": filepath.Join(dir, "data")}
		b, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(res.Config, append(b, '\n'), 0o600); err != nil {
			return nil, err
		}
		res.Created = append(res.Created, res.Config)
	}
	if !fileExists(res.EnvFile) {
		body := "# Archway secrets. Keep this file private; it is read when archway starts.\n" +
			"ARCHWAY_ADMIN_TOKEN=" + randomToken() + "\n" +
			"ARCHWAY_MASTER_KEY=" + managed.NewMasterKey() + "\n"
		if err := os.WriteFile(res.EnvFile, []byte(body), 0o600); err != nil {
			return nil, err
		}
		res.Created = append(res.Created, res.EnvFile)
	}
	return res, nil
}

func setupCmd(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	dirFlag := fs.String("dir", "", "directory to use (default: your user config directory)")
	fs.Parse(args)
	dir := *dirFlag
	if dir == "" {
		d, err := userDir()
		if err != nil {
			return err
		}
		dir = d
	}
	res, err := setup(dir)
	if err != nil {
		return err
	}
	if len(res.Created) == 0 {
		fmt.Println("Already set up in", res.Dir, "(nothing changed).")
	} else {
		fmt.Println("Set up in", res.Dir)
		for _, c := range res.Created {
			fmt.Println("  created", c)
		}
	}
	fmt.Println()
	fmt.Println("Next:")
	fmt.Println("  1. archway serve              (or: archway service install, to start at login)")
	fmt.Println("  2. open http://127.0.0.1:8787/admin/ and sign in with ARCHWAY_ADMIN_TOKEN from", res.EnvFile)
	fmt.Println("  3. add a provider and a client key in the UI, then see the Connect page")
	return nil
}

// ---- service files (pure functions, tested) ----

func systemdUnit(exe, cfg string) string {
	q := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s) + `"`
	}
	return "[Unit]\nDescription=Archway LLM router\nAfter=network-online.target\nWants=network-online.target\n\n" +
		"[Service]\nExecStart=" + q(exe) + " serve -config " + q(cfg) + "\nRestart=on-failure\nRestartSec=3\n" +
		"NoNewPrivileges=true\n\n[Install]\nWantedBy=default.target\n"
}

func launchdPlist(exe, cfg, logPath string) string {
	e := html.EscapeString
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.archway.gateway</string>
  <key>ProgramArguments</key>
  <array><string>` + e(exe) + `</string><string>serve</string><string>-config</string><string>` + e(cfg) + `</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>` + e(logPath) + `</string>
  <key>StandardErrorPath</key><string>` + e(logPath) + `</string>
</dict>
</plist>
`
}

func schtasksCreateArgs(exe, cfg string) []string {
	return []string{"/Create", "/TN", "Archway", "/SC", "ONLOGON", "/RL", "LIMITED", "/F",
		"/TR", `"` + exe + `" serve -config "` + cfg + `"`}
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func serviceCmd(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: archway service install|uninstall|status")
	}
	fs := flag.NewFlagSet("service "+args[0], flag.ExitOnError)
	configFlag := fs.String("config", "", "config file")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	cfg := resolveConfigPath(*configFlag)
	dir := filepath.Dir(cfg)
	home, _ := os.UserHomeDir()

	switch args[0] {
	case "install":
		if !fileExists(cfg) {
			return errors.New("not set up yet: run `archway setup` first")
		}
		switch runtime.GOOS {
		case "linux":
			unitDir := filepath.Join(home, ".config", "systemd", "user")
			if err := os.MkdirAll(unitDir, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(unitDir, "archway.service"), []byte(systemdUnit(exe, cfg)), 0o644); err != nil {
				return err
			}
			if _, err := exec.LookPath("systemctl"); err != nil {
				fmt.Println("Wrote the unit file, but systemctl was not found. Start archway with your init system.")
				return nil
			}
			if err := run("systemctl", "--user", "daemon-reload"); err != nil {
				return err
			}
			if err := run("systemctl", "--user", "enable", "--now", "archway"); err != nil {
				return err
			}
			fmt.Println("Installed and started (systemd user service). Logs: journalctl --user -u archway -f")
			fmt.Println("To keep it running when you are logged out: loginctl enable-linger $USER")
		case "darwin":
			agents := filepath.Join(home, "Library", "LaunchAgents")
			if err := os.MkdirAll(agents, 0o755); err != nil {
				return err
			}
			plist := filepath.Join(agents, "dev.archway.gateway.plist")
			if err := os.WriteFile(plist, []byte(launchdPlist(exe, cfg, filepath.Join(dir, "archway.log"))), 0o644); err != nil {
				return err
			}
			_ = run("launchctl", "unload", plist) // ignore: may not be loaded yet
			if err := run("launchctl", "load", "-w", plist); err != nil {
				return err
			}
			fmt.Println("Installed and started (launchd agent). Log:", filepath.Join(dir, "archway.log"))
		case "windows":
			if err := run("schtasks", schtasksCreateArgs(exe, cfg)...); err != nil {
				return err
			}
			if err := run("schtasks", "/Run", "/TN", "Archway"); err != nil {
				return err
			}
			fmt.Println("Installed and started (Task Scheduler task \"Archway\", runs at logon).")
		default:
			return fmt.Errorf("service install is not supported on %s", runtime.GOOS)
		}
		fmt.Println("Admin UI: http://127.0.0.1:8787/admin/")
	case "uninstall":
		switch runtime.GOOS {
		case "linux":
			_ = run("systemctl", "--user", "disable", "--now", "archway")
			_ = os.Remove(filepath.Join(home, ".config", "systemd", "user", "archway.service"))
			_ = run("systemctl", "--user", "daemon-reload")
		case "darwin":
			plist := filepath.Join(home, "Library", "LaunchAgents", "dev.archway.gateway.plist")
			_ = run("launchctl", "unload", plist)
			_ = os.Remove(plist)
		case "windows":
			_ = run("schtasks", "/End", "/TN", "Archway")
			if err := run("schtasks", "/Delete", "/TN", "Archway", "/F"); err != nil {
				return err
			}
		}
		fmt.Println("Service removed. Your config and data are untouched in", dir)
	case "status":
		switch runtime.GOOS {
		case "linux":
			return run("systemctl", "--user", "status", "archway", "--no-pager")
		case "darwin":
			return run("launchctl", "list", "dev.archway.gateway")
		case "windows":
			return run("schtasks", "/Query", "/TN", "Archway")
		}
	default:
		return errors.New("usage: archway service install|uninstall|status")
	}
	return nil
}
