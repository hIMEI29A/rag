package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sevigo/goframe/documentloaders"
	"github.com/sevigo/goframe/parsers"
	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/textsplitter"
	"github.com/sevigo/goframe/vectorstores"
	"github.com/sevigo/goframe/vectorstores/qdrant"
)

type indexOptions struct {
	RepoPath  string
	Changed   bool
	Recreate  bool
	BatchSize int
	ChunkSize int
	Overlap   int
}

func indexRepository(
	ctx context.Context,
	store vectorstores.VectorStore,
	logger *slog.Logger,
	embedderDim int,
	opts indexOptions,
) error {
	if opts.RepoPath == "" {
		opts.RepoPath = "."
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 50
	}
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 800
	}
	if opts.Overlap <= 0 {
		opts.Overlap = 100
	}

	if opts.Recreate {
		if err := deleteCollection(ctx, qdrantBaseURL, qdrantAPIKey, collectionName); err != nil {
			return fmt.Errorf("recreate collection: %w", err)
		}
		logger.Info("collection deleted, will be recreated on first insert", "collection", collectionName)
	}

	if opts.Changed {
		return indexChangedFiles(ctx, store, logger, opts)
	}

	return indexFullRepository(ctx, store, logger, opts)
}

func indexFullRepository(
	ctx context.Context,
	store vectorstores.VectorStore,
	logger *slog.Logger,
	opts indexOptions,
) error {
	registry := parsers.NewRegistry(logger)
	tokenizer := NewHeuristicTokenizer(3.5)
	splitter, err := textsplitter.NewCodeAware(
		registry,
		tokenizer,
		logger,
		textsplitter.WithChunkSize(opts.ChunkSize),
		textsplitter.WithChunkOverlap(opts.Overlap),
	)
	if err != nil {
		return fmt.Errorf("create text splitter: %w", err)
	}

	loader, err := documentloaders.NewGit(
		opts.RepoPath,
		registry,
		documentloaders.WithBatchSize(opts.BatchSize),
		documentloaders.WithIncludeExts([]string{".go", ".md", ".json", ".yaml", ".yml"}),
	)
	if err != nil {
		return fmt.Errorf("create git loader: %w", err)
	}

	ingestChan := make(chan []schema.Document, 10)
	var ingestWg sync.WaitGroup
	numIngestWorkers := 4

	qStore, _ := store.(*qdrant.Store)

	for range numIngestWorkers {
		ingestWg.Add(1)
		go func() {
			defer ingestWg.Done()
			for batchDocs := range ingestChan {
				if _, ingestErr := qStore.AddDocumentsBatch(ctx, batchDocs, nil); ingestErr != nil {
					logger.Error("Failed to ingest batch", "error", ingestErr)
				}
			}
		}()
	}

	err = loader.LoadAndProcessStream(ctx, func(streamCtx context.Context, batchDocs []schema.Document) error {
		splitDocs, splitErr := splitter.SplitDocuments(streamCtx, batchDocs)
		if splitErr != nil {
			return fmt.Errorf("failed to split batch: %w", splitErr)
		}
		ingestChan <- splitDocs
		return nil
	})

	close(ingestChan)
	ingestWg.Wait()

	logger.Info("full indexing finished")
	return nil
}

func indexChangedFiles(
	ctx context.Context,
	store vectorstores.VectorStore,
	logger *slog.Logger,
	opts indexOptions,
) error {
	files, err := stagedFiles(ctx, opts.RepoPath)
	if err != nil {
		return fmt.Errorf("get staged files: %w", err)
	}
	if len(files) == 0 {
		logger.Info("no staged files, nothing to index")
		return nil
	}

	registry := parsers.NewRegistry(logger)
	tokenizer := NewHeuristicTokenizer(3.5)
	splitter, err := textsplitter.NewCodeAware(
		registry,
		tokenizer,
		logger,
		textsplitter.WithChunkSize(opts.ChunkSize),
		textsplitter.WithChunkOverlap(opts.Overlap),
	)

	var total int

	for _, relPath := range files {
		relPath = filepath.ToSlash(relPath)

		absPath := filepath.Join(opts.RepoPath, relPath)
		content, err := os.ReadFile(absPath)
		if err != nil {
			logger.Warn("skip unreadable file", "path", relPath, "err", err)
			continue
		}

		if len(content) == 0 {
			continue
		}

		if err := deletePointsBySource(ctx, qdrantBaseURL, qdrantAPIKey, collectionName, relPath); err != nil {
			logger.Warn("delete old points failed", "path", relPath, "err", err)
		}

		doc := schema.NewDocument(string(content), map[string]any{
			"source": relPath,
		})

		chunks, err := splitter.SplitDocuments(ctx, []schema.Document{doc})
		if err != nil {
			logger.Warn("split file failed", "path", relPath, "err", err)
			continue
		}

		for i := range chunks {
			chunks[i].Metadata["source"] = relPath
			chunks[i].Metadata["chunk_index"] = i
		}

		_, err = store.AddDocuments(ctx, chunks)
		if err != nil {
			return fmt.Errorf("add changed file %s: %w", relPath, err)
		}

		total += len(chunks)
		logger.Info("reindexed file", "path", relPath, "chunks", len(chunks))
	}

	logger.Info("incremental indexing finished", "files", len(files), "total_chunks", total)
	return nil
}

func stagedFiles(ctx context.Context, repoPath string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "diff", "--cached", "--name-only", "--diff-filter=ACMR")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, nil
	}

	return lines, nil
}
