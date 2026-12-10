// Package managed stores providers and combos edited from the admin UI.
// Provider API keys are encrypted at rest with AES-256-GCM under a master key
// that lives only in the environment (ARCHWAY_MASTER_KEY), never on disk.
package managed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// NewMasterKey returns a fresh random key, base64 encoded, for `archway keygen`.
func NewMasterKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// ParseMasterKey decodes ARCHWAY_MASTER_KEY. An empty string means "no key".
func ParseMasterKey(s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil || len(b) != 32 {
		return nil, errors.New("ARCHWAY_MASTER_KEY must be 32 random bytes, base64 encoded (run: archway keygen)")
	}
	return b, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("master key must be 32 bytes")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Encrypt returns base64(nonce || ciphertext). aad binds the ciphertext to its
// owner (the provider name), so blobs cannot be swapped between providers.
func Encrypt(key []byte, plaintext, aad string) (string, error) {
	g, err := gcm(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, []byte(plaintext), []byte(aad))), nil
}

func Decrypt(key []byte, blob, aad string) (string, error) {
	g, err := gcm(key)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(blob)
	if err != nil || len(raw) < g.NonceSize() {
		return "", errors.New("corrupt key blob")
	}
	pt, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], []byte(aad))
	if err != nil {
		return "", fmt.Errorf("cannot decrypt (wrong ARCHWAY_MASTER_KEY or tampered file)")
	}
	return string(pt), nil
}
