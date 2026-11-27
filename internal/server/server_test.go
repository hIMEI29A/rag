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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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
