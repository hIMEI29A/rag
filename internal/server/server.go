// server.go implements the HTTP handlers and the shared inbound contract: it
// routes /api/post and /api/webhook through an HMAC-SHA256 gate over the raw
// request body, then orchestrates the injected retriever, generator and
// publisher for a post, or acknowledges an inbound update. /api/post accepts
// either a generic {"seed"} body or a GitHub release-event payload, selected by
// the X-GitHub-Event header; a release post prepends a content-checked
// release-info header to the generated post. /api/cron is the Vercel daily
// trigger: it authenticates with a Bearer secret, keeps the Qdrant cluster
// alive with a cheap read, and publishes one post whose seed rotates by UTC
// day-of-year.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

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

	// eventHeader names the GitHub webhook event type; its value selects the
	// /api/post payload shape.
	eventHeader = "X-GitHub-Event"
	// releaseEvent is the eventHeader value for a GitHub release webhook.
	releaseEvent = "release"
	// releaseActionPublished is the only release action that produces a post.
	releaseActionPublished = "published"

	// MaxBodyBytes caps the size of an inbound request body, so a hostile body
	// cannot exhaust memory. A larger body is rejected with 413.
	MaxBodyBytes = 1 << 20 // 1 MiB

	// cronPath is the Vercel cron trigger: a daily keep-alive read plus a post
	// whose seed rotates by UTC day-of-year.
	cronPath = "/api/cron"
	// cronAuthHeader carries the Vercel cron authorization header.
	cronAuthHeader = "Authorization"
	// cronAuthPrefix is the scheme prefix of the cron authorization value.
	cronAuthPrefix = "Bearer "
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

// Checker validates a text segment against the content-safety policy before it
// is published; a *filter.Filter satisfies it. It is the same policy the
// generator applies to each generated section (constitution XVI).
type Checker interface {
	Check(text string) error
}

// Pinger keeps the Qdrant cluster alive with a cheap read; a *rag.Pinger
// satisfies it. A keep-alive failure is logged and never blocks a post
// (constitution XIV).
type Pinger interface {
	Ping(ctx context.Context) error
}

// server holds the injected collaborators and the immutable configuration of
// the HTTP layer. It is safe for concurrent use once constructed: each request
// reads only this state and its own request-scoped values.
type server struct {
	secret      []byte
	gen         Generator
	ret         Retriever
	pub         Publisher
	chk         Checker
	collections []string
	logger      *slog.Logger
	cronSecret  string
	pinger      Pinger
	seeds       []string
	now         func() time.Time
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

// WithCronSecret sets the Bearer secret Vercel sends on the cron trigger. A
// blank secret rejects every cron request: the endpoint fails closed.
func WithCronSecret(secret string) Option {
	return func(s *server) error {
		s.cronSecret = strings.TrimSpace(secret)
		return nil
	}
}

// WithCronSeeds sets the seeds the daily cron rotates through, in order. Blank
// seeds are dropped. With no seeds the cron endpoint still performs the
// keep-alive read but publishes nothing.
func WithCronSeeds(seeds ...string) Option {
	return func(s *server) error {
		s.seeds = nonBlank(seeds)
		return nil
	}
}

// WithPinger sets the Qdrant keep-alive used by the cron trigger. A nil pinger
// is rejected, so a misconfiguration is reported by New rather than at the
// first cron request.
func WithPinger(p Pinger) Option {
	return func(s *server) error {
		if p == nil {
			return errors.New("server: pinger is required")
		}
		s.pinger = p
		return nil
	}
}

// WithClock sets the clock the cron trigger uses to pick the daily seed. A nil
// clock is ignored, leaving time.Now in place.
func WithClock(now func() time.Time) Option {
	return func(s *server) error {
		if now != nil {
			s.now = now
		}
		return nil
	}
}

// New builds the HTTP handler serving /api/post, /api/webhook and /api/cron
// from the given dependencies. A generator, retriever, publisher and
// content-safety checker are required, and at least one collection must be
// configured; a nil dependency or an empty collection list returns a descriptive
// error — never a panic — so a misconfigured server fails at construction rather
// than at the first request.
//
// secret is the shared HMAC key. It may be empty, in which case every request is
// rejected: the gate fails closed rather than admitting unverified traffic
// (constitution, Security Requirements). The cron trigger is optional and is
// configured through WithCronSecret, WithCronSeeds and WithPinger; without them
// /api/cron answers 401 (no secret) or 503 (no pinger).
func New(secret string, gen Generator, ret Retriever, pub Publisher, chk Checker, opts ...Option) (http.Handler, error) {
	if gen == nil {
		return nil, errors.New("server: generator is required")
	}
	if ret == nil {
		return nil, errors.New("server: retriever is required")
	}
	if pub == nil {
		return nil, errors.New("server: publisher is required")
	}
	if chk == nil {
		return nil, errors.New("server: checker is required")
	}

	s := &server{
		secret: []byte(secret),
		gen:    gen,
		ret:    ret,
		pub:    pub,
		chk:    chk,
		logger: slog.Default(),
		now:    time.Now,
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
	mux.HandleFunc(cronPath, s.handleCron)
	return mux, nil
}

// handlePost verifies the request, then dispatches on the GitHub event type. A
// release event (X-GitHub-Event: release) takes the release path; every other
// request is treated as a generic {"seed"} post. Either way the post pipeline
// runs in order — derive the seed, retrieve the grounding context, generate the
// bilingual post, render it and publish it — and a failure at any stage returns
// an error response with no post published; a post is never published twice.
func (s *server) handlePost(w http.ResponseWriter, r *http.Request) {
	body, ok := s.accept(w, r)
	if !ok {
		return
	}

	if r.Header.Get(eventHeader) == releaseEvent {
		s.postRelease(w, r, body)
		return
	}

	seed, err := decodeSeed(body)
	if err != nil {
		s.logger.WarnContext(r.Context(), "server: rejecting post", "err", err)
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	s.publish(w, r.Context(), seed, "", "")
}

// publish runs the post pipeline for seed: retrieve the grounding context,
// generate the bilingual post, render it, prepend prefix (empty on the generic
// path) and publish the result exactly once. A failure at any stage returns an
// error response and publishes nothing. keepAlive is empty on the HMAC-gated
// endpoints; on the cron path it carries the keep-alive outcome and selects the
// richer cron response body.
func (s *server) publish(w http.ResponseWriter, ctx context.Context, seed, prefix, keepAlive string) {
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
	if prefix != "" {
		text = prefix + "\n\n" + text
	}

	id, err := s.pub.SendMessage(ctx, text)
	if err != nil {
		s.fail(w, ctx, "publish", err)
		return
	}

	if keepAlive == "" {
		writeJSON(w, http.StatusOK, postResponse{Status: "posted", MessageID: id})
		return
	}
	writeJSON(w, http.StatusOK, cronResponse{Status: "posted", MessageID: id, KeepAlive: keepAlive})
}

// postRelease handles a GitHub release webhook delivered to /api/post. Only a
// published release produces a post; any other action (created, edited,
// deleted, prereleased, unpublished, …) is acknowledged with 200 and no work is
// done. The seed is derived from the release metadata, and a short release-info
// header built from that metadata is prepended to the generated post after it
// passes the content-safety checker (constitution XVI). The request has already
// passed the HMAC gate, so the payload is authenticated — but it is still
// untrusted data (constitution XVII).
func (s *server) postRelease(w http.ResponseWriter, r *http.Request, body []byte) {
	ctx := r.Context()

	event, err := decodeRelease(body)
	if err != nil {
		s.logger.WarnContext(ctx, "server: rejecting release event", "err", err)
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if event.Action != releaseActionPublished {
		writeJSON(w, http.StatusOK, ackResponse{Status: "ok"})
		return
	}

	seed := event.seed()
	if seed == "" {
		s.logger.WarnContext(ctx, "server: release event has no name or tag")
		writeError(w, http.StatusBadRequest, "release has no name or tag")
		return
	}

	header := releaseHeader(event)
	if err := s.chk.Check(header); err != nil {
		s.fail(w, ctx, "release header filter", err)
		return
	}

	s.publish(w, ctx, seed, header, "")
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

// handleCron serves the Vercel cron trigger. It authenticates the request with
// the configured Bearer secret, keeps the Qdrant cluster alive with a cheap
// read, then publishes one post whose seed is picked by the UTC day-of-year. The
// keep-alive runs before the seed check so the cluster still gets activity when
// no seed is configured; a failed keep-alive is logged and does not stop the
// post. The request does no work until it is authenticated, and a post is never
// published twice.
func (s *server) handleCron(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if !s.cronAuthorized(r) {
		s.logger.WarnContext(r.Context(), "server: rejecting cron request", "path", r.URL.Path)
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	if s.pinger == nil {
		s.logger.WarnContext(r.Context(), "server: cron is not configured", "missing", "pinger")
		writeError(w, http.StatusServiceUnavailable, "cron is not configured")
		return
	}

	keepAlive := "ok"
	if err := s.pinger.Ping(r.Context()); err != nil {
		s.logger.WarnContext(r.Context(), "server: qdrant keep-alive failed", "err", err)
		keepAlive = "failed"
	}

	if len(s.seeds) == 0 {
		s.logger.WarnContext(r.Context(), "server: cron is not configured", "missing", "seeds")
		writeError(w, http.StatusServiceUnavailable, "cron is not configured")
		return
	}

	seed := s.seeds[s.now().UTC().YearDay()%len(s.seeds)]
	s.publish(w, r.Context(), seed, "", keepAlive)
}

// cronAuthorized reports whether the request carries the configured Bearer
// secret. The comparison is constant-time. An empty configured secret rejects
// every request, so the endpoint fails closed.
func (s *server) cronAuthorized(r *http.Request) bool {
	if s.cronSecret == "" {
		return false
	}
	provided := r.Header.Get(cronAuthHeader)
	want := cronAuthPrefix + s.cronSecret
	return subtle.ConstantTimeCompare([]byte(provided), []byte(want)) == 1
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

// postRequest is the JSON body of a generic /api/post request. A GitHub
// release-event payload is handled separately, selected by the X-GitHub-Event
// header (see postRelease).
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

// releasePayload is the subset of a GitHub release webhook payload the server
// reads. Unknown fields are ignored, so the payload can grow without breaking
// the handler. It is untrusted input (constitution XVII).
type releasePayload struct {
	// Action is the release action; only "published" produces a post.
	Action string `json:"action"`
	// Repository carries the full name of the repository.
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	// Release carries the release metadata used for the seed and the header.
	Release struct {
		TagName string `json:"tag_name"`
		Name    string `json:"name"`
		HTMLURL string `json:"html_url"`
	} `json:"release"`
}

// decodeRelease parses a GitHub release webhook body.
func decodeRelease(body []byte) (releasePayload, error) {
	var event releasePayload
	if err := json.Unmarshal(body, &event); err != nil {
		return releasePayload{}, fmt.Errorf("server: decode release event: %w", err)
	}
	return event, nil
}

// seed returns the post seed: the release name when non-blank, otherwise the
// tag name, trimmed. It returns "" when both are blank.
func (e releasePayload) seed() string {
	if name := strings.TrimSpace(e.Release.Name); name != "" {
		return name
	}
	return strings.TrimSpace(e.Release.TagName)
}

// releaseHeader renders the release-info header prepended to a release-event
// post. It is built from the release's structured metadata only — the
// repository full name, the release name and tag, and the html_url — never the
// release body/notes. Blank fields are omitted; the surviving lines are joined
// with newlines:
//
//	Release: <repository full_name>
//	<release name> (<tag_name>)
//	<release html_url>
//
// The name/tag line renders as "name (tag)", or as whichever of the two is
// present. The header alone is checked against the content-safety policy before
// it is published (constitution XVI); the generated sections are filtered
// inside the generator, so the combined text is covered by the two checks.
func releaseHeader(e releasePayload) string {
	var lines []string
	if fullName := strings.TrimSpace(e.Repository.FullName); fullName != "" {
		lines = append(lines, "Release: "+fullName)
	}
	if label := releaseLabel(e.Release.Name, e.Release.TagName); label != "" {
		lines = append(lines, label)
	}
	if url := strings.TrimSpace(e.Release.HTMLURL); url != "" {
		lines = append(lines, url)
	}
	return strings.Join(lines, "\n")
}

// releaseLabel combines the release name and tag into one line: "name (tag)",
// or just the one that is present. It returns "" when both are blank.
func releaseLabel(name, tag string) string {
	name = strings.TrimSpace(name)
	tag = strings.TrimSpace(tag)
	switch {
	case name != "" && tag != "":
		return name + " (" + tag + ")"
	case name != "":
		return name
	default:
		return tag
	}
}

// postResponse is the success body of /api/post.
type postResponse struct {
	Status    string `json:"status"`
	MessageID int    `json:"message_id"`
}

// cronResponse is the success body of /api/cron. KeepAlive reports whether the
// Qdrant keep-alive read succeeded; a failed keep-alive does not fail the post.
type cronResponse struct {
	Status    string `json:"status"`
	MessageID int    `json:"message_id"`
	KeepAlive string `json:"keep_alive"`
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
