package rag

import (
	"log/slog"
	"net/url"

	"github.com/sevigo/goframe/vectorstores"
)

// NewVectorStore builds the vector store used by the ingest and search
// commands. It returns a Qdrant store backed by Qdrant Cloud Inference: Qdrant
// embeds documents and queries server-side with the named model, so the CLI
// performs no local embedding. It is a package-level factory so tests can
// substitute an in-memory store without a live Qdrant server.
//
// model and dimension MUST describe the same Cloud Inference model, and the
// collection's vector size MUST equal dimension.
func NewVectorStore(collectionName string, logger *slog.Logger, model string, dimension int, qdrantURL url.URL, apiKey string) (vectorstores.VectorStore, error) {
	return NewCloudStore(collectionName, model, dimension, qdrantURL, apiKey, logger)
}
