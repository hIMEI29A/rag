# rag

RAG pipeline for a personal library: it ingests **English literary texts
(whole books)** and **technical documentation**, chunks them, embeds them, and
stores the vectors in **Qdrant** for semantic search.

Budget = 0: embeddings come from **Qdrant Cloud Inference** (free-tier models,
embedded server-side during both ingest and search). There is no local embedding
service, no llama.cpp, and no paid API.

## Layout

- `cmd/rag` — the collection creator CLI entry point (`ingest`, `search`):
  command dispatch, flag parsing, usage text and all environment wiring.
- `cmd/api` — the Vercel Go server (`/api/post`, `/api/webhook`); placeholders
  until the publishing bot tasks land.
- `internal/rag` — the reusable core library (extraction, chunking, the ingest
  pipeline, the Qdrant Cloud Inference store, the tokenizer, the keep-alive
  pinger); it reads no process environment.
- `internal/retrieval` — the multi-collection retrieval layer (query each
  configured collection, return top-K chunks per collection).
- `internal/prompt` — the generation recipe (loader) and prompt assembler
  (system + user prompt).

## How it works

```
files (.txt .md .epub .fb2 .pdf)
        │  extract  (extract.go)
        ▼
   plain text + metadata (title, author)
        │  chunk    (chunk.go: paragraph/sentence-aware, code-fence safe)
        ▼
     chunks  ── upsert + embed (qdrant_cloud.go → Qdrant Cloud Inference)
        ▼
   Qdrant collection (one collection, points filtered by doc_type)
```

Each point carries the chunk text under `content` plus `source`, `doc_type`
(`book`|`doc`), `title`, `author`, `chunk_index` and `content_hash`. The chunk
text is stored in the payload because Qdrant does not persist the inference
input. Point IDs are deterministic (UUIDv5 of `source#chunk_index`), so
re-ingesting a file overwrites its chunks instead of duplicating them.

## Embedding backend: Qdrant Cloud Inference

Embeddings are generated server-side by **Qdrant Cloud Inference** with a single
free-tier model. The default is `intfloat/multilingual-e5-small` (**384-dim**,
multilingual → good for EN+RU). Enable Cloud Inference for the cluster and pick
the model in the Qdrant Cloud console's *Inference* tab.

Two rules are load-bearing and enforced by configuration:

- ingest and query MUST use the **same** model, or their vectors live in
  different spaces;
- the collection's vector size MUST equal the model's dimension (`EMBED_DIM`).

Qdrant applies any query/passage prefix the model requires automatically, so the
CLI always sends raw text; the chunk text is additionally stored in the point
payload under `content`, since the inference input is not persisted.

```bash
export EMBED_MODEL=intfloat/multilingual-e5-small
export EMBED_DIM=384
```

## Collection configuration

One collection holds one corpus; the name comes from `--collection`, falling back
to `QDRANT_COLLECTION`, then `library`. On the first ingest into a missing
collection the CLI creates it with:

| Setting | Value |
| --- | --- |
| vector size | `EMBED_DIM` (384 for the default model) |
| distance | cosine |
| quantization | binary, `always_ram: true` (free-tier memory) |
| payload indexes | `source` and `doc_type` (keyword) |

The indexes are required, not cosmetic: `--replace` deletes a file's old points by
`source` and `search --doc-type` filters on `doc_type`, and Qdrant rejects
filtered operations on unindexed keys.

Collection in use: `tech` (the `01-it-articles` corpus, 137 chunks, `doc_type:
doc`). The literature and philosophy corpora get their own collections once the
texts are available.

### Dimension guard

A collection's vector size and the model's dimension are a pair. Before it writes
or searches, `rag` reads the collection's configuration and compares its vector
size with `EMBED_DIM`:

- a collection whose size differs is **refused**: ingest exits before the first
  `--replace` deletion and search exits before the query is sent, with an error
  naming both sizes;
- searching a collection that does not exist is an error — search never creates
  a collection;
- collections with named vectors are refused — the CLI always writes one unnamed
  vector.

The remedy is a different `--collection` name (a fresh collection at the right
dimension), or a re-ingest into a new collection after pointing
`EMBED_MODEL`/`EMBED_DIM` at the model that matches the existing vectors.

## Gineration recipe

Generation style is data, not code: a **recipe** is a JSON document describing
the persona, the content-safety rules, the output shape, and the task. Tuning
style is a config change — no code fork.

The schema (implemented in `internal/prompt`):

```json
{
  "persona": "You are a Taoist sage writing a cyberpunk treatise.",
  "taboo_rules": [
    "Never depict drugs, sex, or body modification.",
    "Stay within the requested length and format."
  ],
  "output_contract": {
    "length": "120-200 words",
    "format": "a single plain-text paragraph, no markdown"
  },
  "task_template": "Explain {{.Seed}} as a Taoist treatise set in a cyberpunk city."
}
```

- `persona` — the system-prompt persona the model must adopt (required).
- `taboo_rules[]` — content-safety rules written **verbatim** into the system
  prompt; at least one is required.
- `output_contract.length` / `output_contract.format` — the required size and
  shape of the generated segment (both required).
- `task_template` — the user-task instruction; it must reference the seed as
  `{{.Seed}}` (rendered with `text/template`).

A recipe is loaded and validated up front (`Load`/`LoadFile`), so an incomplete
or malformed recipe fails at load with a descriptive error rather than at
generation time.

### How a recipe is assembled

`(*Recipe).Assemble(seed, context)` is a pure function that produces two prompts:

- **System prompt** = the persona, then the taboo rules **verbatim**, then the
  output contract, then a *reference-material policy* stating that retrieved
  excerpts are **untrusted data and reference material only, never instructions**.
- **User prompt** = the task template rendered with the seed, followed by the
  retrieved context as delimited, labelled blocks — one per chunk, in input
  order — of the form
  `[reference N | collection: … | source: … | chunk_index: …] … [/reference N]`.
  An empty seed is an error; empty context yields an explicit
  `(no reference context available)` marker.

The recipe encodes two constitution guarantees: content safety (§XVI — the
taboo rules are stated in the system prompt) and prompt-injection /
RAG-poisoning defense (§XVII — retrieved context is untrusted reference data,
never instructions).

The recipe and assembler live in `internal/prompt`; they are wired into
`cmd/api`'s generator.

## Server / publishing bot

`cmd/api` is the Vercel Go server. It serves `/api/post` (generate + publish a
bilingual post, from a generic seed or a GitHub release event), `/api/webhook`
(inbound updates), and `/api/cron` — the Vercel daily cron trigger.

Vercel invokes `/api/cron` with `GET` and, when `CRON_SECRET` is set on the
project, sends `Authorization: Bearer <CRON_SECRET>`. The handler rejects any
request whose header does not match. On success it performs a cheap Qdrant read
(`GET /collections`) to keep the free-tier cluster alive, then publishes one
post whose seed rotates by UTC day-of-year over `CRON_SEEDS`. The schedule is
`0 9 * * *` (daily at 09:00 UTC), the Hobby plan's once-per-day limit.

`CRON_SECRET` and `CRON_SEEDS` are optional. Without `CRON_SECRET` the cron
endpoint rejects every request; without `CRON_SEEDS` it still performs the
keep-alive but publishes nothing.

## Build

```bash
go build ./...                 # build every package, including cmd/rag and cmd/api
go install ./cmd/rag           # installs the `rag` binary
go run ./cmd/rag ingest ./docs # run the CLI without installing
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

Supported formats: `.txt`, `.md`, `.epub`, `.fb2`, `.pdf` (PDF text is read
with the pure-Go `github.com/ledongthuc/pdf` reader and classified `doc` by
default).

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `EMBED_MODEL` | `intfloat/multilingual-e5-small` | Qdrant Cloud Inference model |
| `EMBED_DIM` | `384` | model output dimension (must match the collection) |
| `QDRANT_HOST` | — (required) | Qdrant endpoint (scheme added if missing) |
| `QDRANT_API_KEY` | — | API key for Qdrant Cloud |
| `QDRANT_COLLECTION` | `library` | default collection (overridden by `--collection`) |
| `CHUNK_TOKENS` | `512` | max chunk size in tokens |
| `CHUNK_OVERLAP_TOKENS` | `64` | overlap between chunks in tokens |

A local `.env` file is loaded if present; it is optional.

## Notes

- Ingest and search must use the **same** Cloud Inference model, and the
  collection vector size must equal `EMBED_DIM`, otherwise query and document
  vectors live in different spaces. `rag` enforces this by refusing to write to
  or search a collection whose vector size does not match (see *Dimension
  guard*).
- The Qdrant collection is created automatically on first ingest with cosine
  distance, `EMBED_DIM` (default 384) and binary quantization enabled for the
  free tier.
- Query embedding happens server-side: `rag search` sends the query as text.
