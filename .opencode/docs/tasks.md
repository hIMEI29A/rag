# Task registry

The single source of truth for task state in this repository. Every task — done
or planned — appears here exactly once. The plan log holds design rationale and
history only; it does not carry task status or a backlog.

Plan location for this project: `.opencode/plan/YYYY-MM-DD-<topic>.md` (the
pre-existing convention, retained). The active design plan is
`.opencode/plan/2026-11-25-telegram-rag-bot.md`; tasks below are grouped and
ordered by that plan's milestones (M0–M7). A task is marked `[X]` the moment it
is accepted.

## Format

- [X] <PREFIX><NNN> - <SHORT_DESCRIPTION>   completed
- [ ] <PREFIX><NNN> - <SHORT_DESCRIPTION>   planned

The prefix names the group/area (see the legend); the number is zero-padded to
three digits. Identifiers are stable: never renumber, never reuse a retired
identifier.

## Legend

| Prefix | Area |
|---|---|
| `T` | General tasks |
| `R` | rag / collection creator |
| `B` | bot / generation / serverless |

## M0 — Decisions & scaffolding

- [X] T001 - Amend the constitution for the multi-component system
- [X] T002 - Restructure the repo into `cmd/rag` + `cmd/api` + `internal/`

## Corpus prep

- [X] T004 - Improve Markdown formatting of `01-it-articles/*.md` (heading hierarchy, bold, etc.) — done, prose untouched

## M1 — Collection creator

- [X] R001 - Switch ingest/query to Qdrant Cloud Inference (free model); drop llama.cpp; store chunk text in payload
- [X] R002 - Ingest the three corpora into Qdrant Cloud collections — `tech` collection, 137 chunks from `01-it-articles`; other two corpora not on disk
- [X] R003 - Enforce the dimension/collection guard; document collection config — accepted 2026-11-25; **TDD deviation** (built test-after, Principle II not followed — see `.opencode/plan/2026-11-25-r003-collection-guard.md`); committed `85d31b7`

## M2 — Generation core

- [X] B001 - Retrieval layer: multi-collection Qdrant query — accepted 2026-11-27; new `internal/retrieval` package, TDD honoured; committed `fb13183`
- [X] B002 - Recipe engine + prompt assembly (persona, taboos, context) — accepted 2026-11-27; new `internal/prompt` package (recipe loader + prompt assembler), TDD honoured; §XVI/§XVII enforced
- [X] B003 - Pluggable OpenAI-compatible LLM client — accepted 2026-11-27; new `internal/llm` package (provider-agnostic OpenAI-compatible chat client), TDD honoured; committed `e837057`
- [X] B004 - Taboo output filter (blocklist + validation) — accepted 2026-11-27; new internal/filter package (taboo output filter: blocklist + length/shape validation), TDD honoured; committed 876a0a6
- [X] B005 - Bilingual EN+RU generation in one post — accepted 2026-11-27; new `internal/generate` package (EN generation → EN filter → RU translation → RU filter, two sequential calls), TDD honoured; 100.0% coverage; §XVI/§XVII enforced

## M3 — Telegram poster

- [X] B006 - Telegram Bot API client (channel posting) — accepted 2026-11-27; new internal/telegram package (Bot API client + channel posting), TDD honoured (RED→GREEN); 91.3% coverage; §XV token never logged or leaked in errors; no new deps; make check green (0 lint issues)

## M4 — Vercel server

- [X] B007 - `cmd/api` server: `/api/post` + `/api/webhook` (HMAC) — accepted 2026-11-27; new `internal/server` package (HMAC-gated `/api/post` + `/api/webhook` handlers, DI over narrow Retriever/Generator/Publisher interfaces); `cmd/api` rewired to build collaborators from the environment; TDD honoured (RED→GREEN); §XIV/§XV/§XVI/§XVII honoured; no new deps; make check green (internal/server 89.9% coverage)
- [X] B008 - `vercel.json` + environment/secrets wiring — accepted 2026-11-27; repo-root `vercel.json` reduced to the documented Go framework preset (framework `go` only; the preset auto-detects the root `go.mod` + `cmd/api/main.go` entrypoint — no legacy `builds`/`routes`, no cron) + committed placeholder-only `.env.example` (16 vars) + centralized env contract in `cmd/api` (`requiredEnvVars`/`optionalEnvVars` + `missingEnv`, behaviour-preserving); TDD honoured (RED→GREEN); make check green (cmd/api coverage); no new deps; §XV honoured (no secrets)

## M5 — Triggers

- [X] B009 - GitHub webhook release-event handling — accepted 2026-11-27; `/api/post` now handles a GitHub `release` webhook (X-GitHub-Event) in addition to the generic `{"seed"}` body; only the `published` action posts; seed from release metadata; a content-checked release-info header is prepended; new required `Checker` dep; TDD honoured; make check green (internal/server 92.3%); committed `ed11c2f`
- [X] B010 - Vercel cron daily post + Qdrant keep-alive — accepted 2026-11-27; new `GET /api/cron` in `internal/server` gated by a Vercel-style `Authorization: Bearer $CRON_SECRET` (constant-time, fail-closed); Qdrant keep-alive via a new `internal/rag.Pinger` (`GET /collections`, non-fatal); daily post reuses the publish pipeline with a seed rotating over `CRON_SEEDS` by UTC day-of-year; optional `CRON_SECRET`/`CRON_SEEDS`; `vercel.json` gains `crons` (`0 9 * * *`); TDD honoured (RED→GREEN); make check green (internal/server 94.5%); no new deps; committed `aa34541`

## M6 — End-to-end validation

- [X] B014 - Log the cron 503 misconfiguration paths (no pinger / no seeds) — accepted 2026-11-27; both `/api/cron` 503 paths in `internal/server` now log a `slog` warning with `missing=pinger|seeds`; HTTP response unchanged; TDD honoured (RED→GREEN); make check green (internal/server 96.0%); no new deps; committed e69cab1
- [ ] T003 - End-to-end validation + observability: verify Fluid Compute is enabled and the deployed function duration is 300s (Hobby default = maximum) via `vercel inspect <deployment> --json`; measure `/api/cron` wall time (keep-alive + retrieval + 2 LLM calls + Telegram, including a cold/suspended Qdrant case); confirm the B014 503 logs and standardise the keep-alive failure log event; no dedicated metrics provider — log-based alerting only.

## M7 — Later

- [ ] B011 - User dialogue + command/template syntax
- [ ] B012 - Prompt-injection & RAG-poisoning defenses
- [ ] B013 - Frontend

## Refactors

- [X] T005 - Move the rag CLI entry point (Main, dispatch, env wiring) out of internal/rag into cmd/rag — accepted 2026-11-27; `cmd/rag` now owns `main`/dispatch/flag parsing/usage text/all env wiring and `internal/rag` is a pure library that reads no process environment; library API opened up (`IngestOptions`/`IngestPaths`/`SearchSimilar` exported; the Qdrant delete endpoint threaded through `IngestOptions.QdrantBaseURL`/`QdrantAPIKey`; `DefaultEmbedModel`/`DefaultEmbedDim` exported); CLI tests moved to `cmd/rag` with package-private scaffolding (no new package); TDD honoured (RED→GREEN); `make check` green (`cmd/rag` 100.0%, `internal/rag` 92.4%); no new deps; `cmd/api` untouched; committed `50bd023`
