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
	"time"

	"github.com/example/archway/internal/knowledge"
)

const knowledgeUsage = `archway knowledge <keygen|init|ingest|list|chunks|delete|index|indexes|search|delete-index> [flags]
  -store DIR    explicit private knowledge directory (required except keygen)
  -file PATH    local UTF-8 TXT, Markdown or CSV file (ingest)
  -id ID        document ID (chunks/delete/index/delete-index)
  -provider     ollama (default) or openai (index/search)
  -endpoint URL embedding origin (default Ollama loopback)
  -model NAME  explicit embedding model (index/search)
  -execution   local (default) or cloud (index/search)
  -allow-cloud explicitly permit external document/query data transmission
  -query TEXT  semantic search query
  -limit N     search results (default 5, max 20)
  -rebuild     replace an existing encrypted document index
  -confirm      required for delete/delete-index
Set ARCHWAY_KNOWLEDGE_KEY to a separate 64-hex-digit random key (keygen).
Document contents and metadata are encrypted at rest. The chunks command
and search commands print plaintext to stdout. Index/search contact only the
explicitly selected embedding endpoint. Cloud requires -execution cloud AND
-allow-cloud each time. Cloud bearer token: ARCHWAY_EMBEDDING_API_KEY.
Local compatible server auth is opt-in via -use-token; native Ollama has no token.
Loopback does not prove a runtime is offline.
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
	case "init", "ingest", "list", "chunks", "delete", "index", "indexes", "search", "delete-index":
	default:
		return errors.New("unknown knowledge action")
	}
	fs := flag.NewFlagSet("knowledge "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("store", "", "explicit private knowledge directory")
	file := fs.String("file", "", "local UTF-8 document")
	id := fs.String("id", "", "document ID")
	confirm := fs.Bool("confirm", false, "confirm document/index deletion")
	provider := fs.String("provider", "ollama", "embedding provider")
	endpoint := fs.String("endpoint", "", "embedding endpoint origin")
	model := fs.String("model", "", "embedding model")
	execution := fs.String("execution", "local", "embedding network execution")
	allowCloud := fs.Bool("allow-cloud", false, "explicitly consent to external document/query data transmission")
	query := fs.String("query", "", "semantic search query")
	limit := fs.Int("limit", 5, "maximum search results")
	useToken := fs.Bool("use-token", false, "send embedding API token to a local compatible server")
	rebuild := fs.Bool("rebuild", false, "replace existing encrypted index")
	fs.String("config", "", "unused by knowledge (separate key and store)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	embedAction := action == "index" || action == "search"
	idAction := action == "chunks" || action == "delete" || action == "index" || action == "delete-index"
	if fs.NArg() != 0 || *dir == "" || (action == "ingest") != (*file != "") || idAction != (*id != "") || ((action == "delete" || action == "delete-index") != *confirm) || embedAction != (*model != "") || (action == "search") != (*query != "") || (action != "search" && *limit != 5) || (action != "index" && *rebuild) || (*useToken && (!embedAction || *execution != "local" || *provider != "openai")) || (!embedAction && (*provider != "ollama" || *endpoint != "" || *execution != "local" || *allowCloud)) {
		return errors.New("missing or inapplicable knowledge flags; see knowledge help")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var embedder knowledge.Embedder
	if embedAction {
		var err error
		token := ""
		if *execution == "cloud" || *useToken {
			token = os.Getenv("ARCHWAY_EMBEDDING_API_KEY")
		}
		embedder, err = knowledge.NewEmbedder(*provider, *endpoint, *model, *execution, token, *allowCloud)
		if err != nil {
			return err
		}
		if *execution == "cloud" {
			fmt.Fprintln(errOut, "Cloud embedding consent enabled: selected document chunks or query will be sent to the configured provider.")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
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
	case "index":
		info, err := s.Index(ctx, *id, embedder, *rebuild)
		if err != nil {
			return err
		}
		return enc.Encode(info)
	case "indexes":
		info, err := s.Indexes()
		if err != nil {
			return err
		}
		return enc.Encode(info)
	case "search":
		result, err := s.Search(ctx, embedder, *query, *limit)
		if err != nil {
			return err
		}
		return enc.Encode(result)
	case "delete-index":
		if err := s.DeleteIndex(*id); err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"deleted": true})
	case "delete":
		if err := s.Delete(*id); err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"deleted": true})
	}
	return errors.New("unknown knowledge action")
}
