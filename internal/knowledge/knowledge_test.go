package knowledge

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIngestChunks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "source.md")
	raw := "First line\n" + strings.Repeat("नमस्ते world 😀\n", 260) + "Last line."
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := ReadFile(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	d.ID = strings.Repeat("a", 32)
	chunks := Chunks(d)
	if len(chunks) < 2 {
		t.Fatal(len(chunks))
	}
	prev := 0
	for i, c := range chunks {
		if c.Text != raw[c.StartByte:c.EndByte] || !utf8.ValidString(c.Text) || c.StartByte > prev || c.EndByte <= prev || c.Source != "source.md" || c.DocumentID != d.ID || utf8.RuneCountInString(c.Text) > ChunkRunes {
			t.Fatalf("invalid chunk %d", i)
		}
		if c.StartLine != strings.Count(raw[:c.StartByte], "\n")+1 || c.EndLine != strings.Count(raw[:c.EndByte-1], "\n")+1 {
			t.Fatal("incorrect lines")
		}
		if i > 0 && utf8.RuneCountInString(raw[c.StartByte:prev]) != OverlapRunes {
			t.Fatal("incorrect overlap")
		}
		prev = c.EndByte
	}
	if prev != len(raw) || chunks[0].StartByte != 0 {
		t.Fatal("missing content")
	}
}
func TestStoreLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir, key, true)
	if err != nil {
		t.Fatal(err)
	}
	d := Document{Metadata: Metadata{Name: "private-secret.md", Format: "markdown"}, Text: "Private medical notes, confidential content."}
	m, err := s.Add(d)
	if err != nil {
		t.Fatal(err)
	}
	if !validID(m.ID) || m.ChunkCount != 1 {
		t.Fatal(m)
	}
	records, err := s.List()
	if err != nil || len(records) != 1 || records[0] != m {
		t.Fatal(records, err)
	}
	got, err := s.Get(m.ID)
	if err != nil || got.Text != d.Text {
		t.Fatal(err)
	}
	if _, err = s.Get("../workspace.v1"); err == nil {
		t.Fatal("path traversal")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, m.ID+".doc"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(d.Text)) || bytes.Contains(raw, []byte(d.Name)) || bytes.Contains(raw, []byte(m.SHA256)) {
		t.Fatal("plaintext disclosure")
	}
	wrong, _ := NewKey()
	if other, err := Open(dir, wrong, true); err == nil {
		other.Close()
		t.Fatal("wrong key admitted")
	}
	s, err = Open(dir, key, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Delete(m.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.List(); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}
func TestTamperingAndSwapping(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	key, _ := NewKey()
	s, err := Open(dir, key, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d := Document{Metadata: Metadata{Name: "x.txt", Format: "text"}, Text: "test document"}
	a, err := s.Add(d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Add(d)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, a.ID+".doc")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, b.ID+".doc"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(b.ID); err == nil {
		t.Fatal("swapped record accepted")
	}
	raw[len(raw)-1] ^= 1
	if err = os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Get(a.ID); err == nil {
		t.Fatal("tampered record accepted")
	}
	if err = s.Delete(a.ID); err == nil {
		t.Fatal("deleted unauthenticated record")
	}
}
func TestRejectInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, text string }{{"bad.pdf", "test"}, {"empty.txt", " \n"}, {"binary.txt", "\x00"}, {"invalid.txt", "\xff"}, {"huge.txt", strings.Repeat("a", MaxDocumentBytes+1)}} {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, []byte(tc.text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadFile(context.Background(), p); err == nil {
			t.Errorf("accepted %s", tc.name)
		}
	}
	real := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(real, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(real, link); err == nil {
		if _, err := ReadFile(context.Background(), link); err == nil {
			t.Fatal("symlink accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReadFile(ctx, real); err == nil {
		t.Fatal("ignored cancellation")
	}
	key, _ := NewKey()
	if s, err := Open(dir, key, false); err == nil {
		s.Close()
		t.Fatal("opened unrelated directory")
	}
	if _, err := os.Stat(filepath.Join(dir, ".lock")); !os.IsNotExist(err) {
		t.Fatal("unrelated directory changed")
	}
	if s, err := Open(dir, key, true); err == nil {
		s.Close()
		t.Fatal("initialized nonempty directory")
	}
}
