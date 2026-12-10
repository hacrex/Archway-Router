package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/managed"
)

func TestSetupCreatesWorkingPrivateFilesAndIsIdempotent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my archway")
	res, err := setup(dir)
	if err != nil || len(res.Created) != 2 {
		t.Fatalf("setup: %v %+v", err, res)
	}
	cfg, err := config.Load(res.Config)
	if err != nil {
		t.Fatalf("generated config does not load: %v", err)
	}
	if cfg.Listen != "127.0.0.1:8787" {
		t.Fatalf("must bind loopback by default, got %q", cfg.Listen)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{res.Config, res.EnvFile} {
			if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v, want 0600", p, fi.Mode().Perm())
			}
		}
	}
	// The env file carries a usable master key and an admin token that passes the length rule.
	t.Setenv("ARCHWAY_ADMIN_TOKEN", "")
	t.Setenv("ARCHWAY_MASTER_KEY", "")
	if err := loadEnvFile(res.EnvFile); err != nil {
		t.Fatal(err)
	}
	if len(os.Getenv("ARCHWAY_ADMIN_TOKEN")) < 16 {
		t.Fatal("admin token too short")
	}
	if _, err := managed.ParseMasterKey(os.Getenv("ARCHWAY_MASTER_KEY")); err != nil {
		t.Fatalf("master key unusable: %v", err)
	}
	before, _ := os.ReadFile(res.EnvFile)
	res2, err := setup(dir)
	if err != nil || len(res2.Created) != 0 {
		t.Fatalf("second run must change nothing: %v %+v", err, res2)
	}
	if after, _ := os.ReadFile(res.EnvFile); string(after) != string(before) {
		t.Fatal("re-running setup rotated the secrets")
	}
}

func TestEnvFileDoesNotOverrideRealEnvironment(t *testing.T) {
	p := filepath.Join(t.TempDir(), "archway.env")
	os.WriteFile(p, []byte("# c\nexport A_ONE=1\nA_TWO=\"two words\"\nA_THREE='3'\nA_KEEP=file\nbroken line\n"), 0o600)
	t.Setenv("A_KEEP", "real")
	for _, k := range []string{"A_ONE", "A_TWO", "A_THREE"} {
		t.Setenv(k, "")
	}
	if err := loadEnvFile(p); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("A_ONE") != "1" || os.Getenv("A_TWO") != "two words" || os.Getenv("A_THREE") != "3" || os.Getenv("A_KEEP") != "real" {
		t.Fatalf("got %q %q %q %q", os.Getenv("A_ONE"), os.Getenv("A_TWO"), os.Getenv("A_THREE"), os.Getenv("A_KEEP"))
	}
	if err := loadEnvFile(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatalf("missing env file must be fine: %v", err)
	}
}

func TestConfigPathPrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ARCHWAY_HOME", home)
	t.Setenv("ARCHWAY_CONFIG", "")
	work := t.TempDir()
	old, _ := os.Getwd()
	os.Chdir(work)
	defer os.Chdir(old)

	if got := resolveConfigPath(""); got != "config.json" {
		t.Fatalf("nothing set up: %q", got)
	}
	os.WriteFile(filepath.Join(home, "config.json"), []byte("{}"), 0o600)
	if got := resolveConfigPath(""); got != filepath.Join(home, "config.json") {
		t.Fatalf("user dir: %q", got)
	}
	os.WriteFile("config.json", []byte("{}"), 0o600)
	if got := resolveConfigPath(""); got != "config.json" {
		t.Fatalf("local file beats user dir: %q", got)
	}
	t.Setenv("ARCHWAY_CONFIG", "/etc/a.json")
	if got := resolveConfigPath(""); got != "/etc/a.json" {
		t.Fatalf("env: %q", got)
	}
	if got := resolveConfigPath("/x.json"); got != "/x.json" {
		t.Fatalf("flag wins: %q", got)
	}
}

func TestServiceFilesQuoteAndEscape(t *testing.T) {
	u := systemdUnit(`/home/a b/archway`, `/home/a b/50%/config.json`)
	for _, want := range []string{`ExecStart="/home/a b/archway" serve -config "/home/a b/50%%/config.json"`, "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(u, want) {
			t.Fatalf("unit missing %q:\n%s", want, u)
		}
	}
	p := launchdPlist("/Applications/A&B/archway", "/c.json", "/l.log")
	if !strings.Contains(p, "A&amp;B") || !strings.Contains(p, "<key>KeepAlive</key><true/>") || strings.Contains(p, "A&B") {
		t.Fatalf("plist not escaped:\n%s", p)
	}
	a := schtasksCreateArgs(`C:\Program Files\archway.exe`, `C:\Users\me\AppData\archway\config.json`)
	if a[len(a)-1] != `"C:\Program Files\archway.exe" serve -config "C:\Users\me\AppData\archway\config.json"` {
		t.Fatalf("schtasks command: %v", a)
	}
}
