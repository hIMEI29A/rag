// Command rag is the collection creator CLI: it ingests books and technical
// documentation into a Qdrant collection and runs semantic search over it.
//
// It is the process entry point and the wiring layer over internal/rag: it
// reads the environment, parses flags, formats output and dispatches the
// `ingest` and `search` subcommands. No business logic lives here.
//
// Embeddings come from Qdrant Cloud Inference (budget = 0): Qdrant embeds both
// documents and queries server-side with a single free-tier model, so no local
// embedding service is required. See internal/rag for the library.
//
// # Commands
//
//	rag ingest [flags] <path...>  — extract, chunk and upsert files/directories
//	rag search [flags] <query>    — search the collection and print the top-K chunks
//	rag help                      — print usage
//
// # Environment
//
//	EMBED_MODEL        — Qdrant Cloud Inference model (default intfloat/multilingual-e5-small)
//	EMBED_DIM          — model output dimension, must match the collection (default 384)
//	QDRANT_HOST        — Qdrant endpoint (required; scheme added if missing)
//	QDRANT_API_KEY     — API key for Qdrant Cloud
//	QDRANT_COLLECTION  — default collection (overridden by --collection)
//	CHUNK_TOKENS       — max chunk size in tokens (default 512)
//	CHUNK_OVERLAP_TOKENS — overlap between chunks in tokens (default 64)
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"

	"github.com/hIMEI29A/rag/internal/rag"
)

var (
	qdrantBaseURL string
	qdrantAPIKey  string
)

// openVectorStore builds the vector store used by the ingest and search
// commands. It is a package-level variable so tests can substitute an
// in-memory store without a live Qdrant server.
var openVectorStore = rag.NewVectorStore

// main is the collection creator CLI entry point. It loads the optional .env
// file, installs the default logger, dispatches to the requested subcommand and
// exits non-zero on error.
func main() {
	// .env is optional: fall back to the process environment when absent.
	_ = godotenv.Load()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	if err := run(logger, os.Args[1:]); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// run dispatches to the requested subcommand. It returns an error rather than
// exiting, so main owns the exit. QDRANT_HOST is resolved once here and threaded
// into the subcommands.
func run(logger *slog.Logger, args []string) error {
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "help", "-h", "--help":
		return usage()
	}

	// Subcommand help must not require a running embedding backend.
	if wantsHelp(args[1:]) {
		switch args[0] {
		case "ingest":
			fs, _ := newIngestFlags()
			return ignoreErrHelp(fs.Parse(args[1:]))
		case "search":
			fs, _ := newSearchFlags()
			return ignoreErrHelp(fs.Parse(args[1:]))
		}
	}

	ctx := context.Background()

	qdrantBaseURL = normalizeQdrantURL(os.Getenv("QDRANT_HOST"))
	qdrantAPIKey = os.Getenv("QDRANT_API_KEY")
	if qdrantBaseURL == "" {
		return fmt.Errorf("QDRANT_HOST is required")
	}

	logger.Info("using Qdrant Cloud Inference",
		"model", embedModelName(), "dim", embedDim())

	qURL, err := url.Parse(qdrantBaseURL)
	if err != nil {
		return fmt.Errorf("parse QDRANT_HOST: %w", err)
	}

	switch args[0] {
	case "ingest":
		return cmdIngest(ctx, logger, *qURL, args[1:])
	case "search":
		return cmdSearch(ctx, *qURL, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		return usage()
	}
}

// ingestFlags holds the parsed ingest flags.
type ingestFlags struct {
	collection  *string
	docType     *string
	replace     *bool
	batchSize   *int
	chunkTokens *int
	overlap     *int
}

func newIngestFlags() (*flag.FlagSet, *ingestFlags) {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	f := &ingestFlags{}
	f.collection = fs.String("collection", defaultCollectionName(), "Qdrant collection name")
	f.docType = fs.String("doc-type", "", "override doc_type for all files: book|doc")
	f.replace = fs.Bool("replace", true, "delete existing points for each source before re-adding")
	f.batchSize = fs.Int("batch-size", 32, "documents per upsert batch")
	f.chunkTokens = fs.Int("chunk-tokens", envInt("CHUNK_TOKENS", 512), "max chunk size in tokens")
	f.overlap = fs.Int("chunk-overlap", envInt("CHUNK_OVERLAP_TOKENS", 64), "overlap between chunks in tokens")
	return fs, f
}

func cmdIngest(ctx context.Context, logger *slog.Logger, qURL url.URL, args []string) error {
	fs, f := newIngestFlags()
	if err := fs.Parse(args); err != nil {
		return err
	}
	paths := fs.Args()
	if len(paths) == 0 {
		return fmt.Errorf("usage: rag ingest [flags] <path...>")
	}

	store, err := openVectorStore(*f.collection, logger, embedModelName(), embedDim(), qURL, qdrantAPIKey)
	if err != nil {
		return fmt.Errorf("init qdrant store: %w", err)
	}

	tok := rag.NewHeuristicTokenizer(4.0) // ~4 chars/token for English
	return rag.IngestPaths(ctx, store, logger, tok, rag.IngestOptions{
		Paths:         paths,
		Collection:    *f.collection,
		DocType:       *f.docType,
		Replace:       *f.replace,
		BatchSize:     *f.batchSize,
		ChunkTokens:   *f.chunkTokens,
		OverlapTokens: *f.overlap,
		QdrantBaseURL: qdrantBaseURL,
		QdrantAPIKey:  qdrantAPIKey,
	})
}

// searchFlags holds the parsed search flags.
type searchFlags struct {
	collection *string
	limit      *int
	docType    *string
}

func newSearchFlags() (*flag.FlagSet, *searchFlags) {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	f := &searchFlags{}
	f.collection = fs.String("collection", defaultCollectionName(), "Qdrant collection name")
	f.limit = fs.Int("limit", 5, "number of results")
	f.docType = fs.String("doc-type", "", "restrict results to a doc_type: book|doc")
	return fs, f
}

func cmdSearch(ctx context.Context, qURL url.URL, args []string) error {
	fs, f := newSearchFlags()
	if err := fs.Parse(args); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: rag search [flags] <query>")
	}

	store, err := openVectorStore(*f.collection, slog.Default(), embedModelName(), embedDim(), qURL, qdrantAPIKey)
	if err != nil {
		return fmt.Errorf("init qdrant store: %w", err)
	}

	var opts []vectorstores.Option
	if *f.docType != "" {
		opts = append(opts, vectorstores.WithFilters(map[string]any{"doc_type": *f.docType}))
	}

	docs, err := rag.SearchSimilar(ctx, store, query, *f.limit, opts...)
	if err != nil {
		return err
	}

	for i, doc := range docs {
		fmt.Printf("--- result %d ---\n%s\n%s\n\n", i+1, resultHeader(doc), doc.PageContent)
	}
	return nil
}

func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// ignoreErrHelp treats flag.ErrHelp (raised by -h) as success.
func ignoreErrHelp(err error) error {
	if err == flag.ErrHelp {
		return nil
	}
	return err
}

func resultHeader(doc schema.Document) string {
	field := func(key string) string {
		if v, ok := doc.Metadata[key]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	parts := []string{}
	for _, key := range []string{"source", "title", "doc_type", "author", "chunk_index"} {
		if v := field(key); v != "" {
			parts = append(parts, key+": "+v)
		}
	}
	return strings.Join(parts, " | ")
}

func usage() error {
	fmt.Print(usageText)
	return nil
}

func defaultCollectionName() string {
	return getenvDefault("QDRANT_COLLECTION", "library")
}

// embedModelName returns the Qdrant Cloud Inference model to embed with.
func embedModelName() string {
	return getenvDefault("EMBED_MODEL", rag.DefaultEmbedModel)
}

// embedDim returns the output dimension of embedModelName; it MUST match the
// collection's vector size.
func embedDim() int {
	return envInt("EMBED_DIM", rag.DefaultEmbedDim)
}

func normalizeQdrantURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	return strings.TrimRight(raw, "/")
}

func getenvDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
