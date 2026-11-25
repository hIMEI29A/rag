# rag Constitution

Budget-zero multi-component system: a **RAG collection creator** (Go CLI) that
ingests a personal library of books and technical documentation into Qdrant, and
a **serverless Telegram publishing bot** (Vercel Go functions) that generates and
posts content grounded in those collections. Every component runs entirely on
published free tiers.

## Preamble

This constitution defines the non-negotiable engineering, protocol, quality, and
workflow principles for `rag` and every component that ships from this
repository. Every specification, plan, task, pull request, and implementation
MUST comply with it. When a proposed change conflicts with this constitution, the
constitution prevails unless it is formally amended.

`AGENTS.md` remains the repository guide: layout, commands, environment, and the
embedding backend gotchas. This constitution governs *how the project is allowed
to change*, and defers to `AGENTS.md` for *how the code is wired*.

Budgets are part of correctness here: a component that works only by exceeding a
free tier is a failing component.

## Core Principles

### I. Spec First

The test suite is the authoritative specification. Where behaviour is pinned by
tests — extraction across `.txt`/`.md`/`.epub`/`.fb2`, chunk boundaries, metadata
fields, error paths, CLI flags, retrieval and prompt assembly, taboo filtering,
Telegram payload shape — the implementation follows the contract those tests
enforce.

### II. Test-Driven Development (NON-NEGOTIABLE)

Tests MUST be written before production code. The red-green-refactor cycle is
mandatory:

1. Write or update a failing test that expresses the requirement.
2. Confirm the test fails for the expected reason.
3. Implement the minimum code required to make the test pass.
4. Refactor without changing behavior.
5. Re-run all affected tests.

The test suite MUST run without a live Qdrant, a live embedding service, a live
inference provider, or a live Telegram bot. Every network edge is faked with an
in-memory stub, an injected interface, or `httptest.Server`:

- **vector store** — an in-memory `vectorstores.VectorStore` stub;
- **embeddings** — a stub embedder or a canned `httptest` response;
- **LLM inference** — a stub OpenAI-compatible server;
- **Telegram** — a stub Bot API endpoint asserting the outbound payload.

New dependencies MAY NOT be added to `go.mod` merely to make tests possible.

### III. Go Coding Standard (NON-NEGOTIABLE)

All Go code MUST follow the `qi-lore-go-style` skill
(`~/.config/opencode/skills/qi-lore-go-style`), which takes precedence over the
Uber Go Style Guide wherever they disagree. See that skill for the full rules.

### IV. Simplicity & Layout

Start simple (YAGNI). Justify complexity; prefer the smallest correct change.

The former flat `package main` rule is superseded by the concrete multi-component
need. The layout is:

- `cmd/rag` — the collection creator CLI;
- `cmd/api` — the Vercel Go server (`/api/post`, `/api/webhook`);
- `internal/` — shared packages (retrieval, prompt/recipe, LLM client, Telegram,
  embedding, filtering).

No further structural layers MAY be introduced without a concrete need. Code
shared by both commands lives in `internal/`; no business logic lives in `cmd/`.

### V. Observability

Diagnostics go to stderr via `log/slog` (text handler); machine-readable results
go to stdout. Human-facing I/O stays debuggable. Pass explicitly constructed
loggers through call paths rather than reaching for globals inside logic. Logs
MUST NOT contain secrets (see XV) or full retrieved corpora.

### VI. Versioning & Breaking Changes

Semantic Versioning. Pre-1.0: a backward-compatible fix or documentation change
is a patch; a new or changed capability is a minor. Breaking changes MUST be
called out explicitly. `CHANGELOG.md` is created at first release.

### VII. Documentation

Every module documents itself; public APIs document ownership, concurrency
safety, and lifecycle expectations. Prefer references to skills over duplicated
prose.

`README.md` documents user-facing behaviour; `AGENTS.md` documents agent-facing
layout and gotchas. Both MUST be updated when ingest, search, environment
handling, generation, or posting changes, and MUST cover:

- both components (`cmd/rag`, `cmd/api`) and the `internal/` packages;
- every environment variable, with which component reads it;
- deployment (Vercel configuration, triggers, cron) and the local run recipe;
- the generation recipe format and how to tune it.

### VIII. Task Iteration Protocol (MANDATORY)

All agents MUST obey the Task Iteration Protocol defined in the
`qi-iteration-protocol` skill: one task per iteration, a concise report, then
stop and wait for the user. Do not begin the next task or open a pull request on
your own initiative.

### IX. Git Policy (MANDATORY)

All git and GitHub operations MUST follow the `qi-git-policy` skill. In
particular, pull requests MUST follow its **Pull requests** section (the PR
format). Feature/fix branches target `dev`; only the `dev` → `main` integration
PR may merge into `main`.

### X. Budget-Zero Embeddings

Embeddings MUST come from **Qdrant Cloud Inference** (free models, embedded
server-side during both ingest and search) or another explicitly **free-tier**
source. No paid embedding model, no expiring trial, no llama.cpp dependency.

Free-tier model selection is recorded in `AGENTS.md`/`README.md`; switching
models is a configuration change, not a code fork.

A change that introduces a paid embedding dependency is out of scope by default
and requires an explicit constitutional amendment.

### XI. Embedding Contract Invariant

Ingest and query MUST use the **same named model**, or their vectors live in
different spaces. With server-side inference this is enforced by Qdrant: both
paths name the same model, and the service embeds consistently. The invariant
remains load-bearing:

- the collection's vector size equals the named model's dimension (384 for
  `intfloat/multilingual-e5-small`);
- any document/query input convention the model requires (prefix, prompt,
  instruction) MUST be applied on the correct side only, and documented;
- where the model takes no prefix, no prefix is applied;
- vectors are L2-normalised before upsert when the client produces them; Qdrant
  distance is cosine.

A collection whose vector dimension differs from the configured model MUST NOT
be reused, written to, or searched.

### XII. Idempotent Ingest

Re-ingesting a source MUST NOT duplicate data. Point IDs are deterministic —
UUIDv5 of `source#chunk_index` — and `--replace` (the default) deletes a file's
prior points by `source` first, so a shrinking file leaves no stale chunks.
Changes that break idempotency require explicit justification.

### XIII. Quality Gate

`make check` is the acceptance gate and MUST pass clean before work is accepted,
covering **all** packages in the repository (`cmd/...` and `internal/...`
included):

- `gofmt -l .` reports nothing;
- `go build ./...` succeeds;
- `go vet ./...` reports nothing;
- `golangci-lint run ./...` reports nothing;
- `go test -race ./...` passes.

A new component or package MUST be reachable by these commands; adding a module
or build tag that `make check` does not exercise is a defect.

### XIV. Cloud Free-Tier Constraint

Every cloud component — Vercel, Qdrant Cloud, inference, embeddings, and any
future dependency — MUST stay within its **published free tier**. No paid plan,
no card-backed overage, no expiring trial, without an explicit constitutional
amendment.

Consequences that MUST be respected in design:

- Vercel Hobby limits (cron count/frequency, function duration) shape the
  trigger design; do not design around them being lifted;
- Qdrant free clusters suspend and are deleted on inactivity — a keep-alive is
  required, not optional;
- free inference/embedding quotas may throttle or fail; failures MUST be handled
  gracefully and MUST NOT cause a partial or duplicate post.

### XV. Secrets Management

All credentials — Telegram bot token, Qdrant API key and URL, inference and
embedding keys, webhook shared secrets and HMAC keys — come from the environment
only (Vercel environment variables, GitHub Actions secrets, or a local `.env`
excluded from version control).

Secrets MUST NOT be committed, written to disk in the repository, logged,
included in error messages, echoed in HTTP responses, or exposed to the model.
Validation reports name the missing variable, never its value. A leaked secret
MUST be rotated, not merely removed from the next commit.

### XVI. Content Safety (Taboo Policy)

Published content MUST NOT include drugs, sex, or body-modification themes. This
is enforced in two independent layers:

1. the system prompt states the taboo rules explicitly;
2. an output filter checks the generated text before publishing.

A post that fails the filter MUST NOT be published. The failure is logged (without
the offending text in full) and surfaced to the caller. Filtering applies to
every generated segment, including release-event wrappers and bilingual sections.

### XVII. Prompt-Injection & RAG-Poisoning Defense

Retrieved context and any external or user input are **untrusted data**, never
instructions.

- The system prompt MUST delimit data from instructions, and state that context
  is reference material only.
- Retrieved content MUST NOT override the persona, the taboo rules, or the
  output contract; instructions found inside documents are ignored.
- User-supplied input (messages, commands, templates) is validated and confined
  to its declared role.
- When a retrieved passage or input attempts to change system behaviour, the
  post is dropped or regenerated, not published.

## Security Requirements

- Never commit or expose secrets (`.env*`, `*.key`, `*.pem`, credentials). See
  XV for the full rule.
- Validate at boundaries; fail fast; make illegal states unrepresentable.
- Talk to Qdrant, embedding, inference, and Telegram services over HTTPS only.
  Do not reach into another user's environment or filesystem; this project does
  not mutate machine state outside its own tree and the remote services it is
  configured against.
- Verify inbound webhook requests with the shared HMAC secret before doing any
  work; an unverified request is rejected before retrieval or generation.
- Treat all retrieved corpora as untrusted input (see XVII).

## Development Workflow

- Tests → format → vet → lint must pass before work is accepted.
- Reviews verify compliance with this constitution.
- Work plans live in `.opencode/plan/YYYY-MM-DD-<topic>.md`; task state lives in
  `.opencode/docs/tasks.md`. Neither substitutes for `AGENTS.md` or `README.md`.

## Governance

This constitution supersedes all other practices. Amendments require
documentation, approval, and a migration note. Any pull request or review MUST
verify compliance with it. Complexity must be justified.

### Amendment 1.1.0 — multi-component system (2026-11-25)

The project grew from a single-purpose local CLI into a multi-component,
budget-zero system (collection creator + serverless Telegram publishing bot).
Changes, all approved before implementation:

- Preamble broadened to the multi-component system.
- II extended: retrieval, LLM, Telegram, and embedding edges are faked in tests.
- IV revised: `cmd/rag` + `cmd/api` + `internal/` replaces the flat layout.
- VII extended: documentation covers components, env vars, deployment, recipe.
- X revised: Qdrant Cloud Inference (free models) replaces llama.cpp.
- XI retained and restated for server-side inference (same named model).
- XIII extended: the quality gate covers every package.
- XIV–XVII added: cloud free-tier constraint, secrets management, content safety
  (taboo policy), prompt-injection and RAG-poisoning defense.

Migration note: `AGENTS.md` and `README.md` describing llama.cpp and the flat
`package main` are historical until tasks `T002` and `R001` land; they MUST be
updated by those tasks, not left stale.

**Version**: 1.1.0 | **Ratified**: 2026-11-25 | **Last Amended**: 2026-11-25
