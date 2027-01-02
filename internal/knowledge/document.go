// Package knowledge implements the local, opt-in knowledge workspace foundation.
// Documents never leave this package unless an operator explicitly reads them.
package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxDocumentBytes = 2 << 20
const ChunkRunes = 1200
const OverlapRunes = 160

type Metadata struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Format     string `json:"format"`
	Size       int    `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	CreatedAt  string `json:"created_at"`
	ChunkCount int    `json:"chunk_count"`
}
type Document struct {
	Metadata
	Text string `json:"text"`
}
type Chunk struct {
	ID         string `json:"id"`
	DocumentID string `json:"document_id"`
	Source     string `json:"source"`
	StartByte  int    `json:"start_byte"`
	EndByte    int    `json:"end_byte"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Text       string `json:"text"`
}

func format(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt":
		return "text"
	case ".md", ".markdown":
		return "markdown"
	case ".csv":
		return "csv-text"
	default:
		return ""
	}
}
func validText(text string) bool {
	if !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}
func hash(text string) string { v := sha256.Sum256([]byte(text)); return hex.EncodeToString(v[:]) }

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

// ReadFile allows only explicit local regular UTF-8 text files. No link or
// URL resolution, automatic traversal, remote fetch, or parser execution.
func ReadFile(ctx context.Context, path string) (Document, error) {
	name := filepath.Base(path)
	kind := format(name)
	if kind == "" || len(name) > 255 || !validText(name) || strings.ContainsAny(name, "\r\n\t") {
		return Document{}, errors.New("supported document types: UTF-8 TXT, MD, MARKDOWN, CSV")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return Document{}, err
	}
	if !before.Mode().IsRegular() || before.Size() > MaxDocumentBytes {
		return Document{}, errors.New("document must be a regular non-symlink file up to 2 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return Document{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		return Document{}, errors.New("document changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, f}, MaxDocumentBytes+1))
	if err != nil {
		return Document{}, err
	}
	after, err := f.Stat()
	if err != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) || int64(len(data)) != st.Size() {
		return Document{}, errors.New("document changed during read")
	}
	text := string(data)
	if len(data) > MaxDocumentBytes || !validText(text) {
		return Document{}, errors.New("document must contain bounded, non-empty UTF-8 text")
	}
	return Document{Metadata: Metadata{Name: name, Format: kind, Size: len(data), SHA256: hash(text)}, Text: text}, nil
}

// Chunks preserve exact original byte ranges (end exclusive) and 1-based
// inclusive line ranges. Prefer a whitespace boundary near the size limit,
// while retaining a deterministic bounded overlap. No tokens are estimated.
func Chunks(d Document) []Chunk {
	if d.Text == "" {
		return []Chunk{}
	}
	offsets := make([]int, 0, len(d.Text)/2+1)
	lines := []int{}
	for i, r := range d.Text {
		offsets = append(offsets, i)
		if r == '\n' {
			lines = append(lines, i)
		}
	}
	offsets = append(offsets, len(d.Text))
	n := len(offsets) - 1
	result := []Chunk{}
	for start := 0; start < n; {
		end := min(start+ChunkRunes, n)
		if end < n {
			for p := end; p > start+ChunkRunes*3/4; p-- {
				r, _ := utf8.DecodeRuneInString(d.Text[offsets[p-1]:offsets[p]])
				if unicode.IsSpace(r) {
					end = p
					break
				}
			}
		}
		a, b := offsets[start], offsets[end]
		result = append(result, Chunk{ID: d.ID + ":" + number(len(result)+1), DocumentID: d.ID, Source: d.Name, StartByte: a, EndByte: b, StartLine: 1 + sort.SearchInts(lines, a), EndLine: 1 + sort.SearchInts(lines, b-1), Text: d.Text[a:b]})
		if end == n {
			break
		}
		start = end - OverlapRunes
	}
	return result
}
func number(n int) string {
	// fixed six-digit stable chunk ordinal, bounded by document size.
	b := [6]byte{'0', '0', '0', '0', '0', '0'}
	for i := 5; i >= 0 && n > 0; i-- {
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[:])
}
