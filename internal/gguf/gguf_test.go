package gguf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture() []byte {
	var b bytes.Buffer
	put := func(x any) {
		if err := binary.Write(&b, binary.LittleEndian, x); err != nil {
			panic(err)
		}
	}
	str := func(x string) { put(uint64(len(x))); b.WriteString(x) }
	b.WriteString("GGUF")
	put(uint32(3))
	put(uint64(1))
	put(uint64(4))
	str("general.name")
	put(uint32(8))
	str("Synthetic")
	str("general.architecture")
	put(uint32(8))
	str("llama")
	str("llama.context_length")
	put(uint32(4))
	put(uint32(4096))
	str("tokenizer.ggml.tokens")
	put(uint32(9))
	put(uint32(8))
	put(uint64(2))
	str("a")
	str("b")
	return b.Bytes()
}
func TestInspectHashScan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.gguf")
	raw := fixture()
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	info, err := Inspect(ctx, path)
	if err != nil || info.Version != 3 || info.TensorCount != 1 || info.Metadata["general.name"] != "Synthetic" || info.Metadata["llama.context_length"] != uint32(4096) || len(info.Metadata) != 3 {
		t.Fatal(info, err)
	}
	sum := sha256.Sum256(raw)
	expected := hex.EncodeToString(sum[:])
	verified, err := Hash(ctx, path, strings.ToUpper(expected))
	if err != nil || !verified.Verified || verified.SHA256 != expected {
		t.Fatal(verified, err)
	}
	mismatch, err := Hash(ctx, path, strings.Repeat("0", 64))
	if !errors.Is(err, ErrMismatch) || mismatch.Verified {
		t.Fatal(mismatch, err)
	}
	if _, err = Hash(ctx, path, "bad"); err == nil {
		t.Fatal("accepted bogus digest")
	}
	if err = os.WriteFile(filepath.Join(dir, "plain.txt"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(dir, "folder.gguf"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path, filepath.Join(dir, "link.gguf")); err == nil {
		if _, err = Inspect(ctx, filepath.Join(dir, "link.gguf")); err == nil {
			t.Fatal("accepted symlink")
		}
	}
	files, err := Scan(ctx, dir)
	if err != nil || len(files) != 1 || files[0].Name != "m.gguf" {
		t.Fatal(files, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = Hash(cancelled, path, ""); err == nil {
		t.Fatal("ignored cancellation")
	}
	for _, bad := range [][]byte{[]byte("not GGUF"), raw[:len(raw)-1], append([]byte("GGUF\x04\x00\x00\x00"), raw[8:]...)} {
		if err = os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = Inspect(ctx, path); err == nil {
			t.Fatal("accepted malformed header")
		}
	}
}
func FuzzInspect(f *testing.F) {
	f.Add(fixture())
	f.Add([]byte("GGUF"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		p := filepath.Join(t.TempDir(), "f.gguf")
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		_, _ = Inspect(context.Background(), p)
	})
}
