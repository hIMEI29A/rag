package rag

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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

	if _, err := SearchSimilar(context.Background(), store, "", 5); err == nil {
		t.Error("expected an error for an empty query")
	}

	// A non-positive limit is normalised to the default of 5.
	if _, err := SearchSimilar(context.Background(), store, "q", 0); err != nil {
		t.Fatal(err)
	}
	calls := store.calls()
	if len(calls) != 1 || calls[0].Limit != 5 {
		t.Errorf("limit = %d, want 5", calls[0].Limit)
	}
}

// --- vstore.go gaps --------------------------------------------------------

func TestNewVectorStore(t *testing.T) {
	store, err := NewVectorStore("lib", discardLogger(), DefaultEmbedModel, DefaultEmbedDim, url.URL{Scheme: "http", Host: "127.0.0.1:6333"}, "key")
	if err != nil || store == nil {
		t.Fatalf("NewVectorStore = %v, %v", store, err)
	}
	if _, ok := store.(*CloudStore); !ok {
		t.Errorf("NewVectorStore returned %T, want *CloudStore", store)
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

	store := &stubStore{}
	err := IngestPaths(t.Context(), store, discardLogger(), NewHeuristicTokenizer(4.0), IngestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
		QdrantBaseURL: srv.URL,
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
	err := IngestPaths(context.Background(), &stubStore{}, discardLogger(), NewHeuristicTokenizer(4.0), IngestOptions{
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

	store := &stubStore{}
	if err := IngestPaths(context.Background(), store, discardLogger(), NewHeuristicTokenizer(4.0), IngestOptions{
		Paths:         []string{dir},
		Collection:    "lib",
		Replace:       true,
		BatchSize:     8,
		ChunkTokens:   64,
		OverlapTokens: 8,
		QdrantBaseURL: srv.URL,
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
