package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// --- chunk.go gaps ---------------------------------------------------------

func TestSplitSentencesPunctuationOnly(t *testing.T) {
	// No sentence characters to anchor on: the whole (non-blank) string is
	// returned as a single unit.
	if got := splitSentences("..."); len(got) != 1 || got[0] != "..." {
		t.Errorf("splitSentences(\"...\") = %#v, want [...]", got)
	}
}

func TestHardSplitWithSpaces(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	s := strings.TrimSpace(strings.Repeat("ab ", 40)) // 119 chars, spaces every 3rd char
	parts := hardSplit(s, 5, tok)                     // 20 chars per part
	if len(parts) < 2 {
		t.Fatalf("expected multiple parts, got %#v", parts)
	}
	for i, p := range parts {
		if len(p) > 20 {
			t.Errorf("part %d too wide: %d", i, len(p))
		}
	}
}

func TestHardSplitTinyRatio(t *testing.T) {
	tok := NewHeuristicTokenizer(0.1) // forces maxChars below 1, clamped to 1
	parts := hardSplit("abcdef", 5, tok)
	if len(parts) != 6 {
		t.Fatalf("expected 6 single-char parts, got %#v", parts)
	}
}

func TestSplitTextByTokensTinyRatio(t *testing.T) {
	tok := NewHeuristicTokenizer(0.1)
	got, err := tok.SplitTextByTokens(t.Context(), "m", "abc", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 parts, got %#v", got)
	}
}

// --- search.go gaps --------------------------------------------------------

func TestSearchSimilarValidation(t *testing.T) {
	store := &stubStore{}

	if _, err := searchSimilar(context.Background(), store, "", 5); err == nil {
		t.Error("expected an error for an empty query")
	}

	// A non-positive limit is normalised to the default of 5.
	if _, err := searchSimilar(context.Background(), store, "q", 0); err != nil {
		t.Fatal(err)
	}
	calls := store.calls()
	if len(calls) != 1 || calls[0].Limit != 5 {
		t.Errorf("limit = %d, want 5", calls[0].Limit)
	}
}

// --- vstore.go gaps --------------------------------------------------------

func TestNewVectorStore(t *testing.T) {
	prevLogger := slog.Default()
	slog.SetDefault(discardLogger())
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	embedder := NewLlamaCppEmbedder("http://127.0.0.1:1", "m", "")

	// A concrete host builds a store without contacting the server.
	store, err := NewVectorStore("lib", discardLogger(), embedder, url.URL{Scheme: "http", Host: "127.0.0.1:6334"}, "")
	if err != nil || store == nil {
		t.Fatalf("NewVectorStore = %v, %v", store, err)
	}

	// An empty host uses the client defaults.
	if store, err := NewVectorStore("lib", discardLogger(), embedder, url.URL{}, ""); err != nil || store == nil {
		t.Fatalf("NewVectorStore(default) = %v, %v", store, err)
	}
}

// --- ingest.go gaps --------------------------------------------------------

func TestIngestPathsDeleteFailureContinues(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.md"), "content to index")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError) // delete-by-source fails
	}))
	defer srv.Close()

	preserveQdrantGlobals(t)
	qdrantBaseURL = srv.URL
	qdrantAPIKey = ""

	store := &stubStore{}
	err := ingestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
	})
	if err != nil {
		t.Fatalf("a failed delete must not abort ingest: %v", err)
	}
	if len(store.addedDocs()) == 0 {
		t.Error("expected documents to be ingested despite the delete failure")
	}
}

func TestExtractEPUBMissingSpineFile(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", validContainerXML},
		{"OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Has Title</dc:title></metadata>
  <manifest><item id="real" href="gone.xhtml" media-type="application/xhtml+xml"/></manifest>
  <spine><itemref idref="real"/></spine>
</package>`},
	})
	doc, err := extractEPUB(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Has Title" {
		t.Errorf("title = %q, want Has Title", doc.Title)
	}
	if doc.Text != "" {
		t.Errorf("missing spine file must be skipped, got text %q", doc.Text)
	}
}

// --- main.go gaps ----------------------------------------------------------

func TestCmdIngestFlagError(t *testing.T) {
	captureOutput(t, func() {
		if err := cmdIngest(context.Background(), discardLogger(), nil, url.URL{}, []string{"--nope"}); err == nil {
			t.Error("expected a flag parsing error")
		}
	})
}

func TestCmdSearchFlagError(t *testing.T) {
	_, stderr := captureOutput(t, func() {
		if err := cmdSearch(context.Background(), nil, url.URL{}, []string{"--nope", "q"}); err == nil {
			t.Error("expected a flag parsing error")
		}
	})
	if !strings.Contains(stderr, "flag provided but not defined") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestCmdIngestStoreError(t *testing.T) {
	dir := t.TempDir()
	swapStore(t, nil, errBoom)

	err := cmdIngest(context.Background(), discardLogger(), nil, url.URL{Host: "127.0.0.1:6334"}, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "init qdrant store") {
		t.Fatalf("err = %v, want store init error", err)
	}
}

func TestMainFunction(t *testing.T) {
	origArgs := os.Args
	origEnv := os.Environ()
	defer func() {
		os.Args = origArgs
		os.Clearenv()
		for _, kv := range origEnv {
			if k, v, ok := strings.Cut(kv, "="); ok {
				_ = os.Setenv(k, v)
			}
		}
	}()

	// "help" takes the success path through run and returns without exiting;
	// main must not call os.Exit for it.
	os.Args = []string{"rag", "help"}
	out, _ := captureOutput(t, func() { main() })
	if !strings.Contains(out, "USAGE") {
		t.Errorf("main(help) stdout = %q, want usage", out)
	}
}

// TestMainExitsOnError re-execs the test binary so main's os.Exit(1) failure
// path can be exercised without terminating the test process.
func TestMainExitsOnError(t *testing.T) {
	if os.Getenv("RAG_MAIN_EXIT_HELPER") == "1" {
		_ = os.Setenv("QDRANT_HOST", "")
		os.Args = []string{"rag", "search", "q"}
		main()
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestMainExitsOnError")
	cmd.Env = append(os.Environ(), "RAG_MAIN_EXIT_HELPER=1")
	err := cmd.Run()
	if err == nil {
		t.Fatal("expected main to exit non-zero")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("exit = %v, want code 1", err)
	}
}

// TestAddDocumentsBatchedConcreteStore covers the *qdrant.Store fast path. The
// store is built with a nil embedder so AddDocumentsBatch fails fast, before
// any network I/O.
func TestAddDocumentsBatchedConcreteStore(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(discardLogger())
	t.Cleanup(func() { slog.SetDefault(prev) })

	store, err := NewVectorStore("lib", discardLogger(), nil, url.URL{Scheme: "http", Host: "127.0.0.1:6334"}, "")
	if err != nil {
		t.Fatalf("NewVectorStore: %v", err)
	}

	err = addDocumentsBatched(context.Background(), store, discardLogger(), makeDocs(2), 1)
	if err == nil {
		t.Fatal("expected an error from a store without an embedder")
	}
}

// --- chunk.go: oversized block inside chunkDocument ------------------------

func TestChunkDocumentOversizedBlock(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	// A single block far larger than the budget must go through splitOversized.
	text := strings.Repeat("word ", 200)
	chunks := chunkDocument(text, chunkOptions{MaxTokens: 10, OverlapTokens: 2}, tok)
	if len(chunks) < 2 {
		t.Fatalf("expected the block to be split, got %d chunks", len(chunks))
	}
}

// --- extract.go: OPF/FB2 error and empty-document paths --------------------

func TestExtractEPUBInvalidOPF(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", validContainerXML},
		{"OEBPS/content.opf", "<<<not xml"},
	})
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "parse opf") {
		t.Fatalf("err = %v, want parse opf", err)
	}
}

func TestExtractEPUBSkipsEmptySpineDocument(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", validContainerXML},
		{"OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>T</dc:title></metadata>
  <manifest><item id="c1" href="empty.xhtml" media-type="application/xhtml+xml"/></manifest>
  <spine><itemref idref="c1"/></spine>
</package>`},
		// Only a head/title: nothing survives to the text.
		{"OEBPS/empty.xhtml", `<html><head><title>only head</title></head><body></body></html>`},
	})
	doc, err := extractEPUB(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Text != "" {
		t.Errorf("empty document must be skipped, got %q", doc.Text)
	}
}

func TestExtractFB2MissingFile(t *testing.T) {
	if _, err := extractFB2(filepath.Join(t.TempDir(), "missing.fb2")); err == nil {
		t.Fatal("expected an error for a missing fb2 file")
	}
}

// --- ingest.go: collect error and author metadata --------------------------

func TestIngestPathsCollectFilesError(t *testing.T) {
	err := ingestPaths(context.Background(), &stubStore{}, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
		Paths:      []string{filepath.Join(t.TempDir(), "does-not-exist")},
		Collection: "lib",
	})
	if err == nil {
		t.Fatal("expected an error for a missing input path")
	}
}

func TestIngestPathsAuthorMetadata(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "book.fb2"), `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description><title-info>
    <book-title>Authored</book-title>
    <author><first-name>Ada</first-name><last-name>Lovelace</last-name></author>
  </title-info></description>
  <body><section><p>Content with an author.</p></section></body>
</FictionBook>`)

	srv, _ := newDeleteCounter(t)
	setQdrantGlobals(t, srv.URL)

	store := &stubStore{}
	if err := ingestPaths(context.Background(), store, discardLogger(), NewHeuristicTokenizer(4.0), ingestOptions{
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
		t.Fatal("no documents ingested")
	}
	if docs[0].Metadata["author"] != "Ada Lovelace" {
		t.Errorf("author = %v, want Ada Lovelace", docs[0].Metadata["author"])
	}
}

// --- main.go: unparsable QDRANT_HOST ---------------------------------------

func TestRunBadQdrantURL(t *testing.T) {
	be := newEmbedBackend(t, 4)
	t.Setenv("LLAMA_EMBED_URL", be.URL)
	// A raw "%zz" escape makes url.Parse fail after the scheme is prefixed.
	t.Setenv("QDRANT_HOST", "host/%zz")

	err := run(discardLogger(), []string{"search", "q"})
	if err == nil || !strings.Contains(err.Error(), "parse QDRANT_HOST") {
		t.Fatalf("err = %v, want parse QDRANT_HOST", err)
	}
}
