package main

const usageText = `rag — RAG indexer and semantic search for local git repositories

USAGE
  rag <command> [flags] [args]

COMMANDS
  index     Load a git repository, chunk it, and upsert embeddings into Qdrant
  search    Embed a query and return the top-K most similar chunks
  help      Print this message

Run "rag <command> -h" for command-specific flags.

ENVIRONMENT
  QDRANT_HOST         Qdrant endpoint (required).
                      Example: https://xxx.cloud.qdrant.io:6333
                      The "https://" scheme is added automatically if missing.
  QDRANT_API_KEY      API key for Qdrant Cloud (required for cloud clusters).
  QDRANT_COLLECTION   Target collection name (default: "project_code").
  HF_TOKEN            HuggingFace API token (required).
                      Used for sentence-transformers/all-MiniLM-L6-v2.
  RAG_BIN             Path to the rag binary, read by the git pre-commit hook.
                      Defaults to "rag" resolved via $PATH.

COMMAND: rag index

  Loads the repository, splits every supported file (.go, .md, .yaml, .json,
  .sql, etc.) into chunks, computes embeddings with all-MiniLM-L6-v2, and
  writes them to the configured Qdrant collection.

  Flags:
    --repo string         Path to the git repository to index (default ".")
    --changed             Index only files staged for the next commit.
                          Used by the pre-commit hook. Old chunks for each
                          staged file are deleted first, so the collection
                          stays consistent after edits and renames.
    --recreate            Delete the target collection before indexing.
                          Use for a clean rebuild after changing the chunker,
                          the embedding model, or the metadata schema.
    --batch-size int      Number of chunks per embedding/upsert batch
                          (default 50). Increase for faster indexing on a
                          stable network, decrease if you hit HF rate limits.
    --chunk-size int      Maximum chunk size in bytes (default 800).
                          Ignored by --changed, which uses the same splitter
                          as the full run.
    --chunk-overlap int   Overlap between consecutive chunks in bytes
                          (default 100). Helps preserve context across
                          function boundaries.

  Examples:
    rag index
    rag index --repo /Users/me/work/PROJECT_NAME
    rag index --recreate
    rag index --changed --repo "$(git rev-parse --show-toplevel)"

COMMAND: rag search

  Embeds the query with the same model used for indexing and asks Qdrant for
  the top-K most similar chunks. Results are printed to stdout as blocks
  separated by "--- result N (source: <path>) ---", ready to be pasted into
  an OpenCode session or piped into another tool.

  Flags:
    --limit int           Number of results to return (default 5).
                          Increase for broad exploratory queries; keep small
                          for prompt-augmentation where context budget matters.

  Arguments:
    <query>               Free-form natural language query. All positional
                          arguments are joined with spaces.

  Examples:
    rag search "where is auth middleware configured"
    rag search --limit 10 "how are chunks batched in the indexer"

BEHAVIOUR NOTES
  - All embeddings use sentence-transformers/all-MiniLM-L6-v2 (384 dims).
    Any client that queries the same collection must use the same model,
    otherwise query and document vectors live in different spaces. The
    mcp-server-qdrant MCP server, when configured with the same model,
    satisfies this requirement.
  - rag index without --changed does not clear the collection by default;
    existing points are upserted by their stable IDs. Use --recreate for a
    full reset, or --changed to reindex only what the next commit touches.
  - rag search prints results to stdout and diagnostics to stderr, so it is
    safe to redirect stdout into a file or pipe.

EXIT CODES
  0   Success.
  1   Any error: missing env vars, network failure, Qdrant or HF API error,
      invalid flags.
`
