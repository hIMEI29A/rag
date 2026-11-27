// ingest.go implements `rag ingest`: it walks the given files/directories,
// extracts text (.txt/.md/.epub/.fb2/.pdf), chunks it, and upserts the chunks
// into a single Qdrant collection with rich metadata. Qdrant Cloud Inference
// embeds each chunk server-side, and the store also writes the chunk text into
// the point payload (see qdrant_cloud.go).
//
// Point IDs are deterministic (UUIDv5 of "source#chunk_index"), so re-ingesting
// the same file overwrites its chunks instead of duplicating them. With
// --replace (the default) the file's existing points are also deleted first, so
// shrinking a file cannot leave stale chunks behind.
package rag

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// IngestOptions configures IngestPaths. It carries the Qdrant REST endpoint
// used for the per-source --replace deletion because the library reads no
// process environment: the caller supplies the values.
type IngestOptions struct {
	// Paths are the files and directories to ingest.
	Paths []string
	// Collection is the Qdrant collection to write into.
	Collection string
	// DocType overrides the inferred doc_type for every file; "" infers it.
	DocType string
	// Replace deletes each source's existing points before re-adding them.
	Replace bool
	// BatchSize is the number of documents per upsert batch.
	BatchSize int
	// ChunkTokens is the maximum chunk size in tokens.
	ChunkTokens int
	// OverlapTokens is the overlap between consecutive chunks in tokens.
	OverlapTokens int
	// QdrantBaseURL is the Qdrant REST base URL used to delete a source's old
	// points; it is required only when Replace is set.
	QdrantBaseURL string
	// QdrantAPIKey authenticates the delete request; it may be empty.
	QdrantAPIKey string
}

// IngestPaths walks opts.Paths, extracts and chunks each supported file and
// upserts the chunks into opts.Collection through store. With opts.Replace it
// deletes each source's prior points first (via opts.QdrantBaseURL and
// opts.QdrantAPIKey) so shrinking a file leaves no stale chunks. Unreadable or
// empty files are logged and skipped; a store failure aborts the ingest.
func IngestPaths(
	ctx context.Context,
	store VectorStore,
	logger *slog.Logger,
	tok *heuristicTokenizer,
	opts IngestOptions,
) error {
	files, err := collectFiles(opts.Paths)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		logger.Warn("no supported files found")
		return nil
	}

	// Validate (and if needed create) the collection before the first --replace
	// deletion: a collection whose vector size does not match the model must not
	// be mutated.
	if err := store.EnsureCollection(ctx); err != nil {
		return fmt.Errorf("prepare collection %q: %w", opts.Collection, err)
	}

	sort.Strings(files)
	logger.Info("ingesting",
		"files", len(files),
		"chunk_tokens", opts.ChunkTokens,
		"overlap_tokens", opts.OverlapTokens,
		"replace", opts.Replace,
	)

	var totalChunks, indexed int
	for _, p := range files {
		doc, err := extractFile(p)
		if err != nil {
			logger.Warn("skip file", "path", p, "err", err)
			continue
		}
		source := filepath.ToSlash(filepath.Clean(p))

		docType := doc.DocType
		if opts.DocType != "" {
			docType = opts.DocType
		}

		chunks := chunkDocument(doc.Text, chunkOptions{
			MaxTokens:     opts.ChunkTokens,
			OverlapTokens: opts.OverlapTokens,
			Markdown:      strings.EqualFold(filepath.Ext(p), ".md"),
		}, tok)
		if len(chunks) == 0 {
			logger.Warn("no text extracted", "path", source)
			continue
		}

		if opts.Replace {
			if err := deletePointsBySource(ctx, opts.QdrantBaseURL, opts.QdrantAPIKey, opts.Collection, source); err != nil {
				logger.Warn("delete old points failed", "path", source, "err", err)
			}
		}

		docs := make([]schema.Document, 0, len(chunks))
		for i, c := range chunks {
			id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(source+"#"+strconv.Itoa(i))).String()
			meta := map[string]any{
				"id":           id,
				"source":       source,
				"doc_type":     docType,
				"title":        doc.Title,
				"chunk_index":  i,
				"content_hash": hashString(c),
			}
			if doc.Author != "" {
				meta["author"] = doc.Author
			}
			docs = append(docs, schema.NewDocument(c, meta))
		}

		if err := addDocumentsBatched(ctx, store, logger, docs, opts.BatchSize); err != nil {
			return fmt.Errorf("index %s: %w", source, err)
		}
		totalChunks += len(docs)
		indexed++
		logger.Info("indexed",
			"path", source,
			"doc_type", docType,
			"title", doc.Title,
			"chunks", len(docs),
		)
	}

	logger.Info("ingest finished", "files", indexed, "chunks", totalChunks)
	return nil
}

func collectFiles(paths []string) ([]string, error) {
	seen := make(map[string]bool)
	var files []string

	add := func(p string) {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if seen[abs] {
			return
		}
		seen[abs] = true
		files = append(files, p)
	}

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if !isSupported(p) {
				return nil, fmt.Errorf("%s: unsupported file type", p)
			}
			add(p)
			continue
		}
		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			if isSupported(path) {
				add(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// addDocumentsBatched upserts documents in parallel batches. The store embeds
// each batch (Qdrant Cloud Inference) and writes it in a single upsert call.
func addDocumentsBatched(
	ctx context.Context,
	store vectorstores.VectorStore,
	logger *slog.Logger,
	docs []schema.Document,
	batchSize int,
) error {
	if batchSize <= 0 {
		batchSize = 32
	}

	count := (len(docs) + batchSize - 1) / batchSize
	if count == 0 {
		return nil
	}
	batches := make(chan []schema.Document, count)
	for i := 0; i < len(docs); i += batchSize {
		end := i + batchSize
		if end > len(docs) {
			end = len(docs)
		}
		batches <- docs[i:end]
	}
	close(batches)

	const workers = 4
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	record := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for batch := range batches {
				if _, err := store.AddDocuments(ctx, batch); err != nil {
					record(err)
				}
			}
		}()
	}

	wg.Wait()
	return firstErr
}

func hashString(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
