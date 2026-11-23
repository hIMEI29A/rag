package main

const usageText = `rag — ingest and search a local library with Qdrant

USAGE
  rag <command> [flags] [args]

COMMANDS
  ingest    Extract, chunk and upsert files/directories into Qdrant
  search    Embed a query and return the top-K most similar chunks
  help      Print this message

Run "rag <command> -h" for command-specific flags.

PIPELINE
  rag ingests English literary texts (whole books) and technical
  documentation. Supported formats: .txt, .md, .epub, .fb2. Files are
  chunked, embedded locally with llama.cpp, and stored in a single Qdrant
  collection; each point carries source, doc_type (book|doc), title,
  author, chunk_index and content_hash so results can be filtered.

ENVIRONMENT
  LLAMA_EMBED_URL       llama.cpp server base URL (default http://127.0.0.1:8080).
                        Must be started with --embeddings.
  EMBED_MODEL           Model name sent to the server (default mxbai-embed-large-v1).
  EMBED_QUERY_PREFIX    Prompt prepended to queries only
                        (default "Represent this sentence for searching relevant passages: ").
  QDRANT_HOST           Qdrant endpoint (required). The "https://" scheme is
                        added automatically if missing.
  QDRANT_API_KEY        API key for Qdrant Cloud.
  QDRANT_COLLECTION     Default collection name when --collection is not given
                        (default "library").
  CHUNK_TOKENS          Max chunk size in tokens (default 512).
  CHUNK_OVERLAP_TOKENS  Overlap between chunks in tokens (default 64).

COMMAND: rag ingest

  Walks the given paths, extracts text, splits it into overlapping chunks and
  upserts them. Point IDs are deterministic, so re-running overwrites chunks
  instead of duplicating them; with --replace the file's old points are removed
  first, so shrinking a file leaves no stale chunks.

  Flags:
    --collection string    Qdrant collection name (default: QDRANT_COLLECTION or "library").
    --doc-type string      Override doc_type for every file (book|doc).
                           Default is inferred: .epub/.fb2 -> book, .txt/.md -> doc.
    --replace              Delete existing points per source first (default true).
    --batch-size int       Documents per upsert batch (default 32).
    --chunk-tokens int     Max chunk size in tokens (default 512).
    --chunk-overlap int    Overlap between chunks in tokens (default 64).

  Examples:
    rag ingest ~/library/books
    rag ingest --collection library --doc-type doc ./docs
    rag ingest --chunk-tokens 800 --chunk-overlap 100 ./books/novel.epub

COMMAND: rag search

  Embeds the query with the same model used for indexing and asks Qdrant for
  the top-K most similar chunks, printing each chunk with its metadata.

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
  - Embeddings are local and free: llama.cpp must be running the
    mxbai-embed-large-v1 GGUF with --embeddings (1024-dim, CLS pooling).
    Example:
      llama-server -m mxbai-embed-large-v1.Q4_K_M.gguf \
        --embeddings --pooling cls --host 127.0.0.1 --port 8080 -c 512
  - The same model must be used for ingest and search, otherwise query and
    document vectors live in different spaces.
  - rag search prints results to stdout and diagnostics to stderr.

EXIT CODES
  0   Success.
  1   Any error: missing env vars, embedding backend down, Qdrant error,
      invalid flags.
`
