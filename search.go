// search.go implements the `rag search` subcommand: it embeds a natural
// language query with sentence-transformers/all-MiniLM-L6-v2 and asks the
// Qdrant vectorstore for the top-K most similar chunks.
//
// The function is intentionally a thin wrapper around
// vectorstores.VectorStore.SimilaritySearch. Query embedding is handled by
// the HuggingFaceEmbedder wired into the store at construction time in
// main.go, so this file contains no model or HTTP logic of its own. Any
// future result post-processing (reranking, deduplication, score
// thresholding, formatting for the OpenCode agent) belongs here.
//
// This path is what a user or the OpenCode agent exercises when it needs
// project context that is not already in the working tree — for example,
// "where is auth middleware configured" — while the index itself is
// produced by indexer.go and kept fresh by the pre-commit hook.
package main

import (
	"context"
	"fmt"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

func searchSimilar(ctx context.Context, store vectorstores.VectorStore, query string, limit int) ([]schema.Document, error) {
	if query == "" {
		return nil, fmt.Errorf("query is empty")
	}
	if limit <= 0 {
		limit = 5
	}

	docs, err := store.SimilaritySearch(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("similarity search: %w", err)
	}

	return docs, nil
}
