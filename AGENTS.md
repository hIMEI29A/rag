# AGENTS.md

`rag` is a Go CLI that ingests a personal library of **books** (`.epub`,
`.fb2`, `.txt`) and **technical documentation** (`.md`, `.txt`) into a single
Qdrant collection and runs semantic search over it. It is a local, budget-zero
replacement for the old HuggingFace + code-repo-indexer version.

## Layout

- Flat `package main` at the repo root (module `github.com/hIMEI29A/rag`,
  Go 1.27). There is **no** `cmd/` directory.
- `main.go` — CLI dispatch + env wiring. `ingest.go` — walk/extract/chunk/upsert.
  `extract.go` — `.txt/.md/.epub/.fb2` → text. `chunk.go` — structure-aware
  chunker. `embed_llamacpp.go` — embeddings via local llama.cpp HTTP.
  `vstore.go` — Qdrant store construction. `qdrant_util.go` — raw Qdrant REST
  helpers (delete points by `source`, drop collection) that bypass the
  `sevigo/goframe` wrapper. `tokenizer.go` — heuristic tokenizer used only for
  chunk sizing. `search.go` — query path. `usage.go` — help text.

## Commands

```bash
go run . ingest <path...>     # extract + chunk + upsert
go run . search "<query>"     # top-K semantic search
go build ./... && go test ./... && go vet ./...
```

- Tests: `go test ./...` (chunker + extractors; no network needed).
- `gofmt -l .`, `go vet ./...` and `go test ./...` are all expected to be clean.

## Embedding backend (the main gotcha)

- All embeddings come from a **local llama.cpp server** started with
  `--embeddings`, running `mxbai-embed-large-v1` (1024-dim, CLS pooling). `rag`
  calls its OpenAI-compatible `POST /v1/embeddings` at `LLAMA_EMBED_URL`
  (default `http://127.0.0.1:8080`).
- A server started **without** `--embeddings` returns **HTTP 501**; `rag`
  surfaces that via `GetDimension` (a readiness probe) with a hint to restart.
- The model uses **CLS pooling** and a **query-only** prompt
  (`EMBED_QUERY_PREFIX`, default `Represent this sentence for searching relevant passages: `).
  Documents are embedded with no prefix. Keep this asymmetric — it affects
  retrieval quality.
- `rag` normalises vectors to unit length before upsert; Qdrant distance is
  cosine. The collection is auto-created with size = `embedder.GetDimension()`.
- Ingest and search **must** use the same model or vectors won't match.
- Do not touch other users' environments (e.g. `/Users/himei`); you only talk to
  the server over HTTP. Use the machine's `my_curl`
  (`/Users/aiagent/homebrew/opt/curl/bin/curl`); the system `curl` is killed by
  the sandbox.

## Setup notes

- `.env` is optional (loaded via godotenv; missing is not fatal). `QDRANT_HOST`
  is required; the scheme is added automatically if missing.
- `QDRANT_COLLECTION` defaults to `library`.
- Env: `LLAMA_EMBED_URL`, `EMBED_MODEL`, `EMBED_QUERY_PREFIX`, `QDRANT_HOST`,
  `QDRANT_API_KEY`, `QDRANT_COLLECTION`, `CHUNK_TOKENS`,
  `CHUNK_OVERLAP_TOKENS`. See `usage.go` / `README.md`.

## Ingest behaviour

- Point IDs are deterministic: **UUIDv5 of `source#chunk_index`** (via
  `uuid.NewSHA1`), and goframe uses `Metadata["id"]` as the point ID. This makes
  re-ingest idempotent. With `--replace` (default) the file's prior points are
  also deleted by `source` first, so shrinking a file leaves no stale chunks.
- Metadata per point: `source`, `doc_type`, `title`, `author` (when present),
  `chunk_index`, `content_hash`, `id`.
- `doc_type` is inferred (`.epub/.fb2` → `book`, `.txt/.md` → `doc`) and can be
  forced with `--doc-type`. `search --doc-type` filters on it.
- The collection is chosen with `--collection` (falls back to
  `QDRANT_COLLECTION`, then `library`). Do not reuse a collection whose vector
  dimension differs from the current embedder.

## Documentation debt / notes

- `AGENTS.md` and `README.md` reflect the new native-ingest pipeline; anything
  referencing the git pre-commit hook or HuggingFace is historical.
- `qdrant_util.go` talks to Qdrant's REST API directly because goframe exposes
  only document-level operations.
