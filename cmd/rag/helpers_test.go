package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"

	"github.com/hIMEI29A/rag/internal/rag"
)

// stubStore is an in-memory rag.VectorStore used to exercise the CLI's ingest
// and search paths without a live Qdrant server. It is safe for concurrent use
// because the ingest pipeline fans out across goroutines.
//
// It mirrors the stub the internal/rag library tests use; the duplication is
// intentional because Go test helpers are package-private and no shared test
// package is introduced.
type stubStore struct {
	mu sync.Mutex

	added     []schema.Document
	addErr    error
	ensureErr error
	searchIn  []searchCall

	searchDocs []schema.Document
	searchErr  error
}

type searchCall struct {
	Query string
	Limit int
	Opts  []vectorstores.Option
}

var _ vectorstores.VectorStore = (*stubStore)(nil)
var _ rag.VectorStore = (*stubStore)(nil)

// EnsureCollection mirrors the production pre-flight check.
func (s *stubStore) EnsureCollection(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureErr
}

func (s *stubStore) AddDocuments(_ context.Context, docs []schema.Document, _ ...vectorstores.Option) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addErr != nil {
		return nil, s.addErr
	}
	s.added = append(s.added, docs...)
	ids := make([]string, len(docs))
	for i := range docs {
		ids[i] = "stub-id"
	}
	return ids, nil
}

func (s *stubStore) SimilaritySearch(_ context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]schema.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchIn = append(s.searchIn, searchCall{Query: query, Limit: numDocuments, Opts: opts})
	if s.searchErr != nil {
		return nil, s.searchErr
	}
	return s.searchDocs, nil
}

func (s *stubStore) SimilaritySearchBatch(_ context.Context, _ []string, _ int, _ ...vectorstores.Option) ([][]schema.Document, error) {
	return nil, nil
}

func (s *stubStore) SimilaritySearchWithScores(ctx context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]vectorstores.DocumentWithScore, error) {
	docs, err := s.SimilaritySearch(ctx, query, numDocuments, opts...)
	if err != nil {
		return nil, err
	}
	out := make([]vectorstores.DocumentWithScore, len(docs))
	for i, d := range docs {
		out[i] = vectorstores.DocumentWithScore{Document: d, Score: 1}
	}
	return out, nil
}

func (s *stubStore) ListCollections(_ context.Context) ([]string, error) { return nil, nil }

func (s *stubStore) DeleteCollection(_ context.Context, _ string) error { return nil }

func (s *stubStore) DeleteDocumentsByFilter(_ context.Context, _ map[string]any, _ ...vectorstores.Option) error {
	return nil
}

// addedDocs returns a copy of the documents recorded so far.
func (s *stubStore) addedDocs() []schema.Document {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]schema.Document, len(s.added))
	copy(out, s.added)
	return out
}

// calls returns a copy of the recorded search calls.
func (s *stubStore) calls() []searchCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]searchCall, len(s.searchIn))
	copy(out, s.searchIn)
	return out
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// errBoom is a sentinel error injected into fake stores.
var errBoom = errors.New("boom")

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newDeleteCounter returns a fake Qdrant REST endpoint that counts the
// delete-by-source requests it receives.
func newDeleteCounter(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

// swapStore replaces the package-level store constructor with a fixed result
// for the duration of a test.
func swapStore(t *testing.T, st rag.VectorStore, err error) {
	t.Helper()
	prev := openVectorStore
	openVectorStore = func(string, *slog.Logger, string, int, url.URL, string) (rag.VectorStore, error) {
		return st, err
	}
	t.Cleanup(func() { openVectorStore = prev })
}

// preserveQdrantGlobals restores the package-level Qdrant globals afterwards.
func preserveQdrantGlobals(t *testing.T) {
	t.Helper()
	prevURL, prevKey := qdrantBaseURL, qdrantAPIKey
	t.Cleanup(func() { qdrantBaseURL, qdrantAPIKey = prevURL, prevKey })
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	f()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// captureOutput captures both stdout and stderr, which is useful for commands
// that write flag usage to stderr.
func captureOutput(t *testing.T, f func()) (string, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	rOut, wOut, _ := os.Pipe()
	rErr, wErr, _ := os.Pipe()
	os.Stdout, os.Stderr = wOut, wErr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	f()
	_ = wOut.Close()
	_ = wErr.Close()
	bOut, _ := io.ReadAll(rOut)
	bErr, _ := io.ReadAll(rErr)
	return string(bOut), string(bErr)
}
