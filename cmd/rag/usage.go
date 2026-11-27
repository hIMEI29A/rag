// usage.go holds the CLI's help text. It is printed by `rag help` (and by the
// no-argument and unknown-command paths) to stdout.
package main

const usageText = `rag — ingest and search a personal library with Qdrant

USAGE
  rag <command> [flags] [args]

COMMANDS
  ingest    Extract, chunk and upsert files/directories into Qdrant
  search    Return the top-K chunks most similar to a query
  help      Print this message

Run "rag <command> -h" for command-specific flags.

PIPELINE
  rag ingests English literary texts (whole books) and technical
  documentation. Supported formats: .txt, .md, .epub, .fb2, .pdf. Files are
  chunked and upserted into a single Qdrant collection; each point carries the
  chunk text plus source, doc_type (book|doc), title, author, chunk_index and
  content_hash so results can be filtered.

  Embeddings are produced server-side by Qdrant Cloud Inference with a single
  free-tier model, so no local embedding service is required. Ingest and search
  MUST use the same model, and the collection's vector size MUST equal EMBED_DIM.

ENVIRONMENT
  EMBED_MODEL           Qdrant Cloud Inference model
                        (default intfloat/multilingual-e5-small).
  EMBED_DIM             Model output dimension; must match the collection
                        (default 384).
  QDRANT_HOST           Qdrant endpoint (required). The "https://" scheme is
                        added automatically if missing.
  QDRANT_API_KEY        API key for Qdrant Cloud.
  QDRANT_COLLECTION     Default collection name when --collection is not given
                        (default "library").
  CHUNK_TOKENS          Max chunk size in tokens (default 512).
  CHUNK_OVERLAP_TOKENS  Overlap between chunks in tokens (default 64).

COMMAND: rag ingest

  Walks the given paths, extracts text, splits it into overlapping chunks and
  upserts them. Qdrant Cloud Inference embeds each chunk server-side. Point IDs
  are deterministic, so re-running overwrites chunks instead of duplicating
  them; with --replace the file's old points are removed first, so shrinking a
  file leaves no stale chunks.

  Flags:
    --collection string    Qdrant collection name (default: QDRANT_COLLECTION or "library").
    --doc-type string      Override doc_type for every file (book|doc).
                           Default is inferred: .epub/.fb2 -> book,
                           .txt/.md/.pdf -> doc.
    --replace              Delete existing points per source first (default true).
    --batch-size int       Documents per upsert batch (default 32).
    --chunk-tokens int     Max chunk size in tokens (default 512).
    --chunk-overlap int    Overlap between chunks in tokens (default 64).

  Examples:
    rag ingest ~/library/books
    rag ingest --collection library --doc-type doc ./docs
    rag ingest --chunk-tokens 800 --chunk-overlap 100 ./books/novel.epub

COMMAND: rag search

  Embeds the query server-side with the same model used for indexing and asks
  Qdrant for the top-K most similar chunks, printing each chunk with its
  metadata.

  Flags:
    --collection string    Qdrant collection name (default: QDRANT_COLLECTION or "library").
    --limit int            Number of results (default 5).
    --doc-type string      Restrict to a doc_type (book|doc).

  Arguments:
    <query>               Free-form natural language query (positional args joined).

  Examples:
    rag search "how does the protagonist change"
    rag search --doc-type doc "how to configure the client"
    rag search --limit 10 "binary quantization in vector search"

NOTES
  - Embeddings come from Qdrant Cloud Inference (free-tier models), embedded
    server-side during both ingest and search. No local server is needed.
  - The same model MUST be used for ingest and search, and the collection's
    vector size MUST equal EMBED_DIM, otherwise query and document vectors live
    in different spaces.
  - rag enforces that pair: before writing or searching it reads the
    collection's vector size and refuses a collection that does not match
    EMBED_DIM, so a mismatched collection is never mutated or queried. Ingest
    checks before the first --replace deletion; search never creates a
    collection.
  - rag search prints results to stdout and diagnostics to stderr.

EXIT CODES
  0   Success.
  1   Any error: missing env vars, Qdrant error, invalid flags.
`
