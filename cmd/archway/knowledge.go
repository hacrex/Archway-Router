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

const knowledgeUsage = `archway knowledge <keygen|init|ingest|list|chunks|delete|index|indexes|search|ask|evaluate|delete-index> [flags]
  -store DIR    explicit private knowledge directory (required except keygen)
  -file PATH    local document (ingest) or labeled JSON fixture (evaluate)
  -id ID        document ID (chunks/delete/index/delete-index)
  -provider     ollama (default) or openai (index/search)
  -endpoint URL embedding origin (default Ollama loopback)
  -model NAME  explicit embedding model (index/search)
  -execution   local (default) or cloud (index/search)
  -allow-cloud explicitly permit external document/query data transmission
  -query TEXT  retrieval question
  -retrieval MODE semantic (search default), hybrid (ask default), lexical
  -gateway URL  numeric loopback gateway for ask
  -chat-model NAME gateway route for ask
  -allow-cloud-generation explicitly permit cloud generation (separate consent)
  -context-bytes N bounded RAG request size (default 16384)
  -answer-tokens N output limit (default 512)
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
	case "init", "ingest", "list", "chunks", "delete", "index", "indexes", "search", "ask", "evaluate", "delete-index":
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
	query := fs.String("query", "", "retrieval question")
	retrieval := fs.String("retrieval", "", "semantic, hybrid or lexical")
	gateway := fs.String("gateway", "", "numeric loopback gateway")
	chatModel := fs.String("chat-model", "", "gateway route")
	generationCloud := fs.Bool("allow-cloud-generation", false, "consent to cloud generation")
	contextBytes := fs.Int("context-bytes", knowledge.DefaultContextBytes, "maximum RAG request bytes")
	answerTokens := fs.Int("answer-tokens", 512, "maximum answer tokens")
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
	retrievalAction := action == "search" || action == "ask"
	if *retrieval == "" && retrievalAction {
		if action == "ask" {
			*retrieval = "hybrid"
		} else {
			*retrieval = "semantic"
		}
	}
	if retrievalAction && *retrieval != "semantic" && *retrieval != "hybrid" && *retrieval != "lexical" {
		return errors.New("invalid retrieval mode")
	}
	if !retrievalAction && *retrieval != "" {
		return errors.New("retrieval mode only applies to search/ask")
	}
	if action == "ask" {
		if *gateway == "" || *chatModel == "" {
			return errors.New("ask requires -gateway and -chat-model")
		}
	} else if *gateway != "" || *chatModel != "" || *generationCloud || *contextBytes != knowledge.DefaultContextBytes || *answerTokens != 512 {
		return errors.New("generation flags only apply to ask")
	}
	embedAction := action == "index" || retrievalAction && *retrieval != "lexical"
	idAction := action == "chunks" || action == "delete" || action == "index" || action == "delete-index"
	if fs.NArg() != 0 || *dir == "" || ((action == "ingest" || action == "evaluate") != (*file != "")) || idAction != (*id != "") || ((action == "delete" || action == "delete-index") != *confirm) || embedAction != (*model != "") || retrievalAction != (*query != "") || (!retrievalAction && action != "evaluate" && *limit != 5) || (action != "index" && *rebuild) || (*useToken && (!embedAction || *execution != "local" || *provider != "openai")) || (!embedAction && (*provider != "ollama" || *endpoint != "" || *execution != "local" || *allowCloud)) {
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
	var generator *knowledge.GatewayGenerator
	opts := knowledge.GenerationOptions{ContextBytes: *contextBytes, AnswerTokens: *answerTokens}
	if action == "ask" {
		var err error
		generator, err = knowledge.NewGatewayGenerator(*gateway, *chatModel, os.Getenv("ARCHWAY_KNOWLEDGE_GATEWAY_KEY"), *generationCloud)
		if err != nil {
			return err
		}
		if *generationCloud {
			fmt.Fprintln(errOut, "Cloud generation consent enabled: selected source excerpts and question may leave the machine.")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		if _, err = generator.Prepare(ctx, opts); err != nil {
			return err
		}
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
	case "search", "ask":
		var result knowledge.SearchResult
		var err error
		switch *retrieval {
		case "lexical":
			result, err = s.LexicalSearch(ctx, *query, *limit)
		case "hybrid":
			result, err = s.HybridSearch(ctx, embedder, *query, *limit)
		default:
			result, err = s.Search(ctx, embedder, *query, *limit)
		}
		if err != nil {
			return err
		}
		if action == "search" {
			return enc.Encode(result)
		}
		answer, err := generator.Answer(ctx, *query, result, opts)
		if err != nil {
			return err
		}
		return enc.Encode(answer)
	case "evaluate":
		cases, err := knowledge.ReadEvaluation(ctx, *file)
		if err != nil {
			return err
		}
		metrics, err := s.EvaluateLexical(ctx, cases, *limit)
		if err != nil {
			return err
		}
		return enc.Encode(metrics)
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
