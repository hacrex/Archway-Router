package workspace

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/example/archway/internal/filelock"
)

// The bridge stores only an authenticated ciphertext envelope. Decryption
// keys and plaintext stay in the browser. One opt-in file per workspace.
const maxHistory = 12 << 20

type envelope struct {
	Version    int    `json:"version"`
	Salt       string `json:"salt"`
	IV         string `json:"iv"`
	Ciphertext string `json:"ciphertext"`
}

func (e envelope) valid() bool {
	salt, se := base64.StdEncoding.DecodeString(e.Salt)
	iv, ie := base64.StdEncoding.DecodeString(e.IV)
	ct, ce := base64.StdEncoding.DecodeString(e.Ciphertext)
	return e.Version == 1 && se == nil && ie == nil && ce == nil && len(salt) == 16 && len(iv) == 12 && len(ct) >= 16 && len(ct) <= 8<<20
}

type historyStore struct{ path string }

func newHistory(path string) (*historyStore, error) {
	if path == "" {
		return nil, nil
	}
	p, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return nil, err
	}
	// Reject non-regular files and symlinks, including the stable lock sidecar.
	for _, name := range []string{p, p + ".lock"} {
		if fi, e := os.Lstat(name); e == nil && !fi.Mode().IsRegular() {
			return nil, errors.New("history and lock must be regular files")
		} else if e != nil && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	return &historyStore{p}, nil
}
func (s *historyStore) read() ([]byte, string, error) {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return []byte("null"), "empty", nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxHistory {
		return nil, "", errors.New("invalid history file")
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxHistory+1))
	if err != nil || len(raw) > maxHistory {
		return nil, "", errors.New("history file too large")
	}
	var e envelope
	if json.Unmarshal(raw, &e) != nil || !e.valid() {
		return nil, "", errors.New("unsupported or damaged history file")
	}
	hash := sha256.Sum256(raw)
	return raw, hex.EncodeToString(hash[:]), nil
}
func (s *historyStore) write(raw []byte) error {
	dir := filepath.Dir(s.path)
	f, err := os.CreateTemp(dir, ".archway-history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	return filelock.SyncDirectory(dir)
}
func (b *bridge) historyAPI(w http.ResponseWriter, r *http.Request) {
	if b.history == nil {
		fail(w, 404, "persistent history is disabled")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Archway-History")), []byte(b.historyToken)) != 1 {
		fail(w, 403, "open the workspace URL printed at startup")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		fail(w, 405, "method not allowed")
		return
	}
	// Parse before acquiring the process lock so a slow request cannot block readers.
	var raw []byte
	if r.Method == http.MethodPut {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			fail(w, 415, "JSON required")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHistory))
		if err != nil {
			fail(w, 413, "history exceeds size limit")
			return
		}
		var e envelope
		if json.Unmarshal(data, &e) != nil || !e.valid() {
			fail(w, 400, "invalid or unsupported encrypted history")
			return
		}
		raw, _ = json.Marshal(e)
	}
	lock, err := filelock.Acquire(b.history.path+".lock", time.Second)
	if err != nil {
		fail(w, 503, "history is busy")
		return
	}
	defer lock.Close()
	previous, rev, err := b.history.read()
	if err != nil {
		fail(w, 409, "history is damaged or unsupported; preserve the file for recovery")
		return
	}
	if r.Method == http.MethodPut {
		if r.Header.Get("If-Match") != `"`+rev+`"` {
			fail(w, 412, "history changed; unlock again before saving")
			return
		}
		if err = b.history.write(raw); err != nil {
			fail(w, 500, "history save could not be confirmed")
			return
		}
		previous = raw
		hash := sha256.Sum256(raw)
		rev = hex.EncodeToString(hash[:])
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", `"`+rev+`"`)
	w.Write(previous)
}
