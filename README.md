# rag

Local RAG pipeline for a personal library: it ingests **English literary texts
(whole books)** and **technical documentation**, chunks them, embeds them
locally, and stores the vectors in **Qdrant** for semantic search.

Budget = 0: embeddings run on a local **llama.cpp** server. There is no
HuggingFace and no paid API.

## How it works

```
files (.txt .md .epub .fb2)
        │  extract  (extract.go)
        ▼
   plain text + metadata (title, author)
        │  chunk    (chunk.go: paragraph/sentence-aware, code-fence safe)
        ▼
     chunks  ── embed (embed_llamacpp.go → local llama-server /v1/embeddings)
        ▼
   Qdrant collection (one collection, points filtered by doc_type)
```

Each point carries `source`, `doc_type` (`book`|`doc`), `title`, `author`,
`chunk_index` and `content_hash`. Point IDs are deterministic (UUIDv5 of
`source#chunk_index`), so re-ingesting a file overwrites its chunks instead of
duplicating them.

## Embedding backend (required)

Start llama.cpp with an embedding model and `--embeddings`. This project is
tuned for `mixedbread-ai/mxbai-embed-large-v1` (**1024-dim**, CLS pooling; a
retrieval prompt is added to queries only):

```bash
llama-server \
  -m /path/to/mxbai-embed-large-v1.Q4_K_M.gguf \
  --embeddings \
  --pooling cls \
  --host 127.0.0.1 \
  --port 8080 \
  -c 512
```

Verify it is up (a server started without `--embeddings` returns HTTP 501):

```bash
curl -s http://127.0.0.1:8080/v1/embeddings \
  -H 'Content-Type: application/json' \
  -d '{"input":"hello","model":"mxbai-embed-large-v1"}'
```

## Build

```bash
go build ./...
go install ./...     # installs the `rag` binary
```

## Usage

```bash
rag ingest --collection library ~/library/books   # whole directories
rag ingest --collection library --doc-type doc ./docs
rag ingest ./book.epub                             # single file

rag search --collection library "how does the protagonist change"
rag search --doc-type doc "how to configure the client"
rag search --limit 10 "binary quantization"
```

Supported formats: `.txt`, `.md`, `.epub`, `.fb2`.

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `LLAMA_EMBED_URL` | `http://127.0.0.1:8080` | llama.cpp base URL |
| `EMBED_MODEL` | `mxbai-embed-large-v1` | model name sent to the server |
| `EMBED_QUERY_PREFIX` | mxbai retrieval prompt | prompt prepended to queries only |
| `QDRANT_HOST` | — (required) | Qdrant endpoint (scheme added if missing) |
| `QDRANT_API_KEY` | — | API key for Qdrant Cloud |
| `QDRANT_COLLECTION` | `library` | default collection (overridden by `--collection`) |
| `CHUNK_TOKENS` | `512` | max chunk size in tokens |
| `CHUNK_OVERLAP_TOKENS` | `64` | overlap between chunks in tokens |

A local `.env` file is loaded if present; it is optional.

## Notes

- Ingest and search must use the **same** embedding model, otherwise query and
  document vectors live in different spaces.
- The Qdrant collection is created automatically on first ingest with
  cosine distance and the embedder's dimension (1024 for mxbai).
