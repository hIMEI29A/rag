# AGENTS.md

`rag` is a Go CLI that indexes a local git repo into a Qdrant vector DB with
HuggingFace embeddings and runs semantic search. It backs OpenCode sessions
via the `mcp-server-qdrant` MCP server and is also invoked by a git
pre-commit hook.

## Layout

- Flat `package main` at the repo root (module `github.com/hIMEI29A/rag`,
  Go 1.27). There is **no** `cmd/` directory.
- `main.go` — CLI dispatch + env/flag wiring. `indexer.go` — full & incremental
  indexing. `search.go` — query. `embedding.go` — HuggingFace embedder.
  `tokenizer.go` — heuristic tokenizer. `vstore.go` — Qdrant store construction.
  `qdrant_util.go` — raw Qdrant REST helpers (delete points / collection),
  which bypass the `sevigo/goframe` wrapper because it only exposes
  document-level ops.

## Commands

```bash
go run . index [--recreate] [--changed]   # index the current repo
go run . search [--limit N] <query>        # top-K semantic search
go build ./... && go install ./...         # build / install
```

- `go install ./...` produces a `rag` binary (gitignored; not tracked in-repo).
- **No tests exist.** Verification is `go build ./...` and `go vet ./...`.
- `gofmt -l .` currently flags `main.go` and `indexer.go` — run `gofmt -w` after editing.
- `go vet ./...` currently reports one issue: `usage()` uses `fmt.Println(usageText)`
  with a trailing newline (redundant-newline). Pre-existing; fix if you touch it.

## Setup / gotchas

- `main()` calls `godotenv.Load()` and **fatal-exits if `.env` is missing**, so
  *every* command — including `rag help` — needs a `.env` in the current working
  directory. Run from the repo root. Do not read or commit `.env`.
- Required env: `QDRANT_HOST` (scheme auto-added), `HF_TOKEN`.
  Optional: `QDRANT_API_KEY`, `QDRANT_COLLECTION` (default `project_code`),
  `RAG_BIN` (hook binary path, default `rag`).
- Embeddings are fixed to `sentence-transformers/all-MiniLM-L6-v2` (384 dims).
  **Any client querying the collection (e.g. mcp-server-qdrant) must use the
  same model**, otherwise vectors live in different spaces.
- Indexed extensions are hardcoded in `indexer.go`:
  `.go .md .json .yaml .yml`. Ignore the `.sql` mention in `usage.go` — it is stale.

## Indexing behavior

- `--changed` reads staged files via `git diff --cached --name-only --diff-filter=ACMR`,
  deletes existing points by payload key `source`, then re-adds — so it is the
  hook's path. Full `index` does **not** clear the collection (only `--recreate`
  calls `deleteCollection`); use `--recreate` to drop it first.
- Chunks carry `source` (relative path) and, for `--changed`, `chunk_index`.
  The Qdrant collection has payload indexes on `source` and `chunk_type` and
  binary quantization enabled (`vstore.go`).

## Pre-commit hook

- Template lives at `_git/hooks/pre-commit` (tracked). It is **not** installed
  automatically — copy it to `.git/hooks/pre-commit`.
- Its `go run` fallback points at `$REPO_ROOT/cmd/rag`, which does not exist
  (the package is at the root). The primary path (`rag` on `$PATH`) is correct;
  the fallback is stale.
