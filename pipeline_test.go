package main

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChunkDocumentBudgetAndOverlap(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)

	var paras []string
	for i := 0; i < 40; i++ {
		paras = append(paras, "This is paragraph number "+strings.Repeat("word ", 30)+"end.")
	}
	text := strings.Join(paras, "\n\n")

	chunks := chunkDocument(text, chunkOptions{MaxTokens: 128, OverlapTokens: 32}, tok)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if got := tok.CountTokens(context.Background(), "", c); got > 128*2 {
			t.Errorf("chunk %d too large: %d tokens", i, got)
		}
		if strings.TrimSpace(c) == "" {
			t.Errorf("chunk %d is empty", i)
		}
	}
}

func TestChunkDocumentKeepsCodeFence(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	text := "# Title\n\nIntro paragraph.\n\n```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```\n\nAfter the code."

	chunks := chunkDocument(text, chunkOptions{MaxTokens: 512, OverlapTokens: 0, Markdown: true}, tok)
	joined := strings.Join(chunks, "\n")
	if !strings.Contains(joined, "func main()") || !strings.Contains(joined, "```") {
		t.Fatalf("code fence was not preserved: %q", joined)
	}
}

func TestChunkDocumentEmpty(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	if got := chunkDocument("   \n\n  ", chunkOptions{MaxTokens: 64}, tok); got != nil {
		t.Fatalf("expected nil for empty input, got %#v", got)
	}
}

func TestExtractTxtDocType(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(p, []byte("# Hello\n\nSome text."), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := extractFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocType != "doc" {
		t.Errorf("doc_type = %q, want doc", doc.DocType)
	}
	if !strings.Contains(doc.Text, "Some text.") {
		t.Errorf("text missing content: %q", doc.Text)
	}
}

func TestExtractFB2(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "book.fb2")
	content := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description>
    <title-info>
      <book-title>Test Book</book-title>
      <author><first-name>Jane</first-name><last-name>Doe</last-name></author>
    </title-info>
  </description>
  <body>
    <section>
      <title><p>Chapter One</p></title>
      <p>The first paragraph.</p>
      <p>The second paragraph.</p>
    </section>
  </body>
</FictionBook>`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := extractFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocType != "book" {
		t.Errorf("doc_type = %q, want book", doc.DocType)
	}
	if doc.Title != "Test Book" {
		t.Errorf("title = %q, want Test Book", doc.Title)
	}
	if doc.Author != "Jane Doe" {
		t.Errorf("author = %q, want Jane Doe", doc.Author)
	}
	for _, want := range []string{"Chapter One", "The first paragraph.", "The second paragraph."} {
		if !strings.Contains(doc.Text, want) {
			t.Errorf("text missing %q: %q", want, doc.Text)
		}
	}
}

func TestExtractEPUB(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "book.epub")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	write("mimetype", "application/epub+zip")
	write("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)
	write("OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>EPUB Title</dc:title>
    <dc:creator>Author Name</dc:creator>
  </metadata>
  <manifest>
    <item id="c1" href="chapter1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="c1"/></spine>
</package>`)
	write("OEBPS/chapter1.xhtml", `<html><head><title>x</title></head>
<body><h1>Chapter 1</h1><p>Hello EPUB world.</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := extractFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.DocType != "book" {
		t.Errorf("doc_type = %q, want book", doc.DocType)
	}
	if doc.Title != "EPUB Title" {
		t.Errorf("title = %q, want EPUB Title", doc.Title)
	}
	if doc.Author != "Author Name" {
		t.Errorf("author = %q, want Author Name", doc.Author)
	}
	for _, want := range []string{"Chapter 1", "Hello EPUB world."} {
		if !strings.Contains(doc.Text, want) {
			t.Errorf("text missing %q: %q", want, doc.Text)
		}
	}
}
