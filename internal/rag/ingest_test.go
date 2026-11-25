package rag

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sevigo/goframe/schema"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// errBoom is a sentinel error injected into fake stores.
var errBoom = errors.New("boom")

func makeDocs(n int) []schema.Document {
	docs := make([]schema.Document, n)
	for i := range docs {
		docs[i] = schema.NewDocument("content", map[string]any{"chunk_index": i})
	}
	return docs
}

func TestHashString(t *testing.T) {
	a := hashString("hello")
	b := hashString("hello")
	if a != b {
		t.Errorf("hash not deterministic: %q vs %q", a, b)
	}
	if len(a) != 40 {
		t.Errorf("hash length = %d, want 40", len(a))
	}
	if a == hashString("world") {
		t.Error("different inputs produced the same hash")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectFilesSingleFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.md")
	writeFile(t, p, "hi")

	got, err := collectFiles([]string{p})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != p {
		t.Errorf("collectFiles = %#v, want [%s]", got, p)
	}
}

func TestCollectFilesUnsupported(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.docx")
	writeFile(t, p, "hi")

	if _, err := collectFiles([]string{p}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("err = %v, want unsupported", err)
	}
}

func TestCollectFilesMissing(t *testing.T) {
	if _, err := collectFiles([]string{filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Fatal("expected an error for a missing path")
	}
}

func TestCollectFilesWalksDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "a")
	writeFile(t, filepath.Join(dir, ".hidden.md"), "hidden")
	writeFile(t, filepath.Join(dir, "sub", "b.txt"), "b")
	writeFile(t, filepath.Join(dir, "skip.docx"), "docx")

	got, err := collectFiles([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, p := range got {
		names[filepath.Base(p)] = true
	}
	if !names["a.md"] || !names["b.txt"] {
		t.Errorf("missing supported files: %#v", got)
	}
	if names[".hidden.md"] || names["skip.docx"] {
		t.Errorf("collected files that should be skipped: %#v", got)
	}
}

func TestCollectFilesDedupes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.md")
	writeFile(t, p, "a")

	got, err := collectFiles([]string{p, p, dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Errorf("expected dedupe to one file, got %#v", got)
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

func setQdrantGlobals(t *testing.T, baseURL string) {
	t.Helper()
	prevURL, prevKey := qdrantBaseURL, qdrantAPIKey
	qdrantBaseURL, qdrantAPIKey = baseURL, ""
	t.Cleanup(func() { qdrantBaseURL, qdrantAPIKey = prevURL, prevKey })
}

func TestIngestPaths(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "# A\n\nsome content here.")
	writeFile(t, filepath.Join(dir, "b.md"), "# B\n\nmore content here.")

	srv, deletes := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     1,
		ChunkTokens:   64,
		OverlapTokens: 8,
	})
	if err != nil {
		t.Fatal(err)
	}

	docs := store.addedDocs()
	if len(docs) == 0 {
		t.Fatal("no documents were added")
	}
	for _, d := range docs {
		for _, key := range []string{"id", "source", "doc_type", "title", "chunk_index", "content_hash"} {
			if _, ok := d.Metadata[key]; !ok {
				t.Errorf("document missing metadata %q: %#v", key, d.Metadata)
			}
		}
		if d.Metadata["doc_type"] != "doc" {
			t.Errorf("doc_type = %v, want doc", d.Metadata["doc_type"])
		}
		if d.PageContent == "" {
			t.Error("empty chunk content")
		}
	}
	if got := atomic.LoadInt32(deletes); got != 2 {
		t.Errorf("delete requests = %d, want 2", got)
	}
}

func TestIngestPathsDocTypeOverride(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "content")

	srv, _ := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:       []string{dir},
		Collection:  "lib",
		DocType:     "book",
		Replace:     false,
		BatchSize:   8,
		ChunkTokens: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range store.addedDocs() {
		if d.Metadata["doc_type"] != "book" {
			t.Errorf("doc_type = %v, want book", d.Metadata["doc_type"])
		}
	}
}

func TestIngestPathsNoReplaceSkipsDelete(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "content")

	srv, deletes := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	if err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       false,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
	}); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(deletes); got != 0 {
		t.Errorf("delete requests = %d, want 0", got)
	}
}

func TestIngestPathsSkipsUnreadableAndEmpty(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "good.md"), "real content")
	writeFile(t, filepath.Join(dir, "bad.epub"), "not a zip") // extractFile fails
	writeFile(t, filepath.Join(dir, "empty.md"), "   ")       // no extractable text

	srv, _ := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	if err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
	}); err != nil {
		t.Fatal(err)
	}

	docs := store.addedDocs()
	if len(docs) == 0 {
		t.Fatal("expected the good file to be ingested")
	}
	for _, d := range docs {
		if !strings.HasSuffix(d.Metadata["source"].(string), "good.md") {
			t.Errorf("unexpected source ingested: %v", d.Metadata["source"])
		}
	}
}

func TestIngestPathsNoSupportedFiles(t *testing.T) {
	dir := t.TempDir() // empty
	srv, _ := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	if err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:      []string{dir},
		Collection: "lib",
	}); err != nil {
		t.Fatal(err)
	}
	if len(store.addedDocs()) != 0 {
		t.Error("expected no documents for an empty directory")
	}
}

func TestIngestPathsEnsureCollectionErrorAbortsBeforeDelete(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "content")

	srv, deletes := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{ensureErr: errBoom}
	err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
	})
	if err == nil || !strings.Contains(err.Error(), "prepare collection") {
		t.Fatalf("err = %v, want a collection-preparation error", err)
	}
	if got := atomic.LoadInt32(deletes); got != 0 {
		t.Errorf("delete requests = %d, want 0 before the guard passes", got)
	}
	if len(store.addedDocs()) != 0 {
		t.Error("no documents may be added when the guard fails")
	}
}

func TestIngestPathsStoreError(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "content")

	srv, _ := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{addErr: errBoom}
	err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       false,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
	})
	if err == nil || !strings.Contains(err.Error(), "index") {
		t.Fatalf("err = %v, want an index error", err)
	}
}

func TestAddDocumentsBatchedEmpty(t *testing.T) {
	store := &stubStore{}
	if err := addDocumentsBatched(t.Context(), store, discardLogger(), nil, 4); err != nil {
		t.Fatal(err)
	}
	if len(store.addedDocs()) != 0 {
		t.Error("expected no documents for empty input")
	}
}

func TestAddDocumentsBatchedDefaultBatch(t *testing.T) {
	store := &stubStore{}
	docs := makeDocs(5)

	if err := addDocumentsBatched(t.Context(), store, discardLogger(), docs, 0); err != nil {
		t.Fatal(err)
	}
	if got := len(store.addedDocs()); got != 5 {
		t.Errorf("added = %d, want 5", got)
	}
}

func TestAddDocumentsBatchedMultipleBatches(t *testing.T) {
	store := &stubStore{}
	docs := makeDocs(10)

	if err := addDocumentsBatched(t.Context(), store, discardLogger(), docs, 3); err != nil {
		t.Fatal(err)
	}
	if got := len(store.addedDocs()); got != 10 {
		t.Errorf("added = %d, want 10", got)
	}
}

func TestAddDocumentsBatchedError(t *testing.T) {
	store := &stubStore{addErr: errBoom}
	if err := addDocumentsBatched(t.Context(), store, discardLogger(), makeDocs(3), 2); err == nil {
		t.Fatal("expected the store error to propagate")
	}
}
