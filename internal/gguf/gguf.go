// Package gguf inspects metadata and hashes explicitly selected local files.
// It does not load models, validate tensor contents, or establish publisher trust.
package gguf

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const metadataBudget = 64 << 20
const maxEntries = 100000

type Info struct {
	File          string         `json:"file"`
	Size          int64          `json:"size_bytes"`
	Version       uint32         `json:"version"`
	TensorCount   uint64         `json:"tensor_count"`
	MetadataCount uint64         `json:"metadata_count"`
	Metadata      map[string]any `json:"metadata"`
	Scope         string         `json:"scope"`
}
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size_bytes"`
}
type Digest struct {
	File     string `json:"file"`
	Size     int64  `json:"size_bytes"`
	SHA256   string `json:"sha256"`
	Expected string `json:"expected_sha256,omitempty"`
	Verified bool   `json:"verified"`
}

var ErrMismatch = errors.New("SHA-256 checksum mismatch")

func regular(path string) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, errors.New("only regular, non-symlink files are supported")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		f.Close()
		return nil, nil, errors.New("file changed during open")
	}
	return f, after, nil
}
func unchanged(f *os.File, before os.FileInfo) error {
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return errors.New("file changed during read")
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type decoder struct{ r io.Reader }

func (d decoder) num(n any) error { return binary.Read(d.r, binary.LittleEndian, n) }
func (d decoder) skip(n uint64) error {
	if n > metadataBudget {
		return errors.New("GGUF metadata exceeds inspection budget")
	}
	_, err := io.CopyN(io.Discard, d.r, int64(n))
	return err
}
func (d decoder) str(keep bool) (string, error) {
	var n uint64
	if err := d.num(&n); err != nil {
		return "", err
	}
	if !keep {
		return "", d.skip(n)
	}
	if n > 1<<20 {
		return "", errors.New("GGUF metadata string too large")
	}
	b := make([]byte, int(n))
	if _, err := io.ReadFull(d.r, b); err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", errors.New("invalid GGUF UTF-8")
	}
	return string(b), nil
}
func width(t uint32) uint64 {
	switch t {
	case 0, 1, 7:
		return 1
	case 2, 3:
		return 2
	case 4, 5, 6:
		return 4
	case 10, 11, 12:
		return 8
	}
	return 0
}
func (d decoder) value(t uint32, keep bool) (any, error) {
	if t == 8 {
		return d.str(keep)
	}
	if t == 9 {
		var elem uint32
		var n uint64
		if err := d.num(&elem); err != nil {
			return nil, err
		}
		if err := d.num(&n); err != nil {
			return nil, err
		}
		if elem == 9 {
			return nil, errors.New("nested GGUF arrays unsupported")
		}
		if w := width(elem); w > 0 {
			if n > metadataBudget/w {
				return nil, errors.New("GGUF array exceeds inspection budget")
			}
			return nil, d.skip(n * w)
		}
		if elem != 8 || n > 2_000_000 {
			return nil, errors.New("invalid GGUF array")
		}
		for i := uint64(0); i < n; i++ {
			if _, err := d.str(false); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	if w := width(t); w == 0 {
		return nil, errors.New("unknown GGUF metadata type")
	} else if !keep {
		return nil, d.skip(w)
	}
	// Only selected integer/string fields are exposed; other types are skipped.
	switch t {
	case 4:
		var v uint32
		err := d.num(&v)
		return v, err
	case 10:
		var v uint64
		err := d.num(&v)
		return v, err
	}
	return nil, d.skip(width(t))
}
func selected(k string) bool {
	switch k {
	case "general.name", "general.architecture", "general.file_type", "general.quantization_version", "general.parameter_count", "general.license", "general.size_label", "general.basename", "split.no", "split.count", "split.tensors.count":
		return true
	}
	return strings.HasSuffix(k, ".context_length") && len(k) <= 128
}
func Inspect(ctx context.Context, path string) (Info, error) {
	f, stat, err := regular(path)
	if err != nil {
		return Info{}, err
	}
	defer f.Close()
	out := Info{File: filepath.Base(path), Size: stat.Size(), Metadata: map[string]any{}, Scope: "little-endian GGUF metadata only; tensor data not validated"}
	d := decoder{&io.LimitedReader{R: contextReader{ctx, f}, N: metadataBudget}}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(d.r, magic); err != nil || string(magic) != "GGUF" {
		return Info{}, errors.New("invalid or unsupported GGUF magic")
	}
	if err := d.num(&out.Version); err != nil {
		return Info{}, err
	}
	if out.Version != 2 && out.Version != 3 {
		return Info{}, errors.New("only little-endian GGUF v2/v3 supported")
	}
	if err := d.num(&out.TensorCount); err != nil {
		return Info{}, err
	}
	if err := d.num(&out.MetadataCount); err != nil {
		return Info{}, err
	}
	if out.MetadataCount > maxEntries || out.TensorCount > 1_000_000 {
		return Info{}, errors.New("GGUF header counts exceed inspection limits")
	}
	seen := map[string]bool{}
	for i := uint64(0); i < out.MetadataCount; i++ {
		k, err := d.str(true)
		if err != nil {
			return Info{}, err
		}
		if k == "" || len(k) > 1024 || seen[k] {
			return Info{}, errors.New("invalid or duplicate GGUF metadata key")
		}
		seen[k] = true
		var t uint32
		if err := d.num(&t); err != nil {
			return Info{}, err
		}
		keep := selected(k)
		v, err := d.value(t, keep)
		if err != nil {
			return Info{}, err
		}
		if keep && v != nil {
			if len(out.Metadata) >= 256 {
				return Info{}, errors.New("too many selected metadata fields")
			}
			if s, ok := v.(string); ok && len(s) > 4096 {
				return Info{}, errors.New("selected metadata string too large")
			}
			out.Metadata[k] = v
		}
	}
	if err := unchanged(f, stat); err != nil {
		return Info{}, err
	}
	return out, nil
}

// Scan is non-recursive and lists candidate filenames only; does not read model bytes.
func Scan(ctx context.Context, path string) ([]File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("scan requires a non-symlink directory")
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	after, err := dir.Stat()
	if err != nil || !os.SameFile(st, after) {
		return nil, errors.New("directory changed during open")
	}
	entries, err := dir.ReadDir(4097)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > 4096 {
		return nil, errors.New("scan directory exceeds 4096 entries")
	}
	out := []File{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".gguf") || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			out = append(out, File{entry.Name(), info.Size()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
func Hash(ctx context.Context, path, expected string) (Digest, error) {
	if expected != "" {
		b, err := hex.DecodeString(expected)
		if err != nil || len(b) != sha256.Size {
			return Digest{}, errors.New("expected SHA-256 must be 64 hexadecimal digits")
		}
		expected = strings.ToLower(expected)
	}
	f, stat, err := regular(path)
	if err != nil {
		return Digest{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, f})
	if err != nil {
		return Digest{}, err
	}
	if n != stat.Size() {
		return Digest{}, errors.New("file size changed during hashing")
	}
	if err := unchanged(f, stat); err != nil {
		return Digest{}, err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	out := Digest{File: filepath.Base(path), Size: n, SHA256: digest, Expected: expected, Verified: expected != "" && digest == expected}
	if expected != "" && !out.Verified {
		return out, ErrMismatch
	}
	return out, nil
}
