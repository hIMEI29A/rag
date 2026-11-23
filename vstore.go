package main

import (
	"log/slog"
	"net/url"

	"github.com/sevigo/goframe/embeddings"
	"github.com/sevigo/goframe/vectorstores"
	"github.com/sevigo/goframe/vectorstores/qdrant"
)

func NewVectorStore(collectionName string, logger *slog.Logger, embedder embeddings.Embedder, qdrantURL url.URL, apiKey string) (vectorstores.VectorStore, error) {
	// WithURL keeps the parsed host/port intact; goframe derives the gRPC
	// target from url.Hostname()/Port(). Passing a full URL (with scheme)
	// through WithHost corrupts that target ("too many colons in address"),
	// so the scheme is used only to drive WithTLS here.
	return qdrant.New(
		qdrant.WithEmbedder(embedder),
		qdrant.WithCollectionName(collectionName),
		qdrant.WithLogger(logger),
		qdrant.WithBatchSize(100),
		qdrant.WithURL(qdrantURL),
		qdrant.WithTLS(qdrantURL.Scheme == "https"),
		qdrant.WithAPIKey(apiKey),
		qdrant.WithBinaryQuantization(true),
		qdrant.WithPayloadIndex("source", "doc_type", "chunk_type"),
	)
}
