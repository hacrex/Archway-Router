package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// repo is the GitHub repository that publishes releases. Release builds set it:
// -ldflags "-X main.repo=owner/archway". ARCHWAY_REPO overrides it.
var repo = ""

func fetch(url string, limit int64) ([]byte, error) {
	c := http.Client{Timeout: 5 * time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// extractBinary pulls the archway executable out of a release archive.
func extractBinary(archive []byte, windows bool) ([]byte, error) {
	if windows {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == "archway.exe" {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 200<<20))
			}
		}
		return nil, errors.New("archway.exe not found in the archive")
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errors.New("archway not found in the archive")
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(h.Name) == "archway" && h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}

// selfUpdate downloads the release for this platform from base, verifies it
// against checksums.txt, and replaces the executable at exe. It returns
// "current" when exe already matches the release.
func selfUpdate(base, goos, goarch, exe string) (string, error) {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	asset := fmt.Sprintf("archway_%s_%s%s", goos, goarch, ext)
	sums, err := fetch(base+"/checksums.txt", 1<<20)
	if err != nil {
		return "", err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == asset {
			want = f[0]
		}
	}
	if want == "" {
		return "", fmt.Errorf("no checksum listed for %s", asset)
	}
	archive, err := fetch(base+"/"+asset, 200<<20)
	if err != nil {
		return "", err
	}
	if sum(archive) != want {
		return "", errors.New("checksum mismatch, refusing to update")
	}
	bin, err := extractBinary(archive, goos == "windows")
	if err != nil {
		return "", err
	}
	if cur, err := os.ReadFile(exe); err == nil && sum(cur) == sum(bin) {
		return "current", nil
	}
	next := exe + ".new"
	if err := os.WriteFile(next, bin, 0o755); err != nil {
		return "", err
	}
	if goos == "windows" { // a running .exe cannot be overwritten, but it can be renamed
		old := exe + ".old"
		os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			os.Remove(next)
			return "", err
		}
		if err := os.Rename(next, exe); err != nil {
			// Put the previous binary back, or the install is left with nothing to run.
			if rerr := os.Rename(old, exe); rerr != nil {
				return "", fmt.Errorf("replace failed (%v) and the previous binary could not be restored (%v); it is at %s", err, rerr, old)
			}
			os.Remove(next)
			return "", err
		}
		return "updated", nil
	}
	if err := os.Rename(next, exe); err != nil {
		os.Remove(next)
		return "", err
	}
	return "updated", nil
}

func updateCmd(args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	ver := fs.String("version", "latest", "release tag, for example v0.9.0")
	fs.Parse(args)
	base := os.Getenv("ARCHWAY_UPDATE_BASE")
	if base == "" {
		r := os.Getenv("ARCHWAY_REPO")
		if r == "" {
			r = repo
		}
		if r == "" {
			return errors.New("this build does not know where releases live: set ARCHWAY_REPO=owner/repo")
		}
		if *ver == "latest" {
			base = "https://github.com/" + r + "/releases/latest/download"
		} else {
			base = "https://github.com/" + r + "/releases/download/" + *ver
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	res, err := selfUpdate(base, runtime.GOOS, runtime.GOARCH, exe)
	if err != nil {
		return err
	}
	if res == "current" {
		fmt.Println("Already up to date.")
		return nil
	}
	fmt.Println("Updated. Restart Archway to use it: archway service install (re-run) or restart your service.")
	return nil
}
