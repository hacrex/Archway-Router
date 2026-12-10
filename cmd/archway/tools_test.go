package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example/archway/internal/config"
)

func tarGz(name string, data []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg})
	tw.Write(data)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipOf(name string, data []byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name)
	w.Write(data)
	zw.Close()
	return buf.Bytes()
}

func release(t *testing.T, asset string, archive []byte, sha string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			w.Write([]byte(sha + "  " + asset + "\n"))
		case "/" + asset:
			w.Write(archive)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestSelfUpdateReplacesVerifiesAndDetectsCurrent(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "archway")
	os.WriteFile(exe, []byte("old binary"), 0o755)
	arc := tarGz("archway", []byte("new binary"))
	s := release(t, "archway_linux_amd64.tar.gz", arc, sum(arc))

	if res, err := selfUpdate(s.URL, "linux", "amd64", exe); err != nil || res != "updated" {
		t.Fatalf("update: %q %v", res, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new binary" {
		t.Fatalf("binary not replaced: %q", b)
	}
	if res, err := selfUpdate(s.URL, "linux", "amd64", exe); err != nil || res != "current" {
		t.Fatalf("second run should be current: %q %v", res, err)
	}
	if _, err := os.Stat(exe + ".new"); err == nil {
		t.Fatal("temp file left behind")
	}
}

func TestSelfUpdateRefusesBadChecksum(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "archway")
	os.WriteFile(exe, []byte("old binary"), 0o755)
	arc := tarGz("archway", []byte("evil"))
	s := release(t, "archway_linux_amd64.tar.gz", arc, strings.Repeat("0", 64))
	if _, err := selfUpdate(s.URL, "linux", "amd64", exe); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("want checksum error, got %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old binary" {
		t.Fatal("a rejected update must leave the binary alone")
	}
}

func TestSelfUpdateWindowsZip(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "archway.exe")
	os.WriteFile(exe, []byte("old"), 0o755)
	arc := zipOf("archway.exe", []byte("new exe"))
	s := release(t, "archway_windows_amd64.zip", arc, sum(arc))
	if res, err := selfUpdate(s.URL, "windows", "amd64", exe); err != nil || res != "updated" {
		t.Fatalf("%q %v", res, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new exe" {
		t.Fatalf("got %q", b)
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "old" {
		t.Fatal("previous exe should be kept as .old on Windows")
	}
}

func TestLaunchEnvPerClient(t *testing.T) {
	env, args, bin, err := launchEnv("claude", "http://127.0.0.1:8787", "lr-k", "hermes")
	if err != nil || bin != "claude" || len(args) != 0 {
		t.Fatal(err, bin, args)
	}
	joined := strings.Join(env, " ")
	for _, w := range []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:8787", "ANTHROPIC_AUTH_TOKEN=lr-k", "ANTHROPIC_DEFAULT_SONNET_MODEL=hermes"} {
		if !strings.Contains(joined, w) {
			t.Fatalf("missing %s in %s", w, joined)
		}
	}
	env, args, _, _ = launchEnv("aider", "http://h:1", "lr-k", "fast")
	if strings.Join(args, " ") != "--model openai/fast" || !strings.Contains(strings.Join(env, " "), "OPENAI_API_BASE=http://h:1/v1") {
		t.Fatalf("aider: %v %v", env, args)
	}
	if _, _, _, err := launchEnv("vim", "", "", ""); err == nil {
		t.Fatal("unknown client must error")
	}
}

func TestDoctorFlagsProblemsAndPassesAFreshSetup(t *testing.T) {
	dir := t.TempDir()
	res, err := setup(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(res.Config)
	cfg.Listen = "127.0.0.1:0" // any free port
	env := map[string]string{}
	_ = loadEnvFile(res.EnvFile)
	get := func(k string) string { return os.Getenv(k) }
	t.Setenv("ARCHWAY_ADMIN_TOKEN", "")
	t.Setenv("ARCHWAY_MASTER_KEY", "")
	_ = loadEnvFile(res.EnvFile)
	_ = env

	levels := map[string]string{}
	for _, c := range doctorChecks(res.Config, cfg, nil, get) {
		levels[c.Name] = c.Level
	}
	if levels["admin UI"] != "ok" || levels["key storage"] != "ok" || levels["data directory"] != "ok" {
		t.Fatalf("fresh setup should pass: %v", levels)
	}
	if levels["client keys"] != "warn" || levels["providers"] != "warn" {
		t.Fatalf("empty setup should warn about keys and providers: %v", levels)
	}

	short := func(k string) string {
		if k == "ARCHWAY_ADMIN_TOKEN" {
			return "short"
		}
		return get(k)
	}
	for _, c := range doctorChecks(res.Config, cfg, nil, short) {
		if c.Name == "admin UI" && c.Level != "fail" {
			t.Fatalf("short token must fail: %+v", c)
		}
	}
	missing := doctorChecks("nope.json", nil, os.ErrNotExist, get)
	if len(missing) != 1 || missing[0].Level != "fail" || !strings.Contains(missing[0].Hint, "setup") {
		t.Fatalf("missing config: %+v", missing)
	}
}
