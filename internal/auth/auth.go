// Package auth manages client keys. Auth is always on: with no keys, every
// request is rejected. Only SHA-256 hashes are stored on disk.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/example/archway/internal/egress"
	"github.com/example/archway/internal/filelock"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Key struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Hash             string    `json:"hash"`
	NetworkPolicy    string    `json:"network_policy,omitempty"`
	AllowedProviders []string  `json:"allowed_providers,omitempty"`
	AllowedCombos    []string  `json:"allowed_combos,omitempty"` // empty = all
	Created          time.Time `json:"created"`
	Revoked          bool      `json:"revoked"`
}

func (k *Key) Allows(combo string) bool {
	if len(k.AllowedCombos) == 0 {
		return true
	}
	for _, c := range k.AllowedCombos {
		if c == combo {
			return true
		}
	}
	return false
}

func (k *Key) AllowsProvider(name string) bool {
	if k == nil || len(k.AllowedProviders) == 0 {
		return true
	}
	for _, p := range k.AllowedProviders {
		if p == name {
			return true
		}
	}
	return false
}
func (k *Key) ValidatePolicy() error {
	if !egress.Valid(k.NetworkPolicy) {
		return errors.New("invalid client network policy")
	}
	for _, p := range k.AllowedProviders {
		if p == "" || strings.ContainsAny(p, "/\r\n") {
			return errors.New("invalid allowed provider")
		}
	}
	return nil
}

type Keys struct {
	path  string
	mu    sync.Mutex
	mtime time.Time
	keys  []Key
}

func Open(dataDir string) (*Keys, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	k := &Keys{path: filepath.Join(dataDir, "client_keys.json")}
	return k, k.reload(true)
}

func hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// reload re-reads the file when it changed, so keys created by the CLI work
// without restarting the server. Caller must hold mu (or be the constructor).
func (k *Keys) reload(force bool) error {
	st, err := os.Stat(k.path)
	if errors.Is(err, os.ErrNotExist) {
		k.keys, k.mtime = nil, time.Time{}
		return nil
	}
	if err != nil {
		return err
	}
	if !force && st.ModTime().Equal(k.mtime) {
		return nil
	}
	b, err := os.ReadFile(k.path)
	if err != nil {
		return err
	}
	var keys []Key
	if err := json.Unmarshal(b, &keys); err != nil {
		return err
	}
	for _, key := range keys {
		if err := key.ValidatePolicy(); err != nil {
			return err
		}
	}
	k.keys, k.mtime = keys, st.ModTime()
	return nil
}

func (k *Keys) save() error {
	b, err := json.MarshalIndent(k.keys, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(k.path), ".client-keys-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp, k.path); err != nil {
		return err
	}
	if err = filelock.SyncDirectory(filepath.Dir(k.path)); err != nil {
		return err
	}
	st, err := os.Stat(k.path)
	if err == nil {
		k.mtime = st.ModTime()
	}
	return nil
}

// Create returns the plaintext token exactly once; only its hash is stored.
func (k *Keys) Create(name string, allowed []string) (string, Key, error) {
	return k.CreateScoped(name, allowed, nil, "")
}

func (k *Keys) CreateScoped(name string, allowed, providers []string, mode string) (string, Key, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	lock, err := filelock.Acquire(k.path+".lock", 5*time.Second)
	if err != nil {
		return "", Key{}, err
	}
	defer lock.Close()
	if err := k.reload(true); err != nil {
		return "", Key{}, err
	}
	token := "lr-" + randHex(24)
	key := Key{ID: randHex(4), Name: name, Hash: hash(token), AllowedCombos: allowed, AllowedProviders: providers, NetworkPolicy: mode, Created: time.Now().UTC()}
	if err := key.ValidatePolicy(); err != nil {
		return "", Key{}, err
	}
	k.keys = append(k.keys, key)
	return token, key, k.save()
}

func (k *Keys) List() ([]Key, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.reload(true); err != nil {
		return nil, err
	}
	return append([]Key(nil), k.keys...), nil
}

func (k *Keys) Revoke(id string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	lock, err := filelock.Acquire(k.path+".lock", 5*time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := k.reload(true); err != nil {
		return err
	}
	for i := range k.keys {
		if k.keys[i].ID == id {
			k.keys[i].Revoked = true
			return k.save()
		}
	}
	return errors.New("no such key id")
}

func (k *Keys) Authenticate(token string) (*Key, bool) {
	if token == "" {
		return nil, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	// A malformed or unreadable key file must not keep revoked credentials valid.
	if err := k.reload(true); err != nil {
		return nil, false
	}
	h := hash(token)
	for i := range k.keys {
		if subtle.ConstantTimeCompare([]byte(k.keys[i].Hash), []byte(h)) == 1 && !k.keys[i].Revoked {
			c := k.keys[i]
			return &c, true
		}
	}
	return nil, false
}

// TokenFromRequest reads "Authorization: Bearer ..." or "x-api-key".
func TokenFromRequest(r *http.Request) string {
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return strings.TrimSpace(r.Header.Get("x-api-key"))
}
