# Plan — RAG pipeline for books + technical docs (budget 0)

Date: 2026-11-23
Branch: `feature/library-ingest` (off `dev`)
Status: in progress

## Goal

Repurpose `rag` from a code-repo indexer (git-hook driven, HuggingFace
embeddings) into a library ingester: chunk English literary texts (whole
books) and technical documentation, vectorize them, and store them in Qdrant.

## Constraints

- Budget = 0. No HuggingFace, no paid APIs.
- Embeddings come from a **local llama.cpp server** running
  `mxbai-embed-large-v1.Q4_K_M.gguf` with `--embeddings` (1024-dim, CLS
  pooling). The user starts/stops this server; we only talk to
  `http://127.0.0.1:8080`.
- Set aside (for now): the git pre-commit hook and code-repo indexing.
- Do not touch the `himei` user/environment.

## Decisions (from user)

- Embedding backend: same port 8080, restarted with mxbai + `--embeddings`.
- Formats: `.txt`, `.md`, `.epub`, `.fb2`.
- Layout: **single collection** + `doc_type` payload filter.
- Shape: evolve this repo on a new branch.

## Embedding contract (mxbai)

- Request: OpenAI-compatible `POST /v1/embeddings` `{"input": ..., "model": ...}`.
- Dim: 1024. Distance: cosine.
- Documents: no prefix. Queries: prefix
  `Represent this sentence for searching relevant passages: `.
- L2-normalize vectors before upsert.

## Components

- `embed_llamacpp.go` — `LlamaCppEmbedder` implementing goframe
  `embeddings.Embedder` (EmbedDocuments/EmbedQuery/EmbedQueries/GetDimension).
- `extract.go` — text extraction per format:
  - `.txt`/`.md`: read UTF-8.
  - `.epub`: zip -> container.xml -> OPF (title/author + spine) -> XHTML to text (goquery).
  - `.fb2`: XML -> book-title/author/body paragraphs (encoding/xml).
- `chunk.go` — robust chunker: paragraph/sentence-aware, token budget via
  heuristic tokenizer, overlap by trailing sentences; markdown-heading aware.
- `ingest.go` — walk paths, extract, chunk, attach metadata, embed and upsert
  in batches. Deterministic point IDs (UUIDv5 of source+chunk_index) for
  idempotency; optional delete-by-source for a clean re-index.
- `main.go` — dispatch `ingest` / `search` / `help`; env wiring.
- `search.go` — query (with mxbai query prefix) + optional `--doc-type` filter.
- Keep: `vstore.go`, `qdrant_util.go`, `tokenizer.go`, `usage.go` (rewritten).
- Remove: `embedding.go` (HF), `indexer.go` (git loader).

## Metadata per point

`source`, `doc_type` (book|doc), `title`, `author`, `chunk_index`,
`content_hash`, `id` (deterministic UUID).

## Environment

- `LLAMA_EMBED_URL` (default http://127.0.0.1:8080)
- `EMBED_MODEL` (default mxbai-embed-large-v1)
- `EMBED_DIM` (default 1024)
- `EMBED_QUERY_PREFIX` (default the mxbai prompt)
- `QDRANT_HOST`, `QDRANT_API_KEY`, `QDRANT_COLLECTION` (default `library`)
- `CHUNK_TOKENS` (default 512), `CHUNK_OVERLAP_TOKENS` (default 64)

## Verification

- `go build ./...`, `go vet ./...`, `gofmt -l .`
- End-to-end once the user starts the embed server:
  `rag ingest <dir>` then `rag search "<query>"`.
