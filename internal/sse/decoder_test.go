package sse

import (
	"errors"
	"strings"
	"testing"
)

func TestChunkedMultilineAndNewlines(t *testing.T) {
	var d Decoder
	var events []string
	input := "\xef\xbb\xbf: heartbeat\r\nevent: example\rdata: one\r\ndata: two\n\n: heartbeat\r\rdata:three\r\r"
	for i := range []byte(input) {
		if err := d.Feed([]byte(input[i:i+1]), func(e Event) error { events = append(events, e.Type+":"+string(e.Data)); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Finish(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(events, "|") != "example:one\ntwo|:three" {
		t.Fatalf("%q", events)
	}
}

func TestIncompleteAndBounded(t *testing.T) {
	for _, input := range []string{"data: [DONE]", "data: [DONE]\n", "event: example\n"} {
		var d Decoder
		if err := d.Feed([]byte(input), func(Event) error { t.Fatal("dispatched incomplete event"); return nil }); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(d.Finish(), ErrTruncated) {
			t.Fatal("expected truncated event")
		}
	}
	for _, input := range []string{strings.Repeat("a", MaxEventBytes+1), "data: " + strings.Repeat("a", MaxEventBytes/2) + "\ndata: " + strings.Repeat("b", MaxEventBytes/2) + "\n"} {
		var d Decoder
		if err := d.Feed([]byte(input), func(Event) error { return nil }); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("expected cap, got %v", err)
		}
	}
}
