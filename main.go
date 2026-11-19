package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"os"
	"strings"

	"github.com/Kardbord/hfgo/v4"
	"github.com/Kardbord/hfgo/v4/hfopts"
	"github.com/joho/godotenv"
	"github.com/sevigo/goframe/vectorstores"
)

var (
	qdrantBaseURL  string
	qdrantAPIKey   string
	collectionName string
)

func main() {
	err := godotenv.Load()
	if err != nil {
		log.Fatal("Error loading .env file")
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	if err := run(logger, os.Args[1:]); err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rag <index|search> [flags]")
	}

	ctx := context.Background()

	qdrantBaseURL = normalizeQdrantURL(os.Getenv("QDRANT_HOST"))
	qdrantAPIKey = os.Getenv("QDRANT_API_KEY")
	collectionName = getenvDefault("QDRANT_COLLECTION", "project_code")
	hfToken := os.Getenv("HF_TOKEN")

	if qdrantBaseURL == "" {
		return fmt.Errorf("QDRANT_HOST is required")
	}
	if hfToken == "" {
		return fmt.Errorf("HF_TOKEN is required")
	}

	hfClient := hfgo.NewClient(
		hfopts.WithToken(hfToken),
		hfopts.WithModel("sentence-transformers/all-MiniLM-L6-v2"),
	)
	embedder := NewHuggingFaceEmbedder(&hfClient)

	qURL, err := url.Parse(qdrantBaseURL)
	if err != nil {
		return fmt.Errorf("parse QDRANT_HOST: %w", err)
	}

	store, err := NewVectorStore(collectionName, logger, embedder, qURL.String(), qdrantAPIKey)
	if err != nil {
		return fmt.Errorf("init qdrant store: %w", err)
	}

	switch args[0] {
	case "index":
		return cmdIndex(ctx, store, logger, args[1:])
	case "search":
		return cmdSearch(ctx, store, logger, args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func cmdIndex(ctx context.Context, store vectorstores.VectorStore, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	repo := fs.String("repo", ".", "path to git repository")
	changed := fs.Bool("changed", false, "index only staged files (for pre-commit hook)")
	recreate := fs.Bool("recreate", false, "delete the collection before indexing")
	batchSize := fs.Int("batch-size", 50, "documents per batch")
	chunkSize := fs.Int("chunk-size", 800, "chunk size in bytes")
	overlap := fs.Int("chunk-overlap", 100, "chunk overlap in bytes")

	if err := fs.Parse(args); err != nil {
		return err
	}

	dim, err := embedderDimension(ctx, logger)
	if err != nil {
		return fmt.Errorf("get embedding dimension: %w", err)
	}
	logger.Info("embedding model ready", "dimension", dim)

	return indexRepository(ctx, store, logger, dim, indexOptions{
		RepoPath:  *repo,
		Changed:   *changed,
		Recreate:  *recreate,
		BatchSize: *batchSize,
		ChunkSize: *chunkSize,
		Overlap:   *overlap,
	})
}

func cmdSearch(ctx context.Context, store vectorstores.VectorStore, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	limit := fs.Int("limit", 5, "number of results")

	if err := fs.Parse(args); err != nil {
		return err
	}

	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: rag search [flags] <query>")
	}

	docs, err := searchSimilar(ctx, store, query, *limit)
	if err != nil {
		return err
	}

	for i, doc := range docs {
		source := ""
		if v, ok := doc.Metadata["source"]; ok {
			source = fmt.Sprint(v)
		}
		fmt.Printf("--- result %d (source: %s) ---\n%s\n\n", i+1, source, doc.PageContent)
	}

	return nil
}

func embedderDimension(ctx context.Context, logger *slog.Logger) (int, error) {
	// В реальном коде можно закешировать.
	client := hfgo.NewClient(
		hfopts.WithToken(os.Getenv("HF_TOKEN")),
		hfopts.WithModel("sentence-transformers/all-MiniLM-L6-v2"),
	)
	e := NewHuggingFaceEmbedder(&client)
	return e.GetDimension(ctx)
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


