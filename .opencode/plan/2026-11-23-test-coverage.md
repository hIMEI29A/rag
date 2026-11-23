# Test coverage for the `rag` CLI

Date: 2026-11-23
Branch: feature/library-ingest

## Goal
Raise automated test coverage of every Go source file in the repo from
~29.6% to the maximum practical level, without a live Qdrant or llama.cpp
server.

## Approach
- Standard-library `testing` only (no new direct dependencies).
- Fakes for the two network edges:
  - `stubStore` implements `vectorstores.VectorStore` in memory.
  - `httptest.Server` stands in for llama.cpp `/v1/embeddings` and for the
    Qdrant REST endpoints used by `qdrant_util.go`.
- One minimal production seam: `var openVectorStore = NewVectorStore` in
  `main.go`, used by `cmdIngest`/`cmdSearch`, so the CLI wiring can be tested
  with the in-memory store. No behaviour change.

## Files added
- `helpers_test.go`     — stubStore + fake embedding backend
- `chunk_test.go`       — chunker helpers and edge cases
- `embed_llamacpp_test.go` — embedder over httptest (batching, errors, L2)
- `extract_test.go`     — .txt/.md/.epub/.fb2, charsets, error paths
- `qdrant_util_test.go` — delete-by-source / delete-collection REST calls
- `ingest_test.go`      — collectFiles, ingestPaths, batched upsert
- `main_test.go`        — run/flags/helpers/output and end-to-end wiring
- `coverage_extra_test.go` — main(), vstore, oversized blocks, extra errors

## Result
`go test ./...` — 115 tests, `-race` clean, **97.8%** statement coverage
(`gofmt`, `go vet`, `go build` clean). The remaining ~2% are defensive
branches that cannot be triggered without fault injection (e.g.
`json.Marshal` of a fixed map failing, `http.NewRequest` with a valid URL
failing).
