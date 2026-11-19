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
