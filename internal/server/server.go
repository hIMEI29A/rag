// server.go implements the HTTP handlers and the shared inbound contract: it
// routes /api/post and /api/webhook through an HMAC-SHA256 gate over the raw
// request body, then orchestrates the injected retriever, generator and
// publisher for a post, or acknowledges an inbound update.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/hIMEI29A/rag/internal/generate"
	"github.com/hIMEI29A/rag/internal/retrieval"
)

const (
	// postPath generates and publishes one bilingual post.
	postPath = "/api/post"
	// webhookPath acknowledges inbound updates; payload handling is B011.
	webhookPath = "/api/webhook"

	// signatureHeader carries the HMAC-SHA256 signature of the raw request
	// body, following the GitHub convention.
	signatureHeader = "X-Hub-Signature-256"
	// signaturePrefix is the algorithm prefix of the signature header value.
	signaturePrefix = "sha256="

	// MaxBodyBytes caps the size of an inbound request body, so a hostile body
	// cannot exhaust memory. A larger body is rejected with 413.
	MaxBodyBytes = 1 << 20 // 1 MiB
)

// errBodyTooLarge reports that a request body exceeded MaxBodyBytes.
var errBodyTooLarge = errors.New("server: request body exceeds the size limit")

// Retriever retrieves the grounding context for a seed query across the
// configured collections. A *retrieval.Retriever satisfies it.
type Retriever interface {
	Retrieve(ctx context.Context, query string, collections []string) ([]retrieval.Result, error)
}

// Generator produces one complete bilingual post for a seed, grounded in the
// retrieved context. A *generate.Generator satisfies it; the generator applies
// the content-safety filter internally.
type Generator interface {
	Generate(ctx context.Context, seed string, context []retrieval.Result) (generate.Post, error)
}

// Publisher delivers a rendered post to the destination channel and returns the
// provider's message id. A *telegram.Client satisfies it.
type Publisher interface {
	SendMessage(ctx context.Context, text string) (int, error)
}

// server holds the injected collaborators and the immutable configuration of
// the HTTP layer. It is safe for concurrent use once constructed: each request
// reads only this state and its own request-scoped values.
type server struct {
	secret      []byte
	gen         Generator
	ret         Retriever
	pub         Publisher
	collections []string
	logger      *slog.Logger
}

// Option configures a server. An option returns an error when given a value that
// cannot be part of a valid server, so a misconfiguration is reported by New
// rather than surfacing at the first request.
type Option func(*server) error

// WithCollections sets the collections the retriever queries for a post, in
// order. Blank names are dropped. At least one collection is required; New
// rejects a server left with none.
func WithCollections(names ...string) Option {
	return func(s *server) error {
		s.collections = nonBlank(names)
		return nil
	}
}

// WithLogger sets the logger used for diagnostics; a nil logger restores the
// default (slog.Default). The logger never records the shared secret.
func WithLogger(l *slog.Logger) Option {
	return func(s *server) error {
		s.logger = l
		return nil
	}
}

// New builds the HTTP handler serving /api/post and /api/webhook from the given
// dependencies. A generator, retriever and publisher are required, and at least
// one collection must be configured; a nil dependency or an empty collection
// list returns a descriptive error — never a panic — so a misconfigured server
// fails at construction rather than at the first request.
//
// secret is the shared HMAC key. It may be empty, in which case every request
// is rejected: the gate fails closed rather than admitting unverified traffic
// (constitution, Security Requirements).
func New(secret string, gen Generator, ret Retriever, pub Publisher, opts ...Option) (http.Handler, error) {
	if gen == nil {
		return nil, errors.New("server: generator is required")
	}
	if ret == nil {
		return nil, errors.New("server: retriever is required")
	}
	if pub == nil {
		return nil, errors.New("server: publisher is required")
	}

	s := &server{
		secret: []byte(secret),
		gen:    gen,
		ret:    ret,
		pub:    pub,
		logger: slog.Default(),
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(s); err != nil {
			return nil, err
		}
	}
	if len(s.collections) == 0 {
		return nil, errors.New("server: at least one collection is required")
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}

	mux := http.NewServeMux()
	mux.HandleFunc(postPath, s.handlePost)
	mux.HandleFunc(webhookPath, s.handleWebhook)
	return mux, nil
}

// handlePost verifies the request, then runs the post pipeline in order: derive
// the seed, retrieve the grounding context, generate the bilingual post, render
// it and publish it. A failure at any stage returns an error response and no
// post is published; a post is never published twice.
func (s *server) handlePost(w http.ResponseWriter, r *http.Request) {
	body, ok := s.accept(w, r)
	if !ok {
		return
	}

	seed, err := decodeSeed(body)
	if err != nil {
		s.logger.WarnContext(r.Context(), "server: rejecting post", "err", err)
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	ctx := r.Context()

	context, err := s.ret.Retrieve(ctx, seed, s.collections)
	if err != nil {
		s.fail(w, ctx, "retrieve", err)
		return
	}

	post, err := s.gen.Generate(ctx, seed, context)
	if err != nil {
		s.fail(w, ctx, "generate", err)
		return
	}

	text := post.Render()
	if text == "" {
		s.fail(w, ctx, "render", errors.New("generated post is empty"))
		return
	}

	id, err := s.pub.SendMessage(ctx, text)
	if err != nil {
		s.fail(w, ctx, "publish", err)
		return
	}

	writeJSON(w, http.StatusOK, postResponse{Status: "posted", MessageID: id})
}

// handleWebhook verifies the request and acknowledges an inbound update. The
// payload is not acted upon yet: command and dialogue handling is a later task
// (B011), so the update is acknowledged with 200 to stop the sender retrying.
func (s *server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.accept(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, ackResponse{Status: "ok"})
}

// accept enforces the shared inbound contract: POST only, a bounded body, and a
// valid HMAC-SHA256 signature over the raw body. It writes the rejection
// response itself and reports false, so a caller performs no work for a request
// that is not verified.
func (s *server) accept(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return nil, false
	}

	body, err := readBody(r)
	if errors.Is(err, errBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return nil, false
	}
	if err != nil {
		s.logger.WarnContext(r.Context(), "server: reading request body", "err", err)
		writeError(w, http.StatusBadRequest, "could not read request body")
		return nil, false
	}

	if !s.verified(r, body) {
		s.logger.WarnContext(r.Context(), "server: rejecting unverified request", "path", r.URL.Path)
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return nil, false
	}
	return body, true
}

// verified reports whether the request carries a signature that authenticates
// its raw body under the configured secret.
func (s *server) verified(r *http.Request, body []byte) bool {
	return verifySignature(s.secret, body, r.Header.Get(signatureHeader))
}

// fail logs the detailed cause and answers with a generic gateway error, so an
// internal error detail or secret is never echoed to the caller.
func (s *server) fail(w http.ResponseWriter, ctx context.Context, stage string, err error) {
	s.logger.ErrorContext(ctx, "server: post failed", "stage", stage, "err", err)
	writeError(w, http.StatusBadGateway, "request could not be completed")
}

// verifySignature reports whether header authenticates body under secret. It
// fails closed: an empty secret, an absent or blank header, a scheme other than
// sha256, a non-hex digest, or a digest that does not match never verifies. The
// digest comparison uses hmac.Equal, so it is constant-time.
func verifySignature(secret, body []byte, header string) bool {
	if len(secret) == 0 {
		return false
	}
	if !strings.HasPrefix(header, signaturePrefix) {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimPrefix(header, signaturePrefix))
	if err != nil {
		return false
	}

	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(provided, mac.Sum(nil))
}

// readBody reads the request body, bounded by MaxBodyBytes. A body larger than
// the limit is reported as errBodyTooLarge without being buffered in full.
func readBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("server: read body: %w", err)
	}
	if len(body) > MaxBodyBytes {
		return nil, errBodyTooLarge
	}
	return body, nil
}

// postRequest is the JSON body of a /api/post request. GitHub release-event
// parsing is a later task (B009); a generic seed is enough here.
type postRequest struct {
	Seed string `json:"seed"`
}

// decodeSeed extracts the non-blank seed from a request body. Unknown fields are
// ignored so the body can grow a richer shape later.
func decodeSeed(body []byte) (string, error) {
	var req postRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", fmt.Errorf("server: decode post request: %w", err)
	}
	seed := strings.TrimSpace(req.Seed)
	if seed == "" {
		return "", errors.New("server: seed is empty")
	}
	return seed, nil
}

// postResponse is the success body of /api/post.
type postResponse struct {
	Status    string `json:"status"`
	MessageID int    `json:"message_id"`
}

// ackResponse is the success body of /api/webhook.
type ackResponse struct {
	Status string `json:"status"`
}

// errorResponse is the body of every error response.
type errorResponse struct {
	Error string `json:"error"`
}

// writeJSON writes v as a JSON response with the given status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes a JSON error response with the given status and message.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

// nonBlank returns names trimmed of surrounding whitespace with blank entries
// dropped, preserving order.
func nonBlank(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}
