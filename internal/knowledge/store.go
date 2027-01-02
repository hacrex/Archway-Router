package knowledge

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/example/archway/internal/filelock"
)

const maxDocuments = 100
const maxRecord = 6*MaxDocumentBytes + 8192
const marker = "workspace.v1"
const markerText = "archway-knowledge-v1"

// A Store holds an exclusive process lock. Use serially and close after use.
type Store struct {
	dir  string
	aead cipher.AEAD
	lock *os.File
}

func NewKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func validID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && strings.ToLower(id) == id
}
func Open(dir, key string, init bool) (*Store, error) {
	if dir == "" {
		return nil, errors.New("explicit knowledge store directory required")
	}
	b, err := hex.DecodeString(key)
	if err != nil || len(b) != 32 {
		return nil, errors.New("ARCHWAY_KNOWLEDGE_KEY must be 64 hex digits (run knowledge keygen)")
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
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || (runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0) {
		return nil, errors.New("knowledge store must be a private, non-symlink directory (0700 on Unix)")
	}
	// A read or mutation must not create a lock in an unrelated directory.
	if info, e := os.Lstat(filepath.Join(dir, marker)); e == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("invalid knowledge workspace marker")
		}
	} else if !os.IsNotExist(e) || !init {
		return nil, e
	} else {
		entries, e := (&Store{dir: dir}).entries()
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if entry.Name() != ".lock" {
				return nil, errors.New("refusing to initialize a nonempty knowledge store")
			}
		}
	}
	lockPath := filepath.Join(dir, ".lock")
	if info, e := os.Lstat(lockPath); e == nil && !info.Mode().IsRegular() {
		return nil, errors.New("invalid knowledge store lock")
	} else if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	lock, err := filelock.Acquire(lockPath, 2*time.Second)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, aead: aead, lock: lock}
	if err = s.checkMarker(init); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func (s *Store) Close() error { return s.lock.Close() }
func (s *Store) checkMarker(init bool) error {
	data, err := s.read(marker)
	if err == nil {
		if string(data) != markerText {
			return errors.New("invalid knowledge workspace version")
		}
		return nil
	}
	if !os.IsNotExist(err) || !init {
		return err
	}
	entries, err := s.entries()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != ".lock" {
			return errors.New("refusing to initialize a nonempty knowledge store")
		}
	}
	return s.write(marker, []byte(markerText))
}
func (s *Store) entries() ([]os.DirEntry, error) {
	f, err := os.Open(s.dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(513)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > 512 {
		return nil, errors.New("knowledge store entry limit exceeded")
	}
	return entries, nil
}
func (s *Store) read(name string) ([]byte, error) {
	path := filepath.Join(s.dir, name)
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxRecord {
		return nil, errors.New("invalid knowledge record")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(before, st) {
		return nil, errors.New("knowledge record changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err != nil {
		return nil, err
	}
	n := s.aead.NonceSize()
	if len(raw) < n+s.aead.Overhead() || len(raw) > maxRecord {
		return nil, errors.New("invalid knowledge record")
	}
	plain, err := s.aead.Open(nil, raw[:n], raw[n:], []byte("archway-knowledge-v1:"+name))
	if err != nil {
		return nil, errors.New("knowledge record authentication failed; wrong key or corrupted data")
	}
	return plain, nil
}
func (s *Store) write(name string, data []byte) error { return s.writeRecord(name, data, false) }
func syncStoreDir(dir string) error                   { return filelock.SyncDirectory(dir) }
func (s *Store) writeRecord(name string, data []byte, replace bool) error {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	raw := s.aead.Seal(nonce, nonce, data, []byte("archway-knowledge-v1:"+name))
	if len(raw) > maxRecord {
		return errors.New("knowledge record too large")
	}
	f, err := os.CreateTemp(s.dir, ".encrypted-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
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
	path := filepath.Join(s.dir, name)
	if st, e := os.Lstat(path); e == nil {
		if !replace || !st.Mode().IsRegular() {
			return errors.New("knowledge record already exists or is inaccessible")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return filelock.SyncDirectory(s.dir)
}
func (s *Store) ids() ([]string, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".doc") {
			id := strings.TrimSuffix(e.Name(), ".doc")
			if !validID(id) || !e.Type().IsRegular() {
				return nil, errors.New("invalid knowledge document entry")
			}
			ids = append(ids, id)
		}
	}
	if len(ids) > maxDocuments {
		return nil, errors.New("knowledge document limit exceeded")
	}
	sort.Strings(ids)
	return ids, nil
}
func (s *Store) Add(d Document) (Metadata, error) {
	if len(d.Text) > MaxDocumentBytes || !validText(d.Text) || format(d.Name) != d.Format || d.Format == "" || filepath.Base(d.Name) != d.Name || !validText(d.Name) || len(d.Name) > 255 || strings.ContainsAny(d.Name, "\r\n\t") {
		return Metadata{}, errors.New("invalid document")
	}
	ids, err := s.ids()
	if err != nil {
		return Metadata{}, err
	}
	if len(ids) >= maxDocuments {
		return Metadata{}, errors.New("knowledge store is full (100 documents)")
	}
	id := make([]byte, 16)
	if _, err = rand.Read(id); err != nil {
		return Metadata{}, err
	}
	d.ID = hex.EncodeToString(id)
	d.Size = len(d.Text)
	d.SHA256 = hash(d.Text)
	d.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	d.ChunkCount = len(Chunks(d))
	raw, err := json.Marshal(d)
	if err != nil {
		return Metadata{}, err
	}
	if err = s.write(d.ID+".doc", raw); err != nil {
		return Metadata{}, err
	}
	return d.Metadata, nil
}
func (s *Store) Get(id string) (Document, error) {
	if !validID(id) {
		return Document{}, errors.New("invalid document ID")
	}
	raw, err := s.read(id + ".doc")
	if err != nil {
		return Document{}, err
	}
	var d Document
	if err = json.Unmarshal(raw, &d); err != nil || d.ID != id || d.Size != len(d.Text) || d.Size > MaxDocumentBytes || !validText(d.Text) || d.SHA256 != hash(d.Text) || d.ChunkCount != len(Chunks(d)) || d.Format != format(d.Name) {
		return Document{}, errors.New("invalid knowledge document")
	}
	return d, nil
}
func (s *Store) List() ([]Metadata, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	out := make([]Metadata, 0, len(ids))
	for _, id := range ids {
		d, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, d.Metadata)
	}
	return out, nil
}
func (s *Store) Delete(id string) error {
	if _, err := s.Get(id); err != nil {
		return err
	}
	if err := s.removeIndex(id); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.dir, id+".doc")); err != nil {
		return err
	}
	return filelock.SyncDirectory(s.dir)
}
