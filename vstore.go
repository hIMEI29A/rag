package main

import (
	"log/slog"

	"github.com/sevigo/goframe/embeddings"
	"github.com/sevigo/goframe/vectorstores"
	"github.com/sevigo/goframe/vectorstores/qdrant"
)

func NewVectorStore(collectionName string, logger *slog.Logger, embedder embeddings.Embedder, host string, apiKey string) (vectorstores.VectorStore, error) {
	return qdrant.New(
		qdrant.WithEmbedder(embedder),
		qdrant.WithCollectionName(collectionName),
		qdrant.WithLogger(logger),
		qdrant.WithBatchSize(100),
		qdrant.WithHost(host),
		qdrant.WithAPIKey(apiKey),
		qdrant.WithBinaryQuantization(true),
		qdrant.WithPayloadIndex("source", "chunk_type"),
	)
}
