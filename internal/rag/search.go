// search.go implements the `rag search` subcommand: it asks the Qdrant
// vectorstore for the top-K chunks most similar to a natural-language query.
//
// Query embedding runs server-side in Qdrant Cloud Inference (see
// qdrant_cloud.go), so this file contains no model or HTTP logic of its own.
// Optional metadata filters (for example doc_type) are passed through to Qdrant.
package rag

import (
	"context"
	"fmt"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// SearchSimilar embeds query through the store (Qdrant Cloud Inference) and
// returns the top-K most similar chunks. A non-positive limit defaults to 5; an
// empty query is an error. Optional opts are passed through to the store as
// metadata filters.
func SearchSimilar(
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
