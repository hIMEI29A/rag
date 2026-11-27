// server_test.go exercises the HTTP layer of the publishing bot: the HMAC gate
// on both endpoints, the /api/post pipeline (seed -> retrieve -> generate ->
// publish) and its failure paths, and /api/webhook acknowledgement. Every
// collaborator is an in-memory stub, so the tests contact no live service
// (constitution II).
package server_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sevigo/goframe/schema"

	"github.com/hIMEI29A/rag/internal/generate"
	"github.com/hIMEI29A/rag/internal/retrieval"
	"github.com/hIMEI29A/rag/internal/server"
)

const (
	testSecret     = "[REDACTED:credential:0000728bf10c]"
	signatureField = "X-Hub-Signature-256"
	eventField     = "X-GitHub-Event"
	releaseEvent   = "release"
)

// samplePost is a fully rendered bilingual post the generator stub returns.
func samplePost() generate.Post {
	return generate.Post{Sections: []generate.Section{
		{Language: generate.LanguageEN, Text: "English body."},
		{Language: generate.LanguageRU, Text: "Русское тело."},
	}}
}

// sampleContext is one retrieved chunk, used to prove the context reaches the
// generator.
func sampleContext() []retrieval.Result {
	return []retrieval.Result{{
		Collection: "tech",
		Documents: []schema.Document{{
			PageContent: "a retrieved chunk",
			Metadata:    map[string]any{"source": "doc.md", "chunk_index": "1"},
		}},
	}}
}

// sign returns the GitHub-style signature header value for body under secret.
func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// stubRetriever is a scripted server.Retriever.
type stubRetriever struct {
	mu          sync.Mutex
	calls       int
	query       string
	collections []string
	results     []retrieval.Result
	err         error
}

func (s *stubRetriever) Retrieve(ctx context.Context, query string, collections []string) ([]retrieval.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	s.query = query
	s.collections = append([]string(nil), collections...)
	return s.results, s.err
}

func (s *stubRetriever) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// stubGenerator is a scripted server.Generator.
type stubGenerator struct {
	mu      sync.Mutex
	calls   int
	seed    string
	context []retrieval.Result
	post    generate.Post
	err     error
}

func (s *stubGenerator) Generate(ctx context.Context, seed string, context []retrieval.Result) (generate.Post, error) {
	if err := ctx.Err(); err != nil {
		return generate.Post{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	s.seed = seed
	s.context = context
	return s.post, s.err
}

func (s *stubGenerator) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// stubPublisher is a scripted server.Publisher.
type stubPublisher struct {
	mu    sync.Mutex
	calls int
	text  string
	id    int
	err   error
}

func (s *stubPublisher) SendMessage(ctx context.Context, text string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	s.text = text
	return s.id, s.err
}

func (s *stubPublisher) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// stubChecker is a scripted server.Checker. The zero value accepts every
// segment and records the texts it was asked to check.
type stubChecker struct {
	mu    sync.Mutex
	calls int
	texts []string
	err   error
}

func (s *stubChecker) Check(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	s.texts = append(s.texts, text)
	return s.err
}

func (s *stubChecker) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// last returns the text of the most recent Check call, or "" when none ran.
func (s *stubChecker) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.texts) == 0 {
		return ""
	}
	return s.texts[len(s.texts)-1]
}

// harness bundles the stubs and the handler under test.
type harness struct {
	gen *stubGenerator
	ret *stubRetriever
	pub *stubPublisher
	chk *stubChecker
	h   http.Handler
}

func newHarness(t *testing.T, secret string) *harness {
	t.Helper()

	h := &harness{
		gen: &stubGenerator{post: samplePost()},
		ret: &stubRetriever{results: sampleContext()},
		pub: &stubPublisher{id: 42},
		chk: &stubChecker{},
	}

	handler, err := server.New(secret, h.gen, h.ret, h.pub, h.chk,
		server.WithCollections("tech", "prose"))
	if err != nil {
		t.Fatalf("server.New() error = %v, want nil", err)
	}
	h.h = handler
	return h
}

// do sends one request with an optional signature header and returns the
// recorder.
func (h *harness) do(method, path, body, signature string) *httptest.ResponseRecorder {
	return h.doEvent(method, path, body, signature, "")
}

// doEvent sends one request with an optional signature and an optional
// X-GitHub-Event header and returns the recorder.
func (h *harness) doEvent(method, path, body, signature, event string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if signature != "" {
		req.Header.Set(signatureField, signature)
	}
	if event != "" {
		req.Header.Set(eventField, event)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec
}

// releaseBody renders a minimal GitHub release webhook payload.
func releaseBody(action, fullName, name, tag, url, notes string) string {
	return fmt.Sprintf(
		`{"action":%q,"repository":{"full_name":%q},"release":{"name":%q,"tag_name":%q,"html_url":%q,"body":%q}}`,
		action, fullName, name, tag, url, notes,
	)
}

// decodeError returns the "error" field of a JSON error response.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()

	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	return body.Error
}

func TestNewRejectsMissingDependencies(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{}
	ret := &stubRetriever{}
	pub := &stubPublisher{}
	chk := &stubChecker{}

	cases := []struct {
		name string
		opts []server.Option
		gen  server.Generator
		ret  server.Retriever
		pub  server.Publisher
		chk  server.Checker
	}{
		{name: "nil generator", gen: nil, ret: ret, pub: pub, chk: chk, opts: []server.Option{server.WithCollections("tech")}},
		{name: "nil retriever", gen: gen, ret: nil, pub: pub, chk: chk, opts: []server.Option{server.WithCollections("tech")}},
		{name: "nil publisher", gen: gen, ret: ret, pub: nil, chk: chk, opts: []server.Option{server.WithCollections("tech")}},
		{name: "nil checker", gen: gen, ret: ret, pub: pub, chk: nil, opts: []server.Option{server.WithCollections("tech")}},
		{name: "no collections", gen: gen, ret: ret, pub: pub, chk: chk},
		{name: "blank collection names", gen: gen, ret: ret, pub: pub, chk: chk, opts: []server.Option{server.WithCollections(" ", "")}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := server.New(testSecret, tc.gen, tc.ret, tc.pub, tc.chk, tc.opts...); err == nil {
				t.Fatal("server.New() error = nil, want a descriptive error")
			}
		})
	}
}

func TestPostHappyPath(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Status    string `json:"status"`
		MessageID int    `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	if resp.Status != "posted" {
		t.Errorf("status field = %q, want %q", resp.Status, "posted")
	}
	if resp.MessageID != 42 {
		t.Errorf("message_id = %d, want 42", resp.MessageID)
	}

	if got := h.pub.callCount(); got != 1 {
		t.Fatalf("publisher calls = %d, want 1", got)
	}
	if want := samplePost().Render(); h.pub.text != want {
		t.Errorf("published text = %q, want %q", h.pub.text, want)
	}
	if h.ret.query != "rivers" {
		t.Errorf("retriever query = %q, want %q", h.ret.query, "rivers")
	}
	if want := []string{"tech", "prose"}; strings.Join(h.ret.collections, ",") != strings.Join(want, ",") {
		t.Errorf("retriever collections = %v, want %v", h.ret.collections, want)
	}
	if h.gen.seed != "rivers" {
		t.Errorf("generator seed = %q, want %q", h.gen.seed, "rivers")
	}
	if len(h.gen.context) != 1 {
		t.Errorf("generator context = %#v, want the retrieved results", h.gen.context)
	}
}

func TestPostReleaseEventHappyPath(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)

	const (
		fullName = "hIMEI29A/rag"
		name     = "Foundations"
		tag      = "v1.0.0"
		url      = "https://github.com/hIMEI29A/rag/releases/tag/v1.0.0"
		notes    = "RELEASE-BODY-SENTINEL"
	)
	body := releaseBody("published", fullName, name, tag, url, notes)

	rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Status    string `json:"status"`
		MessageID int    `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	if resp.Status != "posted" {
		t.Errorf("status field = %q, want %q", resp.Status, "posted")
	}
	if resp.MessageID != 42 {
		t.Errorf("message_id = %d, want 42", resp.MessageID)
	}

	// The seed is the release name (the first non-blank of name and tag).
	if h.ret.query != name {
		t.Errorf("retriever query = %q, want %q", h.ret.query, name)
	}
	if h.gen.seed != name {
		t.Errorf("generator seed = %q, want %q", h.gen.seed, name)
	}

	// The published text is the release-info header, one blank line, then the
	// rendered post.
	header := "Release: " + fullName + "\n" + name + " (" + tag + ")\n" + url
	if want := header + "\n\n" + samplePost().Render(); h.pub.text != want {
		t.Errorf("published text = %q, want %q", h.pub.text, want)
	}
	if got := h.pub.callCount(); got != 1 {
		t.Errorf("publisher calls = %d, want 1 (never duplicated)", got)
	}

	// The header is built from structured metadata only: the release body is
	// never published.
	if strings.Contains(h.pub.text, notes) {
		t.Errorf("published text leaks the release body: %q", h.pub.text)
	}

	// The header is covered by the content-safety checker.
	if got := h.chk.callCount(); got != 1 {
		t.Fatalf("checker calls = %d, want 1", got)
	}
	if got := h.chk.last(); got != header {
		t.Errorf("checked text = %q, want the release header %q", got, header)
	}
}

func TestPostReleaseEventSeedFallsBackToTag(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := releaseBody("published", "owner/repo", "   ", "v2.0.0", "https://example.test/r", "")

	rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if h.gen.seed != "v2.0.0" {
		t.Errorf("generator seed = %q, want %q", h.gen.seed, "v2.0.0")
	}
	if h.ret.query != "v2.0.0" {
		t.Errorf("retriever query = %q, want %q", h.ret.query, "v2.0.0")
	}
}

func TestPostReleaseEventNonPublishedActionAcknowledged(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"created", "edited", "deleted", "prereleased", "unpublished"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, testSecret)
			body := releaseBody(action, "owner/repo", "Name", "v1.0.0", "https://example.test/r", "")

			rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
			}

			var resp struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
			}
			if resp.Status != "ok" {
				t.Errorf("status field = %q, want %q", resp.Status, "ok")
			}

			if got := h.ret.callCount(); got != 0 {
				t.Errorf("retriever calls = %d, want 0 (only a published release posts)", got)
			}
			if got := h.gen.callCount(); got != 0 {
				t.Errorf("generator calls = %d, want 0 (only a published release posts)", got)
			}
			if got := h.pub.callCount(); got != 0 {
				t.Errorf("publisher calls = %d, want 0 (only a published release posts)", got)
			}
		})
	}
}

func TestPostReleaseEventBlankNameAndTagRejected(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := releaseBody("published", "owner/repo", "   ", "   ", "https://example.test/r", "")

	rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if got := h.ret.callCount(); got != 0 {
		t.Errorf("retriever calls = %d, want 0", got)
	}
	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestPostReleaseEventHeaderFiltered(t *testing.T) {
	t.Parallel()

	const filterDetail = "filter: text contains a forbidden term"

	h := newHarness(t, testSecret)
	h.chk.err = errors.New(filterDetail)
	body := releaseBody("published", "owner/repo", "Name", "v1.0.0", "https://example.test/r", "")

	rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0 (a rejected header is never published)", got)
	}
	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0 (the header is checked first)", got)
	}
	if got := h.ret.callCount(); got != 0 {
		t.Errorf("retriever calls = %d, want 0 (the header is checked first)", got)
	}
	if strings.Contains(rec.Body.String(), filterDetail) {
		t.Errorf("error response leaks the filter detail: %q", rec.Body.String())
	}
}

func TestPostNonReleaseEventUsesGenericPath(t *testing.T) {
	t.Parallel()

	for _, event := range []string{"", "push", "issues"} {
		t.Run("event="+event, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, testSecret)
			body := `{"seed":"rivers"}`

			rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), event)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
			}
			if want := samplePost().Render(); h.pub.text != want {
				t.Errorf("published text = %q, want %q (no release header on the generic path)", h.pub.text, want)
			}
			if h.gen.seed != "rivers" {
				t.Errorf("generator seed = %q, want %q", h.gen.seed, "rivers")
			}
			if got := h.chk.callCount(); got != 0 {
				t.Errorf("checker calls = %d, want 0 (the generic path is unchanged)", got)
			}
		})
	}
}

func TestPostReleaseEventGatePrecedesParsing(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := `{"action":` // malformed on purpose

	// No signature: the HMAC gate rejects before the release payload is parsed.
	rec := h.doEvent(http.MethodPost, "/api/post", body, "", releaseEvent)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestPostReleaseEventMalformedBodyRejected(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := `{"action":`

	rec := h.doEvent(http.MethodPost, "/api/post", body, sign(testSecret, body), releaseEvent)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if got := h.ret.callCount(); got != 0 {
		t.Errorf("retriever calls = %d, want 0", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestHMACRejectsInvalidOrMissingSignature(t *testing.T) {
	t.Parallel()

	body := `{"seed":"rivers"}`

	cases := []struct {
		name      string
		signature string
	}{
		{name: "missing header", signature: ""},
		{name: "wrong digest", signature: sign("a-different-secret", body)},
		{name: "wrong scheme prefix", signature: "sha1=" + strings.TrimPrefix(sign(testSecret, body), "sha256=")},
		{name: "empty digest", signature: "sha256="},
		{name: "non-hex digest", signature: "sha256=zzzz"},
		{name: "raw digest without prefix", signature: strings.TrimPrefix(sign(testSecret, body), "sha256=")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, path := range []string{"/api/post", "/api/webhook"} {
				h := newHarness(t, testSecret)
				rec := h.do(http.MethodPost, path, body, tc.signature)

				if rec.Code != http.StatusUnauthorized {
					t.Errorf("%s status = %d, want %d", path, rec.Code, http.StatusUnauthorized)
				}
				if got := h.gen.callCount(); got != 0 {
					t.Errorf("%s generator calls = %d, want 0 (gate runs first)", path, got)
				}
				if got := h.ret.callCount(); got != 0 {
					t.Errorf("%s retriever calls = %d, want 0 (gate runs first)", path, got)
				}
				if got := h.pub.callCount(); got != 0 {
					t.Errorf("%s publisher calls = %d, want 0 (gate runs first)", path, got)
				}
			}
		})
	}
}

func TestHMACFailsClosedWithoutSecret(t *testing.T) {
	t.Parallel()

	body := `{"seed":"rivers"}`

	for _, path := range []string{"/api/post", "/api/webhook"} {
		h := newHarness(t, "")

		// A request signed with a non-empty secret must still be rejected when
		// the configured secret is blank.
		rec := h.do(http.MethodPost, path, body, sign(testSecret, body))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want %d (blank secret must fail closed)", path, rec.Code, http.StatusUnauthorized)
		}
		if got := h.pub.callCount(); got != 0 {
			t.Errorf("%s publisher calls = %d, want 0", path, got)
		}

		// And an unsigned request is rejected too.
		if rec := h.do(http.MethodPost, path, body, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s unsigned status = %d, want %d", path, rec.Code, http.StatusUnauthorized)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)

	for _, path := range []string{"/api/post", "/api/webhook"} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			rec := h.do(method, path, "", "")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s status = %d, want %d", method, path, rec.Code, http.StatusMethodNotAllowed)
			}
			if got := rec.Header().Get("Allow"); got != http.MethodPost {
				t.Errorf("%s %s Allow = %q, want %q", method, path, got, http.MethodPost)
			}
		}
	}

	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0", got)
	}
}

func TestWebhookHappyPathAcknowledges(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := `{"update_id":123}`

	rec := h.do(http.MethodPost, "/api/webhook", body, sign(testSecret, body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	if resp.Status != "ok" {
		t.Errorf("status field = %q, want %q", resp.Status, "ok")
	}

	// The webhook does no generation or publishing yet (B011).
	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestPostInvalidBodyRejectedBeforeWork(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{"seed":`},
		{name: "missing seed", body: `{}`},
		{name: "blank seed", body: `{"seed":"   "}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, testSecret)
			rec := h.do(http.MethodPost, "/api/post", tc.body, sign(testSecret, tc.body))

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if got := h.ret.callCount(); got != 0 {
				t.Errorf("retriever calls = %d, want 0", got)
			}
			if got := h.gen.callCount(); got != 0 {
				t.Errorf("generator calls = %d, want 0", got)
			}
			if got := h.pub.callCount(); got != 0 {
				t.Errorf("publisher calls = %d, want 0", got)
			}
		})
	}
}

func TestPostRetrieveFailureSkipsGenerationAndPublish(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	h.ret.err = errors.New("retrieval boom")
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0 (no generation after a retrieval failure)", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0 (nothing published)", got)
	}
}

func TestPostGenerateFailureSkipsPublish(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	h.gen.err = errors.New("generation boom")
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0 (no partial publish on a generation failure)", got)
	}
}

func TestPostPublishFailurePropagatesOnce(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	h.pub.err = errors.New("telegram boom")
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadGateway)
	}
	if got := h.pub.callCount(); got != 1 {
		t.Errorf("publisher calls = %d, want 1 (never retried, never duplicated)", got)
	}
}

func TestPostEmptyRenderIsNotPublished(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	h.gen.post = generate.Post{}
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code < http.StatusBadRequest {
		t.Errorf("status = %d, want an error status", rec.Code)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0 (an empty post is never published)", got)
	}
}

func TestPostBodyTooLargeRejected(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)
	body := `{"seed":"` + strings.Repeat("a", server.MaxBodyBytes+1) + `"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	if got := h.ret.callCount(); got != 0 {
		t.Errorf("retriever calls = %d, want 0", got)
	}
}

func TestErrorsDoNotLeakSecretOrInternalDetail(t *testing.T) {
	t.Parallel()

	const internalDetail = "internal-detail-sentinel"

	h := newHarness(t, testSecret)
	h.gen.err = errors.New(internalDetail)
	body := `{"seed":"rivers"}`

	rec := h.do(http.MethodPost, "/api/post", body, sign(testSecret, body))
	resp := rec.Body.String()

	if strings.Contains(resp, testSecret) {
		t.Errorf("error response leaks the shared secret: %q", resp)
	}
	if strings.Contains(resp, internalDetail) {
		t.Errorf("error response leaks an internal error detail: %q", resp)
	}
	if decodeError(t, rec) == "" {
		t.Error("error response carries no error message")
	}
}

func TestUnauthorizedTakesPrecedenceOverBodyValidation(t *testing.T) {
	t.Parallel()

	h := newHarness(t, testSecret)

	// A malformed body with no signature must be rejected as unauthorized, not
	// as a bad request: the gate runs before the body is parsed.
	rec := h.do(http.MethodPost, "/api/post", `{"seed":`, "")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

// stubPinger is a scripted server.Pinger.
type stubPinger struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (s *stubPinger) Ping(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	return s.err
}

func (s *stubPinger) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// cronHarness bundles the stubs and the handler for the cron endpoint.
type cronHarness struct {
	gen  *stubGenerator
	ret  *stubRetriever
	pub  *stubPublisher
	chk  *stubChecker
	ping *stubPinger
	h    http.Handler
}

// newCronHarness builds a handler with the cron options applied. A nil pinger
// leaves the cron endpoint unconfigured; a nil clock leaves the default clock.
func newCronHarness(t *testing.T, secret, cronSecret string, seeds []string, pinger *stubPinger, now func() time.Time) *cronHarness {
	t.Helper()
	return newCronHarnessWithLogger(t, secret, cronSecret, seeds, pinger, now, nil)
}

// newCronHarnessWithLogger is newCronHarness with an explicit logger, so a test
// can capture the server's diagnostics; a nil logger leaves the server default.
func newCronHarnessWithLogger(t *testing.T, secret, cronSecret string, seeds []string, pinger *stubPinger, now func() time.Time, logger *slog.Logger) *cronHarness {
	t.Helper()

	h := &cronHarness{
		gen:  &stubGenerator{post: samplePost()},
		ret:  &stubRetriever{results: sampleContext()},
		pub:  &stubPublisher{id: 42},
		chk:  &stubChecker{},
		ping: pinger,
	}

	opts := []server.Option{
		server.WithCollections("tech", "prose"),
		server.WithCronSecret(cronSecret),
		server.WithCronSeeds(seeds...),
	}
	if logger != nil {
		opts = append(opts, server.WithLogger(logger))
	}
	if pinger != nil {
		opts = append(opts, server.WithPinger(pinger))
	}
	if now != nil {
		opts = append(opts, server.WithClock(now))
	}

	handler, err := server.New(secret, h.gen, h.ret, h.pub, h.chk, opts...)
	if err != nil {
		t.Fatalf("server.New() error = %v, want nil", err)
	}
	h.h = handler
	return h
}

// doCron sends one request to /api/cron with an optional Authorization header
// and returns the recorder.
func (h *cronHarness) doCron(method, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/cron", nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec
}

func TestNewRejectsNilPinger(t *testing.T) {
	t.Parallel()

	gen := &stubGenerator{}
	ret := &stubRetriever{}
	pub := &stubPublisher{}
	chk := &stubChecker{}

	if _, err := server.New(testSecret, gen, ret, pub, chk,
		server.WithCollections("tech"),
		server.WithPinger(nil),
	); err == nil {
		t.Fatal("server.New() error = nil, want an error for a nil pinger")
	}
}

func TestCronHappyPath(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)
	// 2026-01-01 is UTC day-of-year 1; 1 % 2 == 1, so the second seed is used.
	clock := func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) }

	h := newCronHarness(t, hmacSecret, cronSecret, []string{"rivers", "mountains"}, &stubPinger{}, clock)

	rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Status    string `json:"status"`
		MessageID int    `json:"message_id"`
		KeepAlive string `json:"keep_alive"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	if resp.Status != "posted" {
		t.Errorf("status field = %q, want %q", resp.Status, "posted")
	}
	if resp.MessageID != 42 {
		t.Errorf("message_id = %d, want 42", resp.MessageID)
	}
	if resp.KeepAlive != "ok" {
		t.Errorf("keep_alive = %q, want %q", resp.KeepAlive, "ok")
	}

	if got := h.ping.callCount(); got != 1 {
		t.Errorf("pinger calls = %d, want 1", got)
	}
	if got := h.pub.callCount(); got != 1 {
		t.Fatalf("publisher calls = %d, want 1", got)
	}
	if h.ret.query != "mountains" {
		t.Errorf("retriever query = %q, want %q (day-of-year rotated seed)", h.ret.query, "mountains")
	}
	if h.gen.seed != "mountains" {
		t.Errorf("generator seed = %q, want %q", h.gen.seed, "mountains")
	}
}

func TestCronRejectsUnauthorized(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	cases := []struct {
		name          string
		configured    string
		authorization string
	}{
		{name: "missing header", configured: cronSecret, authorization: ""},
		{name: "wrong secret", configured: cronSecret, authorization: "Bearer wrong"},
		{name: "missing bearer prefix", configured: cronSecret, authorization: cronSecret},
		{name: "empty configured secret", configured: "", authorization: "Bearer " + cronSecret},
		{name: "blank configured secret", configured: "   ", authorization: "Bearer " + cronSecret},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newCronHarness(t, hmacSecret, tc.configured, []string{"rivers"}, &stubPinger{}, nil)

			rec := h.doCron(http.MethodGet, tc.authorization)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusUnauthorized, rec.Body.String())
			}
			if got := h.ping.callCount(); got != 0 {
				t.Errorf("pinger calls = %d, want 0 (auth precedes work)", got)
			}
			if got := h.ret.callCount(); got != 0 {
				t.Errorf("retriever calls = %d, want 0 (auth precedes work)", got)
			}
			if got := h.gen.callCount(); got != 0 {
				t.Errorf("generator calls = %d, want 0 (auth precedes work)", got)
			}
			if got := h.pub.callCount(); got != 0 {
				t.Errorf("publisher calls = %d, want 0 (auth precedes work)", got)
			}
		})
	}
}

func TestCronMethodNotAllowed(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	h := newCronHarness(t, hmacSecret, cronSecret, []string{"rivers"}, &stubPinger{}, nil)

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := h.doCron(method, "Bearer "+cronSecret)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s status = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
		}
		if got := rec.Header().Get("Allow"); got != http.MethodGet {
			t.Errorf("%s Allow = %q, want %q", method, got, http.MethodGet)
		}
	}
	if got := h.ping.callCount(); got != 0 {
		t.Errorf("pinger calls = %d, want 0", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestCronKeepAliveFailureStillPublishes(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	ping := &stubPinger{err: errors.New("qdrant down")}
	h := newCronHarness(t, hmacSecret, cronSecret, []string{"rivers"}, ping, nil)

	rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var resp struct {
		Status    string `json:"status"`
		KeepAlive string `json:"keep_alive"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response body %q is not JSON: %v", rec.Body.String(), err)
	}
	if resp.Status != "posted" {
		t.Errorf("status field = %q, want %q", resp.Status, "posted")
	}
	if resp.KeepAlive != "failed" {
		t.Errorf("keep_alive = %q, want %q", resp.KeepAlive, "failed")
	}
	if got := h.ret.callCount(); got != 1 {
		t.Errorf("retriever calls = %d, want 1 (a failed keep-alive is non-fatal)", got)
	}
	if got := h.gen.callCount(); got != 1 {
		t.Errorf("generator calls = %d, want 1 (a failed keep-alive is non-fatal)", got)
	}
	if got := h.pub.callCount(); got != 1 {
		t.Errorf("publisher calls = %d, want 1 (a failed keep-alive is non-fatal)", got)
	}
}

func TestCronNoPinger(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	h := newCronHarness(t, hmacSecret, cronSecret, []string{"rivers"}, nil, nil)

	rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}
	if got := decodeError(t, rec); got != "cron is not configured" {
		t.Errorf("error = %q, want %q", got, "cron is not configured")
	}
	if got := h.ret.callCount(); got != 0 {
		t.Errorf("retriever calls = %d, want 0", got)
	}
	if got := h.gen.callCount(); got != 0 {
		t.Errorf("generator calls = %d, want 0", got)
	}
	if got := h.pub.callCount(); got != 0 {
		t.Errorf("publisher calls = %d, want 0", got)
	}
}

func TestCronNoSeeds(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	for _, seeds := range [][]string{nil, {"  ", ""}} {
		ping := &stubPinger{}
		h := newCronHarness(t, hmacSecret, cronSecret, seeds, ping, nil)

		rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("seeds %v: status = %d, want %d (body %q)", seeds, rec.Code, http.StatusServiceUnavailable, rec.Body.String())
		}
		if got := ping.callCount(); got != 1 {
			t.Errorf("seeds %v: pinger calls = %d, want 1 (keep-alive runs before the seed check)", seeds, got)
		}
		if got := h.ret.callCount(); got != 0 {
			t.Errorf("seeds %v: retriever calls = %d, want 0", seeds, got)
		}
		if got := h.gen.callCount(); got != 0 {
			t.Errorf("seeds %v: generator calls = %d, want 0", seeds, got)
		}
		if got := h.pub.callCount(); got != 0 {
			t.Errorf("seeds %v: publisher calls = %d, want 0", seeds, got)
		}
	}
}

// capturedRecord is one log entry: its level, message and stringified attrs.
type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

// captureHandler is a slog.Handler that records every entry in memory, so a test
// can assert on the server's diagnostics without touching stderr.
type captureHandler struct {
	mu      sync.Mutex
	records []capturedRecord
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	rec := capturedRecord{level: r.Level, msg: r.Message, attrs: make(map[string]string, r.NumAttrs())}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.String()
		return true
	})

	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, rec)
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

// find returns the first captured record whose message equals msg.
func (h *captureHandler) find(msg string) (capturedRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rec := range h.records {
		if rec.msg == msg {
			return rec, true
		}
	}
	return capturedRecord{}, false
}

func TestCronNoPingerLogsMissingPinger(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	capture := &captureHandler{}
	h := newCronHarnessWithLogger(t, hmacSecret, cronSecret, []string{"rivers"}, nil, nil, slog.New(capture))

	rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}

	entry, ok := capture.find("server: cron is not configured")
	if !ok {
		t.Fatal("no \"server: cron is not configured\" log entry captured for the no-pinger path")
	}
	if entry.level != slog.LevelWarn {
		t.Errorf("level = %v, want %v", entry.level, slog.LevelWarn)
	}
	if got := entry.attrs["missing"]; got != "pinger" {
		t.Errorf("missing = %q, want %q", got, "pinger")
	}
}

func TestCronNoSeedsLogsMissingSeeds(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)

	capture := &captureHandler{}
	h := newCronHarnessWithLogger(t, hmacSecret, cronSecret, nil, &stubPinger{}, nil, slog.New(capture))

	rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusServiceUnavailable, rec.Body.String())
	}

	entry, ok := capture.find("server: cron is not configured")
	if !ok {
		t.Fatal("no \"server: cron is not configured\" log entry captured for the no-seeds path")
	}
	if entry.level != slog.LevelWarn {
		t.Errorf("level = %v, want %v", entry.level, slog.LevelWarn)
	}
	if got := entry.attrs["missing"]; got != "seeds" {
		t.Errorf("missing = %q, want %q", got, "seeds")
	}
}

func TestCronSeedRotation(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)
	seeds := []string{"alpha", "beta", "gamma"}

	// YearDay 1, 2, 3 and 4 map to indices 1, 2, 0 and 1.
	cases := []struct {
		day  time.Time
		want string
	}{
		{day: time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC), want: "beta"},
		{day: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), want: "gamma"},
		{day: time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC), want: "alpha"},
		{day: time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC), want: "beta"},
	}

	for _, tc := range cases {
		t.Run(tc.day.Format("2006-01-02"), func(t *testing.T) {
			t.Parallel()

			day := tc.day
			h := newCronHarness(t, hmacSecret, cronSecret, seeds, &stubPinger{}, func() time.Time { return day })

			rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
			}
			if h.gen.seed != tc.want {
				t.Errorf("generator seed = %q, want %q", h.gen.seed, tc.want)
			}
		})
	}
}

func TestCronSeedDeterministicPerDay(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret = "hmac-secret"
		cronSecret = "cron-secret"
	)
	day := time.Date(2026, 3, 15, 6, 0, 0, 0, time.UTC)

	h := newCronHarness(t, hmacSecret, cronSecret, []string{"alpha", "beta"}, &stubPinger{}, func() time.Time { return day })

	first := ""
	for i := 0; i < 2; i++ {
		rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d: status = %d, want %d", i, rec.Code, http.StatusOK)
		}
		if i == 0 {
			first = h.gen.seed
			continue
		}
		if h.gen.seed != first {
			t.Errorf("seed changed within the same UTC day: %q then %q", first, h.gen.seed)
		}
	}
}

func TestCronPipelineFailure(t *testing.T) {
	t.Parallel()

	const (
		hmacSecret     = "hmac-secret"
		cronSecret     = "cron-secret"
		internalDetail = "cron-internal-detail"
	)

	cases := []struct {
		name          string
		mutate        func(*cronHarness)
		wantPublishes int
	}{
		{name: "retrieve failure", mutate: func(h *cronHarness) { h.ret.err = errors.New(internalDetail) }, wantPublishes: 0},
		{name: "generate failure", mutate: func(h *cronHarness) { h.gen.err = errors.New(internalDetail) }, wantPublishes: 0},
		{name: "publish failure", mutate: func(h *cronHarness) { h.pub.err = errors.New(internalDetail) }, wantPublishes: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newCronHarness(t, hmacSecret, cronSecret, []string{"rivers"}, &stubPinger{}, nil)
			tc.mutate(h)

			rec := h.doCron(http.MethodGet, "Bearer "+cronSecret)
			if rec.Code != http.StatusBadGateway {
				t.Errorf("status = %d, want %d (body %q)", rec.Code, http.StatusBadGateway, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), internalDetail) {
				t.Errorf("error response leaks an internal detail: %q", rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), cronSecret) {
				t.Errorf("error response leaks the cron secret: %q", rec.Body.String())
			}
			if got := h.pub.callCount(); got != tc.wantPublishes {
				t.Errorf("publisher calls = %d, want %d (no partial/duplicate post)", got, tc.wantPublishes)
			}
		})
	}
}
