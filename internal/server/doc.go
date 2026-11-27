// Package server is the HTTP layer of the publishing bot: it exposes
// /api/post (generate and publish a bilingual post) and /api/webhook (inbound
// updates), both gated by HMAC verification of a shared secret before any work
// is done.
//
// The package owns neither retrieval, nor generation, nor publishing: each is
// injected as a narrow consumer-side interface (Retriever, Generator,
// Publisher), so a handler can be exercised entirely in memory, without a live
// Qdrant, inference provider or Telegram endpoint (constitution II). The
// concrete implementations live in internal/retrieval, internal/generate and
// internal/telegram and are wired in cmd/api.
//
// Security (constitution: Security Requirements, XV): every request must carry a
// GitHub-style X-Hub-Signature-256 header whose value is "sha256=" followed by
// the hex HMAC-SHA256 of the raw request body under the shared secret. The
// signature is compared in constant time (hmac.Equal) and the gate fails closed:
// a blank secret, a missing or malformed header, or a mismatched digest is
// rejected with 401 before retrieval, generation or publishing. The secret is
// never logged and never echoed in a response.
//
// A post is published at most once and only when it is complete: retrieval,
// generation and rendering must all succeed first, and a failure at any stage
// returns an error response without publishing a partial post (constitution
// XIV). Inbound payload handling beyond acknowledgement is a later task (B011).
package server
