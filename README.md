# rag

Local rag-system for `zamnius` project development.


## Usage

```bash
chmod +x _git/hooks/pre-commit
cp _git/hooks/pre-commit /path/to/project/.git/hooks/pre-commit
go install ./...
```

```go
// # Commands
//
//      rag index [flags]   — load the repository, split it into chunks, and upsert
//                            them into Qdrant. Flags:
//                          --changed only staged files are reindexed;
//                          --recreate the collection is dropped and rebuilt from scratch.
//      rag search [flags] <query>
//                          — embed the query and return the top-K most similar
//                            chunks from Qdrant, including their source paths.
//
// # Environment
//
// The utility reads the following environment variables:
//
//      QDRANT_HOST       — Qdrant endpoint, e.g. https://xxx.cloud.qdrant.io:6333
//                          (scheme is added automatically if missing).
//      QDRANT_API_KEY    — API key for Qdrant Cloud.
//      QDRANT_COLLECTION — collection name (default: "project_code").
//      HF_TOKEN          — HuggingFace API token used to call the inference API.
//
// # Embeddings
//
// All embeddings are produced by sentence-transformers/all-MiniLM-L6-v2
// via the HuggingFace Inference API. The same model must be used by any
// client that queries the collection (for example, the mcp-server-qdrant
// MCP server plugged into OpenCode), otherwise query and document vectors
// will live in different spaces.
//
// # Git pre-commit hook
//
// Install .git/hooks/pre-commit to keep the index fresh. The hook calls
//
//      rag index --changed --repo "$(git rev-parse --show-toplevel)"
//
// which reindexes only the files staged for the current commit, deleting
// their previous chunks from Qdrant first so the collection never
// accumulates stale content.
```

