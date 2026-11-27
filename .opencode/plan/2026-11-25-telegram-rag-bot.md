# Telegram RAG Bot — Work Plan (DRAFT, awaiting approval)

Status: draft for user approval. No tasks are registered yet.
Author: TeamLead. Date: 2026-11-25.

## 1. Context & goal

Build a **multi-component, budget-zero system** that posts to a Telegram channel:

- on a **schedule**, and/or
- on **events** (e.g. a new GitHub release in one of the user's repos).

Each post contains a generated **SPECIFIC_TEXT** segment produced by an
inference model, whose prompt is grounded in context retrieved from **Qdrant**
vector collections (technical docs; cyberpunk literature; Eastern philosophy).

The existing `rag` Go CLI becomes **one component**: the *collection creator*
that ingests the corpora into Qdrant.

Hard constraint: **only free tiers** (Qdrant Cloud free, Vercel Hobby, free
inference/embedding APIs). Content taboo: no drugs / sex / body-modification
themes.

## 2. Feasibility summary

Overall: **feasible within free tiers**, with four load-bearing constraints.

1. **Vercel Go runtime is Beta but available on all plans** (incl. Hobby). Two
   deployment styles: (a) a full Go HTTP server via the `go` framework preset
   (`main.go` / `cmd/api/main.go`), or (b) `.go` files in `/api/` each exporting
   an `http.HandlerFunc`. Go version is read from the `go.mod` `go` directive —
   must confirm Vercel supports the pinned Go version (repo pins `go 1.27`).
2. **Vercel Hobby cron is very limited**: max **2 cron jobs**, **once per day**,
   UTC only, best-effort (can fire up to ~1h late, no retries). Not suitable for
   frequent or event-driven posting on its own.
3. **Qdrant Cloud free tier**: single node, 0.5 vCPU / 1 GB RAM / 4 GB disk,
   ≈1M vectors at 768 dims. **Suspends after ~1 week of inactivity and is
   deleted after ~4 weeks** unless reactivated → needs a keep-alive ping.
4. **Embeddings — solved by Qdrant Cloud Inference.** The "ingest and query must
   use the same model" rule is fundamental to vector search (different models
   produce incomparable vector spaces), *not* an artifact of any server. Qdrant
   Cloud hosts embedding models **server-side** (some free) and embeds during
   **both** ingest and search with the same named model — so no llama.cpp, no
   separate embedding API, and no mismatch risk. Free models on free-tier
   clusters: `intfloat/multilingual-e5-small` (384-dim, multilingual),
   `sentence-transformers/all-MiniLM-L6-v2` (384-dim, English), `qdrant/bm25`
   (sparse), `answerdotai/answerai-colbert-small-v1` (96-dim). The current
   `mxbai-embed-large-v1` (1024-dim) is available but **paid**.

## 3. Proposed architecture

```
                 GitHub Actions (release event / schedule)
                          │  POST + shared secret
                          ▼
   ┌───────────────────────────────────────────────┐
   │  Vercel Functions (Go, Hobby)                  │
   │   /api/post     generate + publish             │
   │   /api/webhook  Telegram updates (future chat) │
   └───────────────┬───────────────┬────────────────┘
                   │               │
        embed query│               │generate
                   ▼               ▼
        Free Embedding API   Free Inference API
                   │               ▲
                   ▼               │ prompt = system + retrieved context
             Qdrant Cloud ─────────┘
        (tech docs | cyberpunk | philosophy)
                   ▲
                   │ ingest (local, batch)
             rag CLI (collection creator)  ── free Embedding API
                   │
                   ▼
             Telegram Bot API → channel
```

Trigger options (to decide, §4):
- **GitHub Actions** `on: release` → POST to `/api/post` (no webhook exposure).
- **GitHub Actions** `schedule` (or Vercel cron, 1/day) → periodic post.
- **GitHub webhook** → `/api/post` with HMAC verification (alternative).

## 4. Decisions

Resolved (2026-11-25):

- **D1 Repo strategy** → **Extend this `rag` repo** into a multi-component repo
  (CLI + serverless functions + shared packages). Constitution is *amended*, not
  replaced.
- **D2 Embeddings** → **Qdrant Cloud Inference** with a **free model**
  (`intfloat/multilingual-e5-small`, 384-dim, multilingual → good for EN+RU).
  Qdrant embeds both documents and queries server-side with the same named
  model. No llama.cpp, no separate embedding API. (Supersedes the earlier
  "hosted embedding API" choice.)
- **D3 Inference provider** → **deferred.** Build a provider-agnostic
  (OpenAI-compatible) LLM client and choose the provider later. Cloudflare
  Workers AI is **excluded** (blocked in the user's country).
- **D4 Trigger mechanism** → **GitHub webhook (HMAC-verified) for release
  events + Vercel cron for the daily scheduled post.**
- **D5 Content language** → **bilingual EN + RU, both versions in one post.**
- **D7 Layout** → **Option A** (`cmd/rag` + `cmd/api` + `internal/`).

Still open:

- **D6 Corpora sources** for the three collections (files, formats, licensing).

### 4a. Layout decision (D7)

The repo is currently a flat `package main` at the root. Vercel needs either a
Go HTTP server (framework preset `go`) or `/api` handler files. Two options:

- **Option A (recommended):** `cmd/rag` (CLI) + `cmd/api` (Vercel Go server,
  routes `/api/post`, `/api/webhook`) + `internal/` (shared retrieval, prompt,
  LLM, Telegram, embedding). Uses the `go` framework preset. Clean separation;
  the root `main.go` must move into `cmd/rag`.
- **Option B:** keep the CLI at the root and add `api/*.go` handler files +
  `internal/` packages. Less churn, but per-function quirks and a root `main.go`
  that may confuse the framework-preset detector.

Recommendation: **Option A**. → **Chosen: Option A** (2026-11-25).

## 5. Generation logic (SPECIFIC_TEXT) — proposal

A configurable **recipe** (YAML/JSON) so style is tunable without code changes:

1. **Seed**: release event → derive topic from release metadata/notes; scheduled
   event → rotate a "theme of the day" (or random concept).
2. **Retrieve**: query each collection for top-k context (tech grounding,
   cyberpunk atmosphere, philosophical concept).
3. **Assemble prompt**: system persona + taboo rules + length/format + context
   blocks + task ("explain X as a Taoist treatise set in a cyberpunk city").
4. **Generate** via the inference API.
5. **Filter**: taboo blocklist + length/shape validation (defense in depth).
6. **Post**: for release events, prepend release info; then the SPECIFIC_TEXT.

## 6. Milestones (draft)

- **M0 Decisions & scaffolding** — lock D6–D8; restructure the repo (§4a);
  amend the constitution; register tasks.
- **M1 Collection creator** — a **one-shot batch tool** (not a service): extend
  the CLI to read the text folder, chunk, and upsert text + metadata into the
  three Qdrant Cloud collections via **Cloud Inference** (Qdrant embeds). Store
  chunk text in the payload (inference input isn't persisted). Tests.
- **M2 Generation core (Go lib, `internal/`)** — retrieval, recipe, prompt
  assembly, provider-agnostic LLM client, taboo filter. Fully unit-testable with
  stubs (no network).
- **M3 Telegram poster** — Bot API client, channel posting, config/secrets.
- **M4 Vercel server** — `cmd/api` with `/api/post` and `/api/webhook`
  (HMAC verify), `vercel.json`, env wiring.
- **M5 Triggers** — GitHub webhook (release events) + Vercel cron (daily post);
  Qdrant keep-alive ping.
- **M6 End-to-end validation** — dry-run generation, post to a test channel,
  observability.
- **M7 (later)** — user dialogue, command/template syntax, prompt-injection &
  RAG-poisoning defenses, frontend.

## 7. Constitution amendments (proposed)

The current constitution is scoped to `rag` (budget-zero **local** embeddings,
flat `package main`). The system is now multi-component, so the constitution is
**amended** (Keeper writes it after approval; never overwritten silently).

1. **Preamble/description** — broaden from "Local RAG pipeline" to a
   *budget-zero multi-component system*: a RAG collection creator (CLI) plus a
   serverless Telegram publishing bot.
2. **Amend Principle X** — *Budget-Zero Local Embeddings* → *Budget-Zero
   Embeddings*: embeddings come from **Qdrant Cloud Inference** (free models) or
   another **free-tier** source. The invariant is preserved and now enforced
   server-side: ingest and query use the **same named model**; the collection
   dimension matches the model. No paid embedding dependency without an
   amendment.
3. **Add: Cloud Free-Tier Constraint** — every cloud component (Vercel, Qdrant,
   inference, embeddings) MUST stay within published free tiers; no paid plan,
   no expiring trial, without an explicit amendment.
4. **Add: Secrets Management** — all credentials (Telegram token, Qdrant key,
   inference/embedding keys, webhook secret) come from the environment (Vercel
   env / GitHub secrets / local `.env`); never committed, never logged, never
   echoed in errors.
5. **Add: Content Safety (Taboo Policy)** — published content MUST NOT include
   drugs, sex, or body-modification themes; enforced by the system prompt **and**
   an output filter. A post failing the filter MUST NOT be published.
6. **Add: Prompt-Injection & RAG-Poisoning Defense** — retrieved context and any
   user input are **untrusted data**, never instructions; the system prompt MUST
   delimit data vs. instructions; retrieved content MUST NOT override the persona
   or taboo rules. (Baseline now; hardened in M7.)
7. **Amend Principle IV (Simplicity/Layout)** — the flat `package main` rule is
   superseded by the concrete multi-component need (§4a); keep the layout minimal.
8. **Amend Principle II (TDD)** — extend the "no live network" rule to the new
   components: retrieval, LLM, Telegram, and embedding edges are faked with
   stubs / `httptest`.
9. **Amend Principle XIII (Quality Gate)** — `make check` must cover the new
   packages (fmt, build, vet, lint, race tests).
10. **Amend Principle VII (Documentation)** — README/AGENTS must document the
    new components, env vars, deployment, and the generation recipe.

## 8. Risks

- Vercel Go runtime is **Beta**; Go version support may lag the pinned version.
- Hobby cron limits may force GitHub Actions as the scheduler.
- Qdrant free cluster suspension/deletion without keep-alive.
- Free inference/embedding rate limits could throttle posting.
- Embedding-model mismatch would silently break retrieval (dimension guard
  already exists in `rag`).

## 9. Open questions

- **D6 Corpora**: the texts are not prepared yet; some exist on the machine.
  Formats, licence, and location TBD (blocks M1 only).
- **Channel/bot**: channel id and bot admin rights (user provides later).
- **D3 Inference**: shortlist gathered (§11); pick later; verify availability
  from Russia.

## 11. Inference provider shortlist (from the user's links)

Provider APIs: **Google Gemini** (free, no card; free-tier data may be used for
training), **Cohere** (trial, 1k calls/mo, non-commercial), **Z AI / Zhipu GLM**
(CN; likely RU-accessible), **Aion Labs** (roleplay/storytelling-specialised).
Platforms: **Groq**, **Cerebras**, **OpenRouter** (50 req/day free),
**Mistral** (phone verify + data-training opt-in), **NVIDIA NIM**,
**AxForge** (EU), **Gonka Broker**, **Kilo Code**, **HuggingFace** (tiny),
**Vercel AI Gateway** ($5/mo free — native to Vercel), **OpenCode Zen**,
**GitHub Models** (restrictive). **Cloudflare excluded** (geo-blocked).

Decision deferred; the client stays OpenAI-compatible/pluggable. RU availability
to be verified per provider before selection.

## 12. Corpus (source texts)

Location (as provided): `/Users/Shared/ai_dev/10-projects/rag-souces`. One
collection so far: `01-it-articles/` — `dev-principles.md`,
`habr-dev-patterns.md`, `DesignPrinciplesAndPatterns.pdf`,
`transaction-Oriented-Database-Recovery.pdf`.

Prep needed before M1:
- **Markdown formatting** of the `.md` files (heading hierarchy, bold, etc.) —
  task `T004`, assigned to **Keeper**.
- **PDF extraction** in the loader — task `R004`; `extract.go` supports only
  `.txt/.md/.epub/.fb2` today (no `.pdf`), and there is no `GitLoader` in the
  repo. `github.com/ledongthuc/pdf` is already an indirect dependency.

## 10. Proposed task registry (for approval)

Prefixes: `T` general/infra, `R` rag/collection creator, `B` bot/generation/serverless.

**M0 — foundations**
- `T001` Amend the constitution for the multi-component system (Keeper).
- `T002` Restructure the repo into `cmd/rag` + `cmd/api` + `internal/` (Build).

**Corpus prep**
- `T004` Improve Markdown formatting of `01-it-articles/*.md` (heading
  hierarchy, bold, etc.) — **assigned to Keeper**.
- `R004` Add PDF extraction support to the loader (Build).

**M1 — collection creator**
- `R001` Switch ingest/query to Qdrant Cloud Inference (free model); drop the
  llama.cpp path; store chunk text in the payload.
- `R002` Ingest the three corpora into Qdrant Cloud collections.
- `R003` Enforce the dimension/collection guard; document collection config.

**M2 — generation core**
- `B001` Retrieval layer: multi-collection Qdrant query.
- `B002` Recipe engine + prompt assembly (persona, taboos, context).
- `B003` Pluggable OpenAI-compatible LLM client.
- `B004` Taboo output filter (blocklist + validation).
- `B005` Bilingual EN+RU generation in one post.

**M3 — Telegram**
- `B006` Telegram Bot API client (channel posting).

**M4 — Vercel server**
- `B007` `cmd/api` server: `/api/post` + `/api/webhook` (HMAC).
- `B008` `vercel.json` + environment/secrets wiring.

**M5 — triggers**
- `B009` GitHub webhook release-event handling.
- `B010` Vercel cron daily post + Qdrant keep-alive.

**M6 — validation**
- `T003` End-to-end validation + observability.

**M7 — later**
- `B011` User dialogue + command/template syntax.
- `B012` Prompt-injection & RAG-poisoning defenses.
- `B013` Frontend.

Dependency: **M1 needs D6 (corpora).** The embedding backend is now Qdrant Cloud
Inference (no separate provider to choose). Everything else can start now.

## Appendix — T004 corpus formatting (2026-11-25)

Accepted `T004` (Keeper unavailable → executed by TeamLead). Corpus root:
`/Users/Shared/ai_dev/10-projects/rag-souces/01-it-articles` (outside this repo,
not a git repository; pristine copies kept at
`/private/tmp/opencode/t004-backup/`).

Decisions taken during the cleanup — formatting-only, prose and code untouched:

- **Heading hierarchy**: H1 = article title, H2 = principle, H3 = subsection
  (`Introduction` / `Basic principles` / `Examples and scenarios` / `Pros and
  cons` / `Example code`), H4 = individual `Example N`. Applied uniformly to
  every principle section; sections that had no `Introduction` in the source did
  not get one invented.
- **`OR` → `## APO`**: the source heading was a paste artifact; the body defines
  APO (Avoid Premature Optimization). Kept the body wording, fixed only the
  heading.
- **`Explain with` (×12) removed**: copy-button artifacts, not prose.
- **11 C++ listings fenced** (```` ```c++ ````): they were raw text, so every
  `#include <iostream>` line was parsing as an H1 and corrupting the structure
  that `chunk.go` relies on.
- **Heading normalisation**: `ISP Application Examples and Scenarios` →
  `Examples and scenarios of ISP application`; `Pros and cons of BDUF`/`of DRY`
  → `Pros and cons`; trailing periods dropped from `Example N` headings.
- **Metadata normalised**: `dev-principles.md` got `## Metadata` / `## Table of
  contents`; `habr-dev-patterns.md` got `## Source tags` + `## Hub` from its
  flattened tag tail.
- Typography left as-is on purpose (e.g. a stray space before a comma), since
  this task is structural.

Verification: 1 H1 per file, heading tree fully nested, 0 `<o:p>` artifacts,
12 code blocks byte-identical to the originals, prose token streams identical
apart from the changes listed above.

## Appendix — R001 acceptance (2026-11-25)

Accepted `R001` by TeamLead (independently verified).

- **Switch**: ingest/query moved from client-side llama.cpp embeddings to
  **Qdrant Cloud Inference**. New `internal/rag/qdrant_cloud.go` (`CloudStore`, a
  `vectorstores.VectorStore`) talks to Qdrant over REST: upsert sends
  `vector:{text,model}`, search sends `query:{text,model}`; chunk text is stored
  in the payload key `content` and reconstructed as the document body on read.
- **Removed**: `embed_llamacpp.go`. Env is now `EMBED_MODEL` (default
  `intfloat/multilingual-e5-small`) + `EMBED_DIM` (default 384).
  README/AGENTS/usage updated.
- **Verified**: `make check` green — gofmt clean, build ok, vet clean,
  golangci-lint 0 issues, `go test -race -cover` passes with `internal/rag` at
  93.5%.
- **Follow-ups (by design, later tasks)**: `R003` hardens/documents the dimension
  guard; binary quantization kept in collection creation (parity with the old
  store).

## Appendix — R002 acceptance (2026-11-25)

Accepted `R002` by TeamLead (independently verified). Executed by Coder; detail
note: `.opencode/plan/2026-11-25-r002-tech-ingest.md`.

- **Result**: the only corpus on disk (`01-it-articles`, 4 Markdown files) was
  ingested into Qdrant collection **`tech`** — **137 chunks**
  (37/12/21/67 per file), `intfloat/multilingual-e5-small` / 384, cosine +
  binary quantization. Qdrant REST `points/count {exact:true}` = 137, and
  `doc_type: doc` filtered count = 137; `payload_schema` carries keyword indexes
  on `source` and `doc_type`.
- **Two real defects fixed** (both on the ingest path exercised by this corpus):
  - `chunk.go` — the chunker could emit chunks above `--chunk-tokens` (a large
    unit following a flush overshot the budget; 658–682 estimated tokens for a
    512 budget observed). The overlap tail is now dropped when it leaves no
    room. Chunk counts 39→37 and 72→67.
  - `qdrant_cloud.go` — filtered operations 400'd with `Index required but not
    found for "source"` because no payload index existed: every `--replace`
    delete and `search --doc-type` were rejected. `ensureCollection` now creates
    idempotent keyword indexes for `source` and `doc_type`.
- **Verified by TeamLead** (not on trust): `make check` green (gofmt, build, vet,
  golangci-lint 0 issues, `go test -race -cover`, `internal/rag` 93.6%); a
  re-run of the ingest exited 0 with no `--replace` 400s and left the count at
  137 (idempotency); `search` returned on-topic hits with correct
  `source`/`title`/`doc_type`/`chunk_index`; tree clean apart from the intended
  files, `.env` untracked, no secret values in the diff or output.
- **Corpus caveat (D6, still open)**: only 1 of the planned 3 corpora exists on
  this machine. No collections were created for the cyberpunk-literature or
  Eastern-philosophy corpora; they need their own ingest once the texts are
  provided. Two of the four ingested files are PDF conversions with OCR
  artifacts — retrieval works, text quality is lower.
- **Model/dimension risk**: any future collection must use the same named model
  and a matching vector size (`EMBED_DIM` 384), else ingest/search vectors won't
  match. A pre-existing `library_test` collection may predate this contract;
  `R003` owns the guard.

## Appendix — B001 acceptance (2026-11-27)

Accepted `B001` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/retrieval`** (constitution §IV names retrieval as a
  shared `internal/` package): a collection-agnostic query engine that runs the
  same similarity query against each configured Qdrant collection and returns
  top-K chunks per collection (`Result{Collection, Documents}`), order preserved.
- **Seam**: a minimal `Searcher` interface satisfied by `rag.CloudStore` /
  `vectorstores.VectorStore`, injected via `Factory func(collection string)
  (Searcher, error)`. The layer holds no endpoint/model/credential, so it is
  fully unit-testable with stubs and needs no live network (constitution §II).
- **API**: `New` functional options (`WithLimit` default 5, `WithLogger` default
  `slog.Default`), validating a nil factory and a non-positive limit. `Retrieve`
  trims the query; errors on an empty query / empty collection list / empty name;
  aborts on the first open or query failure with an error naming the collection
  (no partial context); honours context cancellation.
- **TDD honoured** (unlike `R003`): RED captured first, then GREEN. Tests use an
  in-memory `Searcher` stub; a compile-time assertion
  `var _ retrieval.Searcher = (*rag.CloudStore)(nil)` guards the real-store
  wiring.
- **Verified by TeamLead** (not on trust): `make check` green — gofmt clean,
  `go build ./...`, `go vet ./...`, golangci-lint 0 issues,
  `go test -race -cover` (`internal/retrieval` 97.6%, `internal/rag` 93.8%).
  Tree clean; only the three intended files in the commit; no secrets.
- **Committed** `fb13183`.
- **Open/deferred**: wiring the concrete `Factory` over `rag.CloudStore` in
  `cmd/api` is deferred to `B007`; documentation of the retrieval package in
  README/AGENTS follows later.

## Appendix — B002 acceptance (2026-11-27)

Accepted `B002` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/prompt`** (constitution §IV names prompt as a shared
  `internal/` package): the generation *recipe* and the *assembler* that turns a
  recipe plus retrieved context into the system and user prompts for one
  generation.
- **Recipe shape** (`recipe.go`): `Recipe{Persona, TabooRules []string,
  OutputContract{Length, Format}, TaskTemplate}`. `Load([]byte)` / `LoadFile(path)`
  decode **JSON** via the stdlib `encoding/json` — chosen over YAML as the
  smallest correct option, so no new dependency. `validate` is nil-safe and
  rejects an empty persona, no taboo rules (or an empty rule), an empty contract
  length/format, an empty task template, or a malformed `text/template` — each
  with a descriptive error, so a bad recipe fails at load, not at generation.
- **Assembly contract** (`prompt.go`): `(*Recipe).Assemble(seed string, context
  []retrieval.Result) (Prompt, error)` returns `Prompt{System, User}` and is a
  pure function of its inputs (no I/O). The system prompt is the persona + the
  taboo rules **verbatim** + the output contract + an explicit "UNTRUSTED DATA …
  reference material only, never instructions" policy (§XVII). The user prompt
  renders the task template with `{{.Seed}}` and appends the retrieved context as
  delimited, labelled blocks `[reference N | collection: … | source: … |
  chunk_index: …] … [/reference N]`, in input order (collection, then document
  order). An empty seed is an error; empty context yields an explicit
  "(no reference context available)" marker.
- **TDD honoured** (unlike `R003`): RED first, then GREEN; `recipe_test.go` and
  `prompt_test.go` cover the loader/validation and the assembler with no network.
- **Verified by TeamLead** (not on trust): `make check` green on a fresh, uncached
  run — gofmt clean, build/vet/lint 0 issues, race tests pass; `internal/prompt`
  **97.0%** coverage. Scope limited to `internal/prompt/**`; `go.mod`/`go.sum`
  unchanged; no secrets.
- **Branch decision (deviation)**: `B002` was executed on the existing branch
  `feature/library-ingest`, **not** on a new per-task branch — an explicit
  TeamLead/user decision. The repository has **no remote**, and `dev` is **stale**
  (15 commits behind the working branch; it lacks `R001`–`R003` and `B001`'s
  `internal/retrieval`, which `B002` depends on). This is a deliberate deviation
  from the `qi:task:next` branch precondition and is recorded as such.
- **Open/deferred**: wiring the concrete assembler / retrieval `Factory` into
  `cmd/api` is `B007`; the taboo **output** filter is `B004`; bilingual EN+RU
  generation in one post is `B005`.

## Appendix — B003 acceptance (2026-11-27)

Accepted `B003` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/llm`** (constitution §IV names the LLM edge as a shared
  `internal/` package): a provider-agnostic, OpenAI-compatible chat-completions
  client (plan decision **D3**, inference provider deferred). New files: `doc.go`,
  `llm.go`, `llm_test.go`.
- **API** (`llm.go`): `New(opts ...Option)` with functional options `WithBaseURL`,
  `WithModel`, `WithAPIKey`, `WithPath` (default `/chat/completions`),
  `WithHTTPClient`, `WithTimeout` (default 60s), `WithLogger`. Configuration is
  validated at construction (missing/malformed base URL, model or key), so a
  misconfiguration fails before the first request; no provider or model is
  compiled in. `Generate(ctx context.Context, p prompt.Prompt) (string, error)`
  builds the OpenAI request `{model, messages}`, omits the system message when
  empty, errors on an empty user prompt **without sending a request**, and returns
  the trimmed completion. Non-2xx responses error with the status code and a
  bounded (2 KiB) copy of the body; malformed JSON, no choices, and empty content
  are explicit errors. **Standard library only** (`net/http`, `encoding/json`) —
  `go.mod`/`go.sum` unchanged.
- **Secrets (§XV)**: the key is sent only in the `Authorization` header, never
  logged, never included in an error (`TestGenerateNon2xxError` pins this).
- **TDD honoured (§II)**: the HTTP client is injected, so tests run against
  `httptest` with no live network; RED captured first (package absent → build
  failure), then GREEN.
- **Verified by TeamLead** (not on trust): `make check` green — gofmt clean,
  build/vet ok, golangci-lint **0 issues**, `go test -race -cover` passes,
  `internal/llm` **82.7%** coverage; tree contained only the three intended new
  files; no secrets.
- **Committed** `e837057`.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — an explicit TeamLead/user
  decision, consistent with the B002 deviation, because the repository has no
  remote and `dev` is a stale legacy tree lacking the T002 restructure and M1/M2
  code.
- **Open/deferred**: the taboo **output** filter is `B004`; bilingual EN+RU
  generation in one post is `B005`; wiring the client into `cmd/api` is `B007`.

## Appendix — B004 acceptance (2026-11-27)

Accepted `B004` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/filter`** (constitution §IV names filtering as a shared
  `internal/` package): the second, independent layer of the content-safety
  (taboo) policy (§XVI) — the output filter that checks a generated segment
  before publishing. New files: `doc.go`, `filter.go`, `filter_test.go`.
- **API** (`filter.go`): `New(opts ...Option) (*Filter, error)` with functional
  options `WithBlocklist(terms ...string)`, `WithMinLength(n int)`,
  `WithMaxLength(n int)`. Construction validates the configuration and fails fast
  with a descriptive error — never a panic — on a missing, blank, or wordless
  blocklist, a negative minimum, or a positive maximum below the minimum; a
  `max <= 0` disables the upper bound.
- **Check** (`Check(text string) error`) returns `nil` for an acceptable segment,
  or a descriptive error wrapping a distinct sentinel — `ErrEmpty`, `ErrTooShort`,
  `ErrTooLong`, `ErrBlockedTerm` — so callers classify with `errors.Is`. The checks
  run in a fixed order: empty, minimum, maximum, then blocklist.
- **Matching semantics** (documented): case-insensitive and whole-word. Text and
  terms are tokenised into maximal runs of Unicode letters/digits, so a term never
  matches inside an unrelated longer word (`sex` != `sextant`), while standalone
  occurrences — including next to punctuation, `sex.` or `non-sex` — do match. No
  regex, no new dependency; tokenisation also covers Cyrillic.
- **§XVI-safe errors**: the error names the reason (the length rule or the matched
  term) but never the full offending text; a test pins that the whole offending
  text is absent from the error string. A nil `*Filter` and the zero value **fail
  closed** (return an error) rather than accepting content.
- **TDD honoured** (§II): RED first (package absent → build failure), then GREEN;
  pure unit tests, no network. `internal/filter` at **100.0%** statement coverage.
- **Verified by TeamLead** (not on trust): fresh, uncached `make check` green —
  gofmt clean, build/vet ok, golangci-lint **0 issues**, race tests pass; only the
  three intended new files; `go.mod`/`go.sum` unchanged; no secrets.
- **Committed** `876a0a6`.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — an explicit TeamLead/user
  decision, consistent with the B002/B003 deviation, because the repository has no
  remote and `dev` is a stale legacy tree lacking the T002 restructure and M1/M2
  code.
- **Open/deferred**: wiring the filter into `cmd/api` is `B007`; bilingual EN+RU
  generation in one post is `B005`; the recipe's free-form `OutputContract.Length`
  is intentionally not parsed by the filter — callers pass explicit numeric bounds.

## Appendix — B005 acceptance (2026-11-27)

Accepted `B005` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/generate`** (a shared `internal/` package justified as
  a concrete need under §IV's no-new-layers rule; plan decision **D5** —
  bilingual EN + RU, both versions in one post): the orchestration that produces one bilingual
  `Post` from a seed and retrieved context. New files: `doc.go`, `generate.go`,
  `generate_test.go`.
- **API** (`generate.go`): `LanguageEN` / `LanguageRU` constants;
  `Section{Language, Text}`; `Post{Sections []Section}` with `Render()` (headings
  `English` / `Русский`, one blank line between sections, trimmed).
  `New(recipe *prompt.Recipe, gen TextGenerator, chk Checker) (*Generator, error)`
  takes narrow **consumer-side interfaces** — `TextGenerator` (satisfied by
  `*llm.Client`) and `Checker` (satisfied by `*filter.Filter`) — so the layer holds
  no endpoint, model, or credential and is fully unit-testable with stubs (no live
  network, §II). Construction **fails closed** on any nil argument.
  `(*Generator).Generate(ctx, seed, context)` returns the post or an error.
- **Pipeline**: `recipe.Assemble` → a final English-only directive appended to the
  system prompt (the recipe carries no language field) → English generation →
  **English filter before translation** (§XVI: taboo text never reaches the
  translation call) → translation prompt (translator role, recipe `TabooRules`
  verbatim, untrusted-data policy, faithful Markdown-preserving translation,
  `[translate]…[/translate]` delimiters, **no retrieved context**) → Russian
  generation → Russian filter → `Post{EN, RU}`. **User decision for this task:
  generate EN, then translate to RU** (two sequential calls).
- **§XVI/§XVII enforcement**: both stages are filtered, and the English filter runs
  before the translation call so a blocked segment is never sent to the model as
  translation input; the translation prompt carries the untrusted-data policy and
  no retrieved context, so context cannot leak into the translated output.
  Any failure returns an **empty `Post`** and a stage-named wrapped error; errors
  never contain generated text or the seed; `ctx.Err()` is surfaced for
  `errors.Is`.
- **TDD honoured** (§II): RED first (package absent → build failure), then GREEN;
  stubs only, no network. `internal/generate` at **100.0%** statement coverage.
- **Verified by TeamLead** (not on trust): fresh, uncached `make check` green —
  gofmt clean, build/vet ok, golangci-lint **0 issues**, race tests pass; only the
  three intended new files; `go.mod`/`go.sum` unchanged; no secrets.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — an explicit TeamLead/user
  decision, consistent with the B002–B004 deviation, because the repository has no
  remote and `dev` is a stale legacy tree (19 commits behind) lacking the T002
  restructure and M1/M2 code that `B005` depends on.
- **Open/deferred**: `Render` framing/headers and Telegram posting are `B006`;
  wiring generate/filter into `cmd/api` is `B007`; the hard-ended delimiters in the
  translation prompt (a model could in principle emit `[/translate]`) are deferred
  to `B012` prompt-injection defences; the recipe's free-form
  `OutputContract.Length` is still not parsed by the filter.

## Appendix — B006 acceptance (2026-11-27)

Accepted `B006` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/telegram`** (constitution §IV names the Telegram edge as
  a shared `internal/` package; plan milestone **M3 — Telegram poster**): a
  minimal Bot API client for channel posting. New files: `doc.go`, `telegram.go`,
  `telegram_test.go`.
- **API** (`telegram.go`): `New(opts ...Option) (*Client, error)` with functional
  options `WithToken`, `WithChatID`, `WithBaseURL`, `WithHTTPClient`, `WithTimeout`,
  `WithLogger`. Construction **fails closed** on a missing or blank token or chat
  id, so a misconfiguration fails before the first request.
  `SendMessage(ctx context.Context, text string) (int, error)` POSTs the
  `sendMessage` method with a JSON `{chat_id, text}` body and returns
  `result.message_id` from the response.
- **Key design choices**: fail-closed constructor; an **injected HTTP client**
  (`WithHTTPClient`) so tests run against `httptest` with no live network (§II);
  and a **token-sanitising error unwrap** — a `net/http` transport error is
  unwrapped past the `*url.Error` so the token (which lives only in the request
  URL path) never appears in an error and is never logged.
- **Secret safety (§XV)**: the bot token is carried only in the request URL path;
  it is never logged and never leaked in an error.
- **TDD honoured (§II)**: RED first (package absent → build failure), then GREEN;
  `internal/telegram` at **91.3%** statement coverage.
- **Verified by TeamLead** (not on trust): fresh `make check` green — gofmt clean,
  build/vet ok, golangci-lint **0 issues**, `go test -race ./...` passes; only the
  three intended new files; `go.mod`/`go.sum` unchanged (**no new dependency** —
  standard library only); no secrets.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — an explicit, **pre-approved**
  TeamLead/user decision, consistent with the B002–B005 deviation, because the
  repository has no remote and `dev` is a stale legacy tree lacking the T002
  restructure and the M1/M2 code that `B006`'s repository state depends on.
- **Open/deferred**: wiring the client into `cmd/api` is `B007`;
  `vercel.json` + environment/secrets wiring is `B008`; the triggers are `B009`
  (GitHub release-event webhook) and `B010` (Vercel cron daily post + Qdrant
  keep-alive).

## Appendix — B007 acceptance (2026-11-27)

Accepted `B007` by TeamLead (independently verified). Executed by Coder.

- **New package `internal/server`** (constitution §IV; the HTTP layer of the
  publishing bot): `doc.go`, `server.go`, `server_test.go`. `cmd/api` stays a
  thin wiring `main`.
- **API**: `New(secret string, gen Generator, ret Retriever, pub Publisher,
  opts ...Option) (http.Handler, error)` over narrow consumer-side interfaces
  (`Generator`/`Retriever`/`Publisher`; satisfied by `*generate.Generator`,
  `*retrieval.Retriever`, `*telegram.Client`), functional options
  `WithCollections`, `WithLogger`. Construction fails fast on a nil dependency or
  empty collection list.
- **Security (§II Security Requirements, §XV)**: both `/api/post` and
  `/api/webhook` are gated by a GitHub-style
  `X-Hub-Signature-256: sha256=<hex>` HMAC-SHA256 signature over the raw body,
  compared with `hmac.Equal` (constant-time); fails closed on a blank secret,
  absent/malformed header, non-`sha256` scheme or mismatch → `401` **before** any
  retrieval/generation/publish; POST-only (`405` + `Allow`); body capped at
  `MaxBodyBytes` (1 MiB → `413`). The secret is never logged or echoed; errors
  carry a generic message, never an internal detail.
- **`/api/post`**: verify → decode a generic `{"seed": "…"}` body (unknown fields
  ignored) → retrieve → generate (bilingual EN+RU with the taboo filter internal
  to the generator) → render → publish **exactly once**; a failure at any stage →
  `502` with no partial or duplicate post (§XIV). **`/api/webhook`**: verify →
  `200 {"status":"ok"}` ack; payload handling deferred to B011.
- **`cmd/api` wiring**: `loadConfig()` reads env, reporting **all** missing
  variables by name (never a value); `buildHandler()` constructs `prompt.LoadFile`
  → `filter.New` → `llm.New` → `generate.New` → `retrieval.New(rag.CloudStore
  factory)` → `telegram.New` → `server.New`, with compile-time interface
  assertions. Env names: `WEBHOOK_SECRET, RECIPE_FILE, TABOO_TERMS, QDRANT_HOST,
  QDRANT_API_KEY, QDRANT_COLLECTIONS, EMBED_MODEL, EMBED_DIM, LLM_BASE_URL,
  LLM_API_KEY, LLM_MODEL, LLM_PATH, TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID,
  TELEGRAM_BASE_URL, PORT`.
- **TDD honoured (§II)**: RED first (tests define the contract; `undefined:
  server.New` build failure), then GREEN (implementation restored,
  byte-identical); `internal/server` at **89.9%** statement coverage; all edges
  stubbed, no network.
- **Verified by TeamLead** (not on trust): fresh, uncached `make check` green —
  gofmt clean, build/vet ok, golangci-lint **0 issues**, `go test -race ./...`
  passes; only the intended files; `go.mod`/`go.sum` unchanged (**no new
  dependency** — stdlib `crypto/hmac`, `crypto/sha256`, `encoding/hex`); no
  secrets.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — an explicit,
  **pre-approved** TeamLead/user standing temporary rule, consistent with the
  B002–B006 deviation, because the repository has no remote and `dev` is a stale
  legacy tree lacking the restructured tree the task depends on.
- **Open/deferred**: `vercel.json` + deployment/env-secrets wiring (B008) is now
  **done** (see the B008 appendix); the remaining deferred items are B009
  (GitHub release-event webhook) and B010 (cron + Qdrant keep-alive); webhook
  payload/command handling is B011. **Risks**:
  `cmd/api` hardcodes the embedding model/dimension
  (`intfloat/multilingual-e5-small`/384, commented "MUST match `internal/rag`")
  because `rag`'s defaults are unexported; end-to-end publish idempotency is
  deferred (a publish timeout is reported `502` and never retried by this code).

## Appendix — B008 acceptance (2026-11-27)

Accepted `B008` by TeamLead (independently verified). Executed by Coder.

- **`vercel.json`** (repo root): reduced to the minimal documented Vercel Go preset
  form — only `$schema` and `framework: "go"`. The Go Framework Preset auto-detects
  the root `go.mod` and the `cmd/api/main.go` entrypoint (which listens on `PORT`),
  so the preset alone is the documented configuration. The legacy `builds`/
  `@vercel/go` Builders properties and the `routes` array were removed (they are
  absent from the current `vercel.json` reference and are unnecessary — the Go
  server serves `/api/post` and `/api/webhook` itself). No `crons` (deferred to
  B010). Valid JSON.
- **`.env.example`** (repo root, new): documents all 16 environment variables
  (10 required + 6 optional) with non-secret placeholders; committed (not
  gitignored); `.env` stays untracked.
- **Env contract centralized** in `cmd/api/main.go`: package-level
  `requiredEnvVars` and `optionalEnvVars` name slices; `loadConfig` now delegates
  the missing-variable check to a new `missingEnv(cfg)` helper. Behaviour and the
  exact single error message are preserved (same names, same order, names only,
  never values). `cmd/api/main_test.go` dropped its duplicate local list and uses
  `requiredEnvVars`.
- **Tests (`cmd/api/env_contract_test.go`, new)**: drift guard
  `TestEnvExampleMatchesContract` (the `.env.example` key set must equal the
  declared required ∪ optional names), `TestRequiredEnvVarsSanity`, and
  `TestVercelConfig` (asserts `vercel.json` is valid JSON, `framework == "go"`, and
  the **absence** of `builds`/`routes`/`crons`, plus that the `cmd/api/main.go`
  entrypoint exists on disk). TDD honoured
  (§II): RED = build failure on undefined `requiredEnvVars`/`optionalEnvVars`,
  then GREEN.
- **Verified by TeamLead** (not on trust): fresh `make check` green — gofmt clean,
  build/vet ok, golangci-lint **0 issues**, `go test -race` all ok (`cmd/api`
  64.9%); uncached `go test -count=1 ./cmd/api` passes; only the intended files
  changed (`cmd/api/main.go`, `cmd/api/main_test.go` modified; `.env.example`,
  `cmd/api/env_contract_test.go`, `vercel.json` new); `go.mod`/`go.sum` unchanged
  (**no new dependency**); `.env` untracked; no secrets in the diff (§XV).
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — the standing, explicit,
  pre-approved TeamLead/user temporary rule (repository has no remote; `dev` is a
  stale legacy tree), consistent with the B002–B007 deviation.
- **Open/deferred / risks**: the documented framework-preset `vercel.json` shape is
  pinned by `TestVercelConfig` but has not been validated against a live
  `vercel build` / preview deploy (network egress was blocked during the docs
  review) — a preview deploy is advisable before the first real deploy. Next:
  `B009` (GitHub release-event webhook, `internal/server`), then `B010` (Vercel
  cron daily post + Qdrant keep-alive).
- **`vercel.json` corrected after docs review (2026-11-27)**: the initial config
  used the legacy `builds`/`@vercel/go`/`routes` shape; checking it against the
  vendored Vercel docs (`.opencode/docs/vercel2.md` Go runtime,
  `.opencode/docs/vercel1.md` property reference — neither documents `builds`, and
  the Go preset auto-detects `cmd/api/main.go`) showed the config should be the
  framework preset alone. Reworked by Coder, re-verified by TeamLead (`make check`
  green; `TestVercelConfig` now fails if `builds`/`routes`/`crons` are
  reintroduced). Not yet committed at the time of this record.

## Appendix — B009 acceptance (2026-11-27)

Accepted `B009` by TeamLead (independently verified). Executed by Coder.

- **Scope**: `internal/server` (`server.go`, `doc.go`, `server_test.go`) +
  `cmd/api/main.go` wiring. No new dependency.
- **`/api/post` now accepts two payload shapes**, selected by the
  `X-GitHub-Event` header after the existing HMAC gate: a GitHub `release` event,
  or the unchanged generic `{"seed"}` body. A new unexported `releasePayload`
  parses the minimal subset (`action`, `repository.full_name`,
  `release.tag_name`/`name`/`html_url`); unknown fields ignored. Only
  `action == "published"` posts — any other action
  (created/edited/deleted/prereleased/unpublished) is acknowledged `200` with no
  collaborator call; blank name AND tag → `400`.
- **Seed**: first non-blank of `release.name`, `release.tag_name`.
- **Release-info header**: built from structured metadata only (repo full name,
  release name/tag, `html_url`) — the release body/notes is never parsed or
  published; format `Release: <repo>\n<name> (<tag>)\n<url>`. It is prepended to
  the rendered post after passing the content-safety checker (constitution §XVI).
- **§XVI/§XVII**: a new required `Checker` interface (`Check(text string) error`)
  was injected into `internal/server` and wired from the existing `*filter.Filter`
  in `cmd/api` (`_ server.Checker = (*filter.Filter)(nil)`); `New` fails closed on
  a nil checker. The release header is checked **alone** (the EN/RU sections are
  filtered inside the generator, so the combined text is covered by both). The
  release payload is authenticated by HMAC but still treated as untrusted data.
- **TDD honoured (§II)**: RED captured first (build failure on `undefined:
  server.Checker`), then GREEN; all edges stubbed, no network.
- **Verified by TeamLead (not on trust)**: fresh uncached `make check` green —
  gofmt clean, build/vet ok, golangci-lint 0 issues, `go test -race ./...` passes;
  `internal/server` 92.3% coverage; targeted release tests all pass; only the four
  intended files; `go.mod`/`go.sum` unchanged; no secret/debug leakage in the
  diff.
- **Committed** `ed11c2f` (code). A separate docs commit records this acceptance.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — the standing, explicit,
  pre-approved TeamLead/user temporary rule (repository has no remote; `dev` is a
  stale legacy tree), consistent with the B002–B008 deviation.
- **Open/deferred / risks**: GitHub also emits a `released` action when a
  pre-release is promoted to a release — this handler posts only on `published` (a
  candidate follow-up). Dedup/idempotency of repeated GitHub deliveries is deferred
  (serverless; a redelivered `published` event would post again). Next: `B010`
  (Vercel cron daily post + Qdrant keep-alive).

## Appendix — B010 acceptance (2026-11-27)

Accepted `B010` by TeamLead (independently verified). Executed by Coder; the
acceptance record was written by TeamLead because Keeper was unavailable (the
Keeper run was cancelled — same fallback as T004).

- **Scope**: `internal/server` (`server.go`, `server_test.go`, `doc.go`),
  `internal/rag` (`ping.go`, `ping_test.go`, new), `cmd/api` (`main.go`,
  `main_test.go`, `env_contract_test.go`), `vercel.json`, `.env.example`.
  `README.md`/`AGENTS.md` document the new trigger. No new dependency.
- **`GET /api/cron`** (new route): Vercel Cron invokes it once a day. It is
  gated by `Authorization: Bearer $CRON_SECRET` (constant-time compare via
  `subtle.ConstantTimeCompare`; an empty configured secret rejects every request,
  so the endpoint fails closed). Non-GET → `405` with `Allow: GET`. The HMAC gate
  is not used here: Vercel cannot sign a body, so the Bearer secret is the
  authentication.
- **Keep-alive (§XIV)**: a new `internal/rag.Pinger` performs a read-only
  `GET /collections` with the `api-key` header and a 30 s timeout. The cron
  handler runs it first; a failure is logged and **non-fatal**, so the daily post
  still attempts (the post's own retrieval would surface an outage anyway).
- **Daily post**: reuses the existing retrieve → generate → render → publish
  pipeline. The seed is picked from `CRON_SEEDS` by `UTC YearDay() % len(seeds)`
  — stateless and deterministic per day. A cron publish runs exactly once; a
  pipeline failure returns `502` with no partial or duplicate post. Success
  response: `{"status":"posted","message_id":N,"keep_alive":"ok|failed"}`.
- **Configuration**: `CRON_SECRET` and `CRON_SEEDS` are **optional** env vars
  (fail closed without the secret; keep-alive-only without seeds). No pinger →
  `503`; no seeds → `503` after the keep-alive. `vercel.json` gains
  `crons: [{"path": "/api/cron", "schedule": "0 9 * * *"}]` — once daily at
  09:00 UTC, within the Hobby limit. `.env.example` documents both variables.
- **TDD honoured (§II)**: RED captured first (build failure on undefined
  `rag.Pinger`/`server.WithCronSecret`/`WithCronSeeds`/`WithClock`), then GREEN;
  all edges stubbed, no network.
- **Verified by TeamLead (not on trust)**: fresh `make check` green — gofmt
  clean, build/vet ok, golangci-lint 0 issues; uncached `go test -race -count=1
  ./...` all pass; `internal/server` 94.5% and `internal/rag` 93.5% coverage;
  cron/Pinger/contract tests all pass; only the intended files changed;
  `go.mod`/`go.sum` unchanged; no secret/debug leakage.
- **Committed** `aa34541` (code). A separate docs commit records this acceptance.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — the standing, explicit,
  pre-approved TeamLead/user temporary rule (repository has no remote; `dev` is a
  stale legacy tree), consistent with the B002–B009 deviation. The Coder also
  edited `README.md`/`AGENTS.md`, which the iteration protocol assigns to Keeper;
  ownership was transferred to the TeamLead rather than reverted.
- **Open/deferred / risks**: keep-alive failures are logged only (no metric);
  Vercel Hobby function-duration limits are not configured here (end-to-end
  validation is T003); a redelivered cron invocation would post again (no
  idempotency); the `/api/cron` 503 paths are not logged. Next: `T003`
  (end-to-end validation + observability).

## Follow-up — B010 gaps (2026-11-27)

Reviewed B010's open risks with the user; the decisions below are recorded here only (no code changes in this note).

- **Cron 503 logging: yes.** The two `/api/cron` 503 paths in `internal/server/server.go` (no pinger configured / no seeds configured) currently return silently. A `slog` warning/error carrying a `missing=pinger|seeds` attribute (no secrets) makes a misconfigured cron diagnosable in logs. Registered as `B014` (TDD per §II).
- **Metrics for keep-alive failures: no dedicated provider.** Budget-zero rules out a paid metrics backend; Vercel Hobby offers logs/traces, not custom counters. The keep-alive failure is already logged; standardise the log event and rely on log-based alerting, verified in `T003`.
- **Hobby duration: 300 s.** With Fluid Compute the Hobby default and maximum is 300 s (Go runtime; `.opencode/docs/vercel4.md` / `vercel5.md`). Cron invocations are function invocations, so 300 s applies. `T003` must verify the deployed `timeout` via `vercel inspect <deployment> --json` and measure the pipeline wall time; set `maxDuration` only if a legacy lower value is observed.

## Appendix — B014 acceptance (2026-11-27)

Accepted `B014` by TeamLead (independently verified). Executed by Coder.

- **Scope**: `internal/server` (`server.go`, `server_test.go`). No new dependency.
- **Change**: the two previously-silent `/api/cron` 503 misconfiguration paths in
  `handleCron` — no pinger configured and no seeds configured — now each emit a
  `s.logger.WarnContext(...)` with a `missing` attribute of `"pinger"` / `"seeds"`,
  so a misconfigured cron is diagnosable in logs. The HTTP response is unchanged
  (503, "cron is not configured"); only the literal `pinger`/`seeds` is logged —
  no secret, no request data.
- **TDD honoured (§II)**: RED first (both new tests failed with "no … log entry
  captured"), then GREEN. A `captureHandler` (`slog.Handler` recording level,
  message and attrs in memory) is injected via `WithLogger`; the cron harness was
  split into `newCronHarness` (unchanged) and `newCronHarnessWithLogger`.
- **Verified by TeamLead (not on trust)**: `make check` green — gofmt clean,
  build/vet ok, golangci-lint 0 issues, `go test -race` all pass
  (`internal/server` 96.0%); both new tests pass uncached
  (`go test -race -count=1`); only the two intended files changed; `go.mod`/
  `go.sum` unchanged; no secret/debug leakage.
- **Committed** `e69cab1` (code). A separate docs commit records this acceptance.
- **Branch note (deviation)**: executed on the existing branch
  `feature/library-ingest` (not a new per-task branch) — the standing, explicit,
  pre-approved TeamLead/user temporary rule (repository has no remote; `dev` is a
  stale legacy tree), consistent with the B002–B010 deviation.
- **Open/deferred**: no metrics/alerting for keep-alive failures (budget-zero;
  log-based only) — verified in `T003`. Next: `T003` (end-to-end validation +
  observability).
