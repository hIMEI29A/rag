// search.go implements the `rag search` subcommand: it embeds a natural
// language query with the same local llama.cpp model used for indexing and asks
// the Qdrant vectorstore for the top-K most similar chunks.
//
// Query embedding (including the mxbai query prompt) is handled by the
// LlamaCppEmbedder wired into the store in main.go, so this file contains no
// model or HTTP logic of its own. Optional metadata filters (for example
// doc_type) are passed through to Qdrant.
package main

import (
	"context"
	"fmt"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

func searchSimilar(
	ctx context.Context,
	store vectorstores.VectorStore,
	query string,
	limit int,
	opts ...vectorstores.Option,
) ([]schema.Document, error) {
	if query == "" {
		return nil, fmt.Errorf("query is empty")
	}
	if limit <= 0 {
		limit = 5
	}

	docs, err := store.SimilaritySearch(ctx, query, limit, opts...)
	if err != nil {
		return nil, fmt.Errorf("similarity search: %w", err)
	}

	return docs, nil
}
