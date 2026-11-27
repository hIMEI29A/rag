// Package rag is the collection creator's reusable core. It extracts text from
// books (.epub/.fb2/.txt) and technical documentation (.md/.txt/.pdf), chunks
// it, and ingests the chunks into a Qdrant collection through a store backed by
// Qdrant Cloud Inference. It also provides the semantic-search query path, the
// heuristic tokenizer used only for chunk sizing, and a read-only keep-alive
// pinger for the Qdrant cluster.
//
// Embeddings come from Qdrant Cloud Inference (budget = 0): Qdrant embeds both
// documents (on upsert) and queries (on search) server-side with a single
// free-tier model, so no local embedding service is required. Ingest and search
// MUST use the same named model, and a collection's vector size MUST equal that
// model's dimension; see DefaultEmbedModel and DefaultEmbedDim. The store
// enforces the pair by refusing a collection whose vector size does not match.
//
// This package is a pure library: it reads no process environment and holds no
// CLI state. The command-line entry point, flag parsing, usage text and every
// environment read live in cmd/rag; the serverless bot wires NewPinger and
// NewCloudStore from cmd/api.
//
// The main entry points are:
//
//   - IngestPaths — the ingest pipeline (extract, chunk, upsert);
//   - SearchSimilar — the query path;
//   - NewVectorStore / NewCloudStore — the Qdrant Cloud Inference store;
//   - NewPinger — the read-only keep-alive.
package rag
