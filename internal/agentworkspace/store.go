// Package agentworkspace stores operator-managed profiles and stage checkpoints.
package agentworkspace

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/example/archway/internal/filelock"
)

const filename = "agents.v1.enc"
const maxRecord = 2 << 20
const aad = "archway-agent-workspace-v1:agents.v1.enc"

type Store struct {
	dir    string
	aead   cipher.AEAD
	lock   *os.File
	state  state
	failed bool
}
type state struct {
	Version   int                 `json:"version"`
	Profiles  map[string]Profile  `json:"profiles"`
	Workflows map[string]Workflow `json:"workflows"`
	Jobs      map[string]Job      `json:"jobs"`
}

func NewKey() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}
func Open(dir, key string, init bool) (*Store, error) {
	if dir == "" {
		return nil, errors.New("explicit agent workspace required")
	}
	b, err := hex.DecodeString(key)
	if err != nil || len(b) != 32 {
		return nil, errors.New("ARCHWAY_AGENT_WORKSPACE_KEY must be 64 hex digits")
	}
	block, err := aes.NewCipher(b)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if init {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || (os.PathSeparator == '/' && st.Mode().Perm()&0077 != 0) {
		return nil, errors.New("workspace must be a private non-symlink directory")
	}
	path := filepath.Join(dir, filename)
	if _, err = os.Lstat(path); err != nil {
		if !init || !os.IsNotExist(err) {
			return nil, err
		}
		if err = emptyDir(dir); err != nil {
			return nil, err
		}
	}
	lp := filepath.Join(dir, ".lock")
	if st, e := os.Lstat(lp); e == nil && !st.Mode().IsRegular() {
		return nil, errors.New("invalid workspace lock")
	} else if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	lock, err := filelock.Acquire(lp, 2*time.Second)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, aead: aead, lock: lock}
	if err = s.load(); err != nil {
		if init && os.IsNotExist(err) {
			if err = emptyDir(dir); err == nil {
				s.state = state{Version: 1, Profiles: map[string]Profile{}, Workflows: map[string]Workflow{}, Jobs: map[string]Job{}}
				err = s.save()
			}
		}
		if err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}
func emptyDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(2)
	if err != nil && err != io.EOF {
		return err
	}
	for _, e := range entries {
		if e.Name() != ".lock" {
			return errors.New("refusing to initialize nonempty agent workspace")
		}
	}
	return nil
}
func (s *Store) Close() error { return s.lock.Close() }
func boundedRead(path string, max int64) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > max {
		return nil, errors.New("expected bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, before) {
		return nil, errors.New("file changed while opening")
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("file exceeds bound")
	}
	return b, nil
}
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid workspace JSON")
	}
	return nil
}
func ReadJSON(path string, v any) error {
	b, err := boundedRead(path, 64<<10)
	if err != nil {
		return err
	}
	return strict(b, v)
}
func (s *Store) load() error {
	b, err := boundedRead(filepath.Join(s.dir, filename), maxRecord)
	if err != nil {
		return err
	}
	n := s.aead.NonceSize()
	if len(b) < n+s.aead.Overhead() {
		return errors.New("invalid encrypted workspace")
	}
	p, err := s.aead.Open(nil, b[:n], b[n:], []byte(aad))
	if err != nil {
		return errors.New("workspace authentication failed; wrong key or corrupted data")
	}
	if err = strict(p, &s.state); err != nil {
		return err
	}
	if s.state.Version != 1 || s.state.Profiles == nil || s.state.Workflows == nil || s.state.Jobs == nil || len(s.state.Profiles) > 16 || len(s.state.Workflows) > 16 || len(s.state.Jobs) > 32 {
		return errors.New("invalid workspace state")
	}
	return nil
}
func (s *Store) save() (err error) {
	if s.failed {
		return errors.New("workspace write previously failed; close and reopen")
	}
	defer func() {
		if err != nil {
			s.failed = true
		}
	}()
	p, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	n := make([]byte, s.aead.NonceSize())
	if _, err = rand.Read(n); err != nil {
		return err
	}
	b := s.aead.Seal(n, n, p, []byte(aad))
	if len(b) > maxRecord {
		return errors.New("encrypted workspace exceeds 2 MiB limit")
	}
	f, err := os.CreateTemp(s.dir, ".encrypted-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	path := filepath.Join(s.dir, filename)
	if st, e := os.Lstat(path); e == nil && !st.Mode().IsRegular() {
		return errors.New("invalid workspace record")
	} else if e != nil && !os.IsNotExist(e) {
		return e
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return filelock.SyncDirectory(s.dir)
}
