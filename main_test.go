package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sevigo/goframe/embeddings"
	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// swapStore replaces the package-level store constructor with a fixed result
// for the duration of a test.
func swapStore(t *testing.T, st vectorstores.VectorStore, err error) {
	t.Helper()
	prev := openVectorStore
	openVectorStore = func(string, *slog.Logger, embeddings.Embedder, url.URL, string) (vectorstores.VectorStore, error) {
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

func TestNormalizeQdrantURL(t *testing.T) {
	cases := map[string]string{
		"":               "",
		"   ":            "",
		"host:6334":      "https://host:6334",
		"http://h:6334/": "http://h:6334",
		"https://cloud/": "https://cloud",
		"http://h:6334":  "http://h:6334",
	}
	for in, want := range cases {
		if got := normalizeQdrantURL(in); got != want {
			t.Errorf("normalizeQdrantURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetenvDefault(t *testing.T) {
	t.Setenv("RAG_TEST_ENV", "")
	if got := getenvDefault("RAG_TEST_ENV", "fallback"); got != "fallback" {
		t.Errorf("empty value = %q, want fallback", got)
	}
	t.Setenv("RAG_TEST_ENV", "  value  ")
	if got := getenvDefault("RAG_TEST_ENV", "fallback"); got != "value" {
		t.Errorf("set value = %q, want value", got)
	}
}

func TestEnvInt(t *testing.T) {
	t.Setenv("RAG_TEST_INT", "")
	if got := envInt("RAG_TEST_INT", 7); got != 7 {
		t.Errorf("empty = %d, want 7", got)
	}
	t.Setenv("RAG_TEST_INT", "not-a-number")
	if got := envInt("RAG_TEST_INT", 7); got != 7 {
		t.Errorf("invalid = %d, want 7", got)
	}
	t.Setenv("RAG_TEST_INT", "42")
	if got := envInt("RAG_TEST_INT", 7); got != 42 {
		t.Errorf("valid = %d, want 42", got)
	}
}

func TestDefaultCollectionName(t *testing.T) {
	t.Setenv("QDRANT_COLLECTION", "")
	if got := defaultCollectionName(); got != "library" {
		t.Errorf("default = %q, want library", got)
	}
	t.Setenv("QDRANT_COLLECTION", "my-coll")
	if got := defaultCollectionName(); got != "my-coll" {
		t.Errorf("override = %q, want my-coll", got)
	}
}

func TestWantsHelp(t *testing.T) {
	if wantsHelp([]string{"ingest", "./x"}) {
		t.Error("unexpected help")
	}
	for _, args := range [][]string{{"-h"}, {"--help"}, {"x", "-h"}} {
		if !wantsHelp(args) {
			t.Errorf("wantsHelp(%v) = false", args)
		}
	}
}

func TestIgnoreErrHelp(t *testing.T) {
	if err := ignoreErrHelp(flag.ErrHelp); err != nil {
		t.Errorf("ErrHelp should become nil, got %v", err)
	}
	other := errBoom
	if err := ignoreErrHelp(other); err != other {
		t.Errorf("non-help error should pass through, got %v", err)
	}
}

func TestResultHeader(t *testing.T) {
	doc := schema.NewDocument("body", map[string]any{
		"source":      "a.md",
		"title":       "A",
		"doc_type":    "doc",
		"chunk_index": 2,
	})
	got := resultHeader(doc)
	want := "source: a.md | title: A | doc_type: doc | chunk_index: 2"
	if got != want {
		t.Errorf("resultHeader = %q, want %q", got, want)
	}
	if got := resultHeader(schema.NewDocument("x", nil)); got != "" {
		t.Errorf("empty metadata header = %q, want empty", got)
	}
}

func TestNewIngestFlags(t *testing.T) {
	t.Setenv("CHUNK_TOKENS", "128")
	t.Setenv("CHUNK_OVERLAP_TOKENS", "16")
	t.Setenv("QDRANT_COLLECTION", "coll")

	fs, f := newIngestFlags()
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if *f.collection != "coll" {
		t.Errorf("collection = %q, want coll", *f.collection)
	}
	if *f.chunkTokens != 128 || *f.overlap != 16 {
		t.Errorf("chunk tokens = %d/%d, want 128/16", *f.chunkTokens, *f.overlap)
	}
	if !*f.replace || *f.batchSize != 32 || *f.docType != "" {
		t.Errorf("unexpected defaults: %+v", f)
	}

	// Explicit flags override the environment.
	fs2, f2 := newIngestFlags()
	if err := fs2.Parse([]string{"--doc-type", "book", "--chunk-tokens", "999", "./x"}); err != nil {
		t.Fatal(err)
	}
	if *f2.docType != "book" || *f2.chunkTokens != 999 {
		t.Errorf("flags not applied: %+v", f2)
	}
	if got := fs2.Args(); len(got) != 1 || got[0] != "./x" {
		t.Errorf("args = %v", got)
	}
}

func TestNewSearchFlags(t *testing.T) {
	t.Setenv("QDRANT_COLLECTION", "")
	fs, f := newSearchFlags()
	if err := fs.Parse([]string{"--limit", "9", "hello", "world"}); err != nil {
		t.Fatal(err)
	}
	if *f.limit != 9 {
		t.Errorf("limit = %d, want 9", *f.limit)
	}
	if *f.collection != "library" {
		t.Errorf("collection = %q, want library", *f.collection)
	}
	if got := fs.Args(); len(got) != 2 {
		t.Errorf("args = %v", got)
	}
}

func TestUsage(t *testing.T) {
	out := captureStdout(t, func() {
		if err := usage(); err != nil {
			t.Errorf("usage returned error: %v", err)
		}
	})
	if !strings.Contains(out, "USAGE") || !strings.Contains(out, "rag ingest") {
		t.Errorf("usage text incomplete: %q", out)
	}
}

func TestRunNoArgsAndHelp(t *testing.T) {
	logger := discardLogger()
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		out := captureStdout(t, func() {
			if err := run(logger, args); err != nil {
				t.Errorf("run(%v) = %v, want nil", args, err)
			}
		})
		if !strings.Contains(out, "USAGE") {
			t.Errorf("run(%v) output = %q, want usage", args, out)
		}
	}
}

func TestRunSubcommandHelpWithoutBackend(t *testing.T) {
	t.Setenv("QDRANT_HOST", "")
	logger := discardLogger()
	for _, args := range [][]string{{"ingest", "-h"}, {"search", "--help"}} {
		var err error
		_, stderr := captureOutput(t, func() { err = run(logger, args) })
		if err != nil {
			t.Errorf("run(%v) = %v, want nil", args, err)
		}
		if !strings.Contains(stderr, "Usage of "+args[0]) {
			t.Errorf("run(%v) stderr = %q, want flag usage", args, stderr)
		}
	}
}

func TestRunMissingQdrantHost(t *testing.T) {
	t.Setenv("QDRANT_HOST", "")
	err := run(discardLogger(), []string{"search", "hello"})
	if err == nil || !strings.Contains(err.Error(), "QDRANT_HOST is required") {
		t.Fatalf("err = %v, want QDRANT_HOST required", err)
	}
}

func TestRunUnknownCommand(t *testing.T) {
	be := newEmbedBackend(t, 4)
	t.Setenv("QDRANT_HOST", "http://127.0.0.1:6334")
	t.Setenv("LLAMA_EMBED_URL", be.URL)

	var err error
	captureOutput(t, func() { err = run(discardLogger(), []string{"bogus"}) })
	if err != nil {
		t.Fatalf("run(bogus) = %v, want nil", err)
	}
}

func TestRunEmbedBackendNotReady(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()

	t.Setenv("QDRANT_HOST", "http://127.0.0.1:6334")
	t.Setenv("LLAMA_EMBED_URL", srv.URL)

	err := run(discardLogger(), []string{"search", "hello"})
	if err == nil || !strings.Contains(err.Error(), "embedding backend not ready") {
		t.Fatalf("err = %v, want backend not ready", err)
	}
}

func TestRunIngestEndToEnd(t *testing.T) {
	be := newEmbedBackend(t, 4)
	qdrant, _ := newDeleteCounter(t)
	preserveQdrantGlobals(t)
	store := &stubStore{}
	swapStore(t, store, nil)

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "note.md"), "# Note\n\nSome searchable content.")

	t.Setenv("QDRANT_HOST", qdrant.URL)
	t.Setenv("LLAMA_EMBED_URL", be.URL)

	if err := run(discardLogger(), []string{"ingest", dir}); err != nil {
		t.Fatal(err)
	}
	if len(store.addedDocs()) == 0 {
		t.Fatal("expected documents to be ingested")
	}
}

func TestRunSearchEndToEnd(t *testing.T) {
	be := newEmbedBackend(t, 4)
	store := &stubStore{searchDocs: []schema.Document{
		schema.NewDocument("hit content", map[string]any{"source": "a.md", "doc_type": "doc"}),
	}}
	swapStore(t, store, nil)

	t.Setenv("QDRANT_HOST", "http://127.0.0.1:6334")
	t.Setenv("LLAMA_EMBED_URL", be.URL)

	var err error
	out := captureStdout(t, func() { err = run(discardLogger(), []string{"search", "hello", "world"}) })
	if err != nil {
		t.Fatal(err)
	}
	calls := store.calls()
	if len(calls) != 1 {
		t.Fatalf("search calls = %d, want 1", len(calls))
	}
	if calls[0].Query != "hello world" {
		t.Errorf("query = %q, want %q", calls[0].Query, "hello world")
	}
	if !strings.Contains(out, "--- result 1 ---") || !strings.Contains(out, "hit content") {
		t.Errorf("output missing result: %q", out)
	}
}

func TestRunSearchDocTypeFilter(t *testing.T) {
	be := newEmbedBackend(t, 4)
	store := &stubStore{}
	swapStore(t, store, nil)

	t.Setenv("QDRANT_HOST", "http://127.0.0.1:6334")
	t.Setenv("LLAMA_EMBED_URL", be.URL)

	captureStdout(t, func() {
		if err := run(discardLogger(), []string{"search", "--doc-type", "book", "q"}); err != nil {
			t.Fatal(err)
		}
	})
	calls := store.calls()
	if len(calls) != 1 {
		t.Fatalf("search calls = %d", len(calls))
	}
	opts := vectorstores.ParseOptions(calls[0].Opts...)
	if opts.Filters["doc_type"] != "book" {
		t.Errorf("filter = %#v, want doc_type=book", opts.Filters)
	}
}

func TestRunStoreInitErrors(t *testing.T) {
	be := newEmbedBackend(t, 4)
	t.Setenv("QDRANT_HOST", "http://127.0.0.1:6334")
	t.Setenv("LLAMA_EMBED_URL", be.URL)

	swapStore(t, nil, errBoom)

	if err := run(discardLogger(), []string{"search", "q"}); err == nil || !strings.Contains(err.Error(), "init qdrant store") {
		t.Errorf("search store error = %v", err)
	}
}

func TestCmdIngestNoPaths(t *testing.T) {
	err := cmdIngest(context.Background(), discardLogger(), nil, url.URL{}, nil)
	if err == nil || !strings.Contains(err.Error(), "usage: rag ingest") {
		t.Fatalf("err = %v, want usage", err)
	}
}

func TestCmdSearchEmptyQuery(t *testing.T) {
	err := cmdSearch(context.Background(), nil, url.URL{}, nil)
	if err == nil || !strings.Contains(err.Error(), "usage: rag search") {
		t.Fatalf("err = %v, want usage", err)
	}
}

func TestCmdSearchSearchError(t *testing.T) {
	be := newEmbedBackend(t, 4)
	store := &stubStore{searchErr: errBoom}
	swapStore(t, store, nil)
	t.Setenv("QDRANT_HOST", "")

	embedder := NewLlamaCppEmbedder(be.URL, "m", "")
	err := cmdSearch(context.Background(), embedder, url.URL{Host: "127.0.0.1:6334"}, []string{"q"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want boom", err)
	}
}
