# R003 — dimension/collection guard + collection configuration docs

Date: 2026-11-25 · Task: R003 · Outcome: done

## Problem

The embedding contract (constitution §XI) requires that a collection whose
vector size differs from the configured model's dimension is **not reused,
written to, or searched**. Until now `rag` only *created* collections with
`EMBED_DIM`; it never checked an existing one. A mismatched collection therefore
failed late and opaquely (Qdrant `Wrong input: vector dimension error` on upsert,
a dimension error on query), and with `--replace` the per-file `source` deletion
runs over raw REST *before* the store is touched — so the first file's points
would have been deleted before the failure surfaced.

## Guard semantics (implemented)

- `CloudStore.EnsureCollection(ctx)` (exported) reads `GET /collections/{name}`,
  parses `result.config.params.vectors`, and:
  - missing → creates the collection (cosine, `EMBED_DIM`, binary quantization)
    and creates the `source` / `doc_type` keyword indexes;
  - existing, size == `EMBED_DIM` → ensures the indexes;
  - existing, size != `EMBED_DIM` → returns an error naming the collection, its
    size, the model and `EMBED_DIM`, before any index or point write.
  - named-vector collections → error (the CLI writes one unnamed vector).
- `ingestPaths` calls `EnsureCollection` **before** the first `--replace`
  deletion, so a mismatched collection is never mutated. The store keeps the
  same check inside `AddDocuments` as defence in depth.
- Search uses `ensureSearchable`: same size check, but it never creates a
  collection — a missing collection is an error pointing at `rag ingest`.
- Successful checks are cached per store (`ensured` / `verified`), so the extra
  GET happens once per command.

## Files

- `internal/rag/qdrant_cloud.go` — `EnsureCollection`, `ensureSearchable`,
  `collectionVectorSize`, `checkDimension`, `parseCollectionVectorSize`.
- `internal/rag/vstore.go` — `VectorStore` interface (goframe store +
  `EnsureCollection`); `NewVectorStore` returns it.
- `internal/rag/ingest.go` — pre-flight `EnsureCollection` before deletions.
- `internal/rag/usage.go`, `README.md`, `AGENTS.md` — collection configuration
  (size/distance/quantization/indexes) and the guard documented.
- Tests: mismatch on ingest/search, missing collection on search, named vectors,
  response parsing table, and "guard fails → zero deletes, zero upserts".

## Verification

- `make check` green: gofmt clean, build, vet, golangci-lint 0 issues,
  `go test -race -cover` passes, `internal/rag` 93.8%.
- Live, read-only: `rag search --collection tech …` returns on-topic hits (the
  real collection-info shape parses: 384-dim).
- Live, negative: `rag search --collection library_test …` now fails with
  `collection "library_test" stores 1024-dimensional vectors but model
  "intfloat/multilingual-e5-small" has dimension 384 (EMBED_DIM); refusing to use
  it` — the pre-existing `library_test` collection is 1024-dim and is now
  guarded instead of producing a raw Qdrant error.

## Notes / risks

- `rag ingest` on a path whose files all yield no text now creates the empty
  collection (the guard runs before extraction-time skips). Harmless and
  consistent with "first ingest creates the collection".
- The guard is read-then-write, not atomic: a collection resized/recreated
  between the check and the write is still rejected by Qdrant itself.

## Acceptance (2026-11-25)

Accepted by TeamLead after independent verification: the guard is enforced
(`EnsureCollection` / `ensureSearchable`), `ingestPaths` validates the collection
**before** the first `--replace` delete, the tests cover the mismatch / missing /
named-vector paths, and `make check` is green (`internal/rag` 93.8%). Committed
as `85d31b7` on `feature/library-ingest`.

### TDD deviation (constitution §II)

R003 was delivered **test-after**: the implementation was written before (or
alongside) the tests, and **no RED evidence** (a test failing for the expected
reason *before* implementation) was produced. Principle II is non-negotiable, so
this is a **recorded, accepted one-off exception** — not a silent pass.

Reason: the process that should have forced the RED step was missing — the
`qi-build` procedure had no RED step and the Coder's config did not reference
the constitution. Both were fixed on 2026-11-25 (`qi-build`,
`qi-iteration-protocol`, `agents/coder.md`); future tasks MUST show RED evidence
and MUST NOT touch docs/plans/`README.md` (Keeper owns those).
