# T005 — Move the rag CLI entry point into `cmd/rag`

Date: 2026-11-27
Task: T005 (Refactors)
Branch: `feature/library-ingest` (used temporarily at the user's request)
Status: accepted 2026-11-27; plan committed 8b0ae8d, implementation committed 50bd023.

## Context

`internal/rag` currently mixes a reusable library (extraction, chunking, the
ingest pipeline, the Qdrant Cloud store, the tokenizer, the keep-alive pinger)
with the CLI process entry point: `Main`, `run`, the flag types, `cmdIngest` /
`cmdSearch`, the usage text, and every environment read. `cmd/rag/main.go` is a
13-line shim that only calls `rag.Main()`.

That is the opposite of `cmd/api`, which is a self-contained wiring layer
(`main`, `run`, `loadConfig`, `getenvDefault`, `envInt`, `normalizeQdrantURL`)
over an `internal/` library. `internal/rag` must stay importable as a library:
`cmd/api` imports `rag.NewPinger` and `rag.NewCloudStore`.

## Decision

Mirror the `cmd/api` shape for `cmd/rag`:

- `cmd/rag` owns the process entry point: `main`, dispatch, flags, usage text,
  output formatting and every environment read (`godotenv.Load`, `QDRANT_HOST`,
  `QDRANT_API_KEY`, `QDRANT_COLLECTION`, `EMBED_MODEL`, `EMBED_DIM`,
  `CHUNK_TOKENS`, `CHUNK_OVERLAP_TOKENS`).
- `internal/rag` becomes a pure library: extraction, chunking, the ingest
  pipeline, the Qdrant Cloud store, the tokenizer, the keep-alive pinger, and
  the embedding-contract constants.

The CLI entry point is *process wiring*, not business logic, so this does not
conflict with constitution §IV ("no business logic lives in `cmd/`").

### Symbol moves (`internal/rag` → `cmd/rag`)

`Main`, `run`, `ingestFlags`/`newIngestFlags`, `searchFlags`/`newSearchFlags`,
`cmdIngest`, `cmdSearch`, `wantsHelp`, `ignoreErrHelp`, `resultHeader`,
`usage`, `usageText`, `getenvDefault`, `envInt`, `normalizeQdrantURL`,
`embedModelName`, `embedDim`, `defaultCollectionName`, the `qdrantBaseURL` /
`qdrantAPIKey` package globals, and the `openVectorStore` test seam.

`internal/rag/main.go` and `internal/rag/usage.go` are deleted; the package doc
moves to a new `internal/rag/doc.go` describing the library only (it points at
`cmd/rag` for the CLI).

### Library API changes (required by the move)

- `ingestOptions` → `IngestOptions`; `ingestPaths` → `IngestPaths`.
- `IngestOptions` gains `QdrantBaseURL` and `QdrantAPIKey`; `ingestPaths` no
  longer reads package globals for `deletePointsBySource` — the CLI passes the
  values in. The library must not depend on process-wide env state.
- `searchSimilar` → `SearchSimilar`.
- `defaultEmbedModel` / `defaultEmbedDim` → `DefaultEmbedModel` /
  `DefaultEmbedDim`, the single source of the embedding contract. `cmd/rag` uses
  them instead of re-declaring the constants. `cmd/api` keeps its own copy
  (unchanged by this task).

`NewVectorStore`, `VectorStore`, `NewHeuristicTokenizer`, `NewCloudStore` and
`Pinger` are already exported and unchanged.

### Tests

CLI tests move to `cmd/rag` (package `main`): all of `internal/rag/main_test.go`
plus the CLI cases in `internal/rag/coverage_extra_test.go`
(`TestCmdIngestFlagError`, `TestCmdSearchFlagError`, `TestCmdIngestStoreError`,
`TestMainFunction`, `TestMainExitsOnError`, `TestRunBadQdrantURL`).

The moved tests need scaffolding that currently lives in `internal/rag` test
files (`stubStore`, `discardLogger`, `errBoom`, `writeFile`, `newDeleteCounter`,
`captureStdout`, `captureOutput`, `swapStore`). Go test helpers are
package-private, so `cmd/rag` gets its own copy of the ones it needs. No new
package is introduced (§IV): the fake is small and stable, and its conformance
to `rag.VectorStore` is compiler-checked. `internal/rag` keeps its own copy for
its library tests.

Library tests that relied on the `qdrantBaseURL` / `qdrantAPIKey` globals
(`ingest_test.go`, the library cases in `coverage_extra_test.go`) are updated to
set the new `IngestOptions` fields instead.

### TDD

Constitution §II: the moved tests are written into `cmd/rag` first and confirmed
to fail to build (the target API does not exist yet) — that is RED. The
production move follows, then GREEN. This is a behaviour-preserving refactor:
the existing suite is the specification and must not change in meaning.

## Out of scope

- `cmd/api` (its own `defaultEmbedModel` / `defaultEmbedDim` and env helpers
  stay as they are).
- Any behaviour change to `ingest` / `search` flags, output, or env handling.
- New dependencies or new packages/layers.

## Acceptance criteria

1. `cmd/rag` holds `main`, dispatch, flags, `cmdIngest` / `cmdSearch`, usage,
   and all env wiring; `go run ./cmd/rag help` prints the same usage text.
2. `internal/rag` has no `Main`, `run`, `usage`, `usageText`, flag types,
   `cmd*` functions, `resultHeader`, `wantsHelp`, `ignoreErrHelp`,
   `getenvDefault`, `envInt`, `normalizeQdrantURL`, `embedModelName`,
   `embedDim`, `defaultCollectionName`, `qdrantBaseURL`, `qdrantAPIKey`, or
   `openVectorStore`.
3. `IngestOptions` / `IngestPaths` / `SearchSimilar` exported;
   `IngestOptions.QdrantBaseURL` / `QdrantAPIKey` carry the delete endpoint;
   `DefaultEmbedModel` / `DefaultEmbedDim` exported; no library code reads
   process env.
4. `cmd/api` unchanged and still compiles.
5. CLI behaviour identical: same flags, defaults, env vars, stdout/stderr split,
   exit codes.
6. `make check` green (gofmt, build, vet, golangci-lint 0, `go test -race ./...`).
7. `README.md` layout section and `AGENTS.md` reflect the new structure.
8. No new `go.mod` dependency; no new package.

## Verification

```
gofmt -l .
go build ./...
go vet ./...
golangci-lint run ./...
go test -race ./...
make check
go run ./cmd/rag help
go run ./cmd/rag                 # prints usage, exit 0
grep -rn "func Main\|qdrantBaseURL\|usageText" internal/rag   # expect nothing
git diff --stat
```

## Risks

- `internal/rag` tests touch the qdrant globals; the threading change touches
  several library tests. Mitigation: mechanical, compiler-checked.
- Coverage is not a gate, but keep `internal/rag` and `cmd/rag` tests meaningful
  rather than deleting cases.
- The branch already carries unrelated accepted work; T005 adds to it.
