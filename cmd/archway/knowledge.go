package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/example/archway/internal/knowledge"
)

const knowledgeUsage = `archway knowledge <keygen|init|ingest|list|chunks|delete> [flags]
  -store DIR    explicit private knowledge directory (required except keygen)
  -file PATH    local UTF-8 TXT, Markdown or CSV file (ingest)
  -id ID        document ID (chunks/delete)
  -confirm      required for delete
Set ARCHWAY_KNOWLEDGE_KEY to a separate 64-hex-digit random key (keygen).
Document contents and metadata are encrypted at rest. The chunks command
prints plaintext to stdout. No document data is sent to an AI provider.
`

func knowledgeCmd(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runKnowledge(ctx, args, os.Stdout, os.Stderr, os.Getenv("ARCHWAY_KNOWLEDGE_KEY"))
}
func runKnowledge(ctx context.Context, args []string, out, errOut io.Writer, key string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(out, knowledgeUsage)
		return err
	}
	action := args[0]
	if action == "keygen" {
		if len(args) != 1 {
			return errors.New("keygen takes no arguments")
		}
		k, err := knowledge.NewKey()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "ARCHWAY_KNOWLEDGE_KEY="+k)
		return err
	}
	switch action {
	case "init", "ingest", "list", "chunks", "delete":
	default:
		return errors.New("unknown knowledge action")
	}
	fs := flag.NewFlagSet("knowledge "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("store", "", "explicit private knowledge directory")
	file := fs.String("file", "", "local UTF-8 document")
	id := fs.String("id", "", "document ID")
	confirm := fs.Bool("confirm", false, "confirm document deletion")
	fs.String("config", "", "unused by knowledge (separate key and store)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *dir == "" || (action == "ingest") != (*file != "") || ((action == "chunks" || action == "delete") != (*id != "")) || (action == "delete") != *confirm {
		return errors.New("missing or inapplicable knowledge flags; see knowledge help")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var doc knowledge.Document
	if action == "ingest" {
		var err error
		doc, err = knowledge.ReadFile(ctx, *file)
		if err != nil {
			return err
		}
	}
	s, err := knowledge.Open(*dir, key, action == "init")
	if err != nil {
		return err
	}
	defer s.Close()
	enc := json.NewEncoder(out)
	switch action {
	case "init":
		return enc.Encode(map[string]bool{"initialized": true})
	case "ingest":
		m, err := s.Add(doc)
		if err != nil {
			return err
		}
		return enc.Encode(m)
	case "list":
		m, err := s.List()
		if err != nil {
			return err
		}
		return enc.Encode(m)
	case "chunks":
		d, err := s.Get(*id)
		if err != nil {
			return err
		}
		return enc.Encode(knowledge.Chunks(d))
	case "delete":
		if err := s.Delete(*id); err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"deleted": true})
	}
	return errors.New("unknown knowledge action")
}
