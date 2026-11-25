package rag

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"
)

func TestIsSupported(t *testing.T) {
	for _, p := range []string{"a.txt", "a.md", "a.epub", "a.fb2", "a.pdf", "A.MD", "A.PDF", "dir/B.FB2"} {
		if !isSupported(p) {
			t.Errorf("isSupported(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"a.docx", "a", "a.rtf", ""} {
		if isSupported(p) {
			t.Errorf("isSupported(%q) = true, want false", p)
		}
	}
}

func TestBaseNameNoExt(t *testing.T) {
	if got := baseNameNoExt("/a/b/c.txt"); got != "c" {
		t.Errorf("got %q, want c", got)
	}
	if got := baseNameNoExt("book.epub"); got != "book" {
		t.Errorf("got %q, want book", got)
	}
}

func TestCleanText(t *testing.T) {
	got := cleanText("  a   b \r\n\r\n\r\n\r\nc\r")
	want := "a b\n\nc"
	if got != want {
		t.Errorf("cleanText = %q, want %q", got, want)
	}
}

func TestCleanStrings(t *testing.T) {
	got := cleanStrings([]string{" a ", "", "  ", "b"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("cleanStrings = %#v", got)
	}
}

func TestHTMLToText(t *testing.T) {
	raw := []byte(`<html><head><title>t</title><script>bad()</script><style>p{}</style></head>
<body><h1>Hi</h1><p>Body</p></body></html>`)
	got, err := htmlToText(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Hi") || !strings.Contains(got, "Body") {
		t.Errorf("missing body text: %q", got)
	}
	if strings.Contains(got, "bad()") || strings.Contains(got, "p{}") {
		t.Errorf("script/style leaked into text: %q", got)
	}

	// No body text: falls back to the whole document (here, empty).
	got, err = htmlToText([]byte("<!-- only a comment -->"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(got) != "" {
		t.Errorf("expected empty text, got %q", got)
	}
}

func TestExtractFileUnsupported(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.docx")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractFile(p); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("err = %v, want unsupported", err)
	}
}

func TestExtractFileMissing(t *testing.T) {
	if _, err := extractFile(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

func TestExtractTxtTitle(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "My Notes.md")
	if err := os.WriteFile(p, []byte("body"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := extractFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "My Notes" {
		t.Errorf("title = %q, want My Notes", doc.Title)
	}
}

// buildEPUB writes a zip archive with the given entries (in order) to dir/name.
func buildEPUB(t *testing.T, dir, name string, entries [][2]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, kv := range entries {
		w, err := zw.Create(kv[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(kv[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const validContainerXML = `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`

func TestExtractEPUBNotZip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.epub")
	if err := os.WriteFile(p, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "open epub") {
		t.Fatalf("err = %v, want open epub", err)
	}
}

func TestExtractEPUBNoContainer(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{{"mimetype", "application/epub+zip"}})
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want missing entry", err)
	}
}

func TestExtractEPUBInvalidContainer(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", "<<<not xml"},
	})
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "parse container.xml") {
		t.Fatalf("err = %v, want parse container.xml", err)
	}
}

func TestExtractEPUBNoRootfile(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", `<?xml version="1.0"?><container><rootfiles></rootfiles></container>`},
	})
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "no rootfile") {
		t.Fatalf("err = %v, want no rootfile", err)
	}
}

func TestExtractEPUBMissingOPF(t *testing.T) {
	p := buildEPUB(t, t.TempDir(), "b.epub", [][2]string{
		{"META-INF/container.xml", validContainerXML},
	})
	if _, err := extractEPUB(p); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want missing opf", err)
	}
}

func TestExtractEPUBTitleFallbackAndMissingSpine(t *testing.T) {
	dir := t.TempDir()
	p := buildEPUB(t, dir, "Fallback Name.epub", [][2]string{
		{"META-INF/container.xml", validContainerXML},
		{"OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"></metadata>
  <manifest><item id="real" href="ch.xhtml" media-type="application/xhtml+xml"/></manifest>
  <spine><itemref idref="ghost"/></spine>
</package>`},
	})
	doc, err := extractEPUB(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Fallback Name" {
		t.Errorf("title = %q, want Fallback Name", doc.Title)
	}
	if doc.Text != "" {
		t.Errorf("text = %q, want empty (spine idref has no href)", doc.Text)
	}
}

func TestExtractFB2Invalid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.fb2")
	if err := os.WriteFile(p, []byte("not xml at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractFB2(p); err == nil || !strings.Contains(err.Error(), "parse fb2") {
		t.Fatalf("err = %v, want parse fb2", err)
	}
}

func TestExtractFB2NicknameAndTitleFallback(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nick.fb2")
	content := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description><title-info>
    <author><nickname>Anon</nickname></author>
  </title-info></description>
  <body><section><p>Only paragraph.</p></section></body>
</FictionBook>`
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := extractFB2(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Author != "Anon" {
		t.Errorf("author = %q, want Anon", doc.Author)
	}
	if doc.Title != "nick" {
		t.Errorf("title = %q, want nick", doc.Title)
	}
	if !strings.Contains(doc.Text, "Only paragraph.") {
		t.Errorf("text = %q", doc.Text)
	}
}

func TestCharsetReader(t *testing.T) {
	// Passthrough charsets.
	for _, cs := range []string{"", "utf-8", "UTF8", "us-ascii"} {
		r, err := charsetReader(cs, strings.NewReader("plain"))
		if err != nil {
			t.Fatalf("charsetReader(%q): %v", cs, err)
		}
		out, _ := readAllString(r)
		if out != "plain" {
			t.Errorf("charsetReader(%q) = %q", cs, out)
		}
	}

	// windows-1251 and koi8-r decode to the original UTF-8 text.
	for _, cs := range []string{"windows-1251", "cp1251"} {
		enc := charmap.Windows1251.NewEncoder()
		encoded, _, err := transform.String(enc, "Привет")
		if err != nil {
			t.Fatal(err)
		}
		r, err := charsetReader(cs, strings.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		out, _ := readAllString(r)
		if out != "Привет" {
			t.Errorf("charsetReader(%q) = %q, want Привет", cs, out)
		}
	}

	enc := charmap.KOI8R.NewEncoder()
	encoded, _, _ := transform.String(enc, "Привет")
	r, err := charsetReader("koi8-r", strings.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := readAllString(r); out != "Привет" {
		t.Errorf("koi8-r decode = %q", out)
	}

	if _, err := charsetReader("bogus-charset", strings.NewReader("x")); err == nil {
		t.Error("expected an error for an unsupported charset")
	}
}

func readAllString(r interface{ Read([]byte) (int, error) }) (string, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r)
	return buf.String(), err
}

func TestExtractFB2Windows1251(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "win.fb2")
	content := `<?xml version="1.0" encoding="windows-1251"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description><title-info><book-title>Книга</book-title></title-info></description>
  <body><section><p>Привет мир</p></section></body>
</FictionBook>`
	enc := charmap.Windows1251.NewEncoder()
	encoded, _, err := transform.String(enc, content)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(encoded), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := extractFB2(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Книга" {
		t.Errorf("title = %q, want Книга", doc.Title)
	}
	if !strings.Contains(doc.Text, "Привет мир") {
		t.Errorf("text = %q", doc.Text)
	}
}

// buildPDF assembles a minimal single-page PDF whose content stream shows text.
// The cross-reference offsets are computed as the objects are written so the
// reader can locate them.
func buildPDF(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	offsets := make([]int, 6) // 1..5
	buf.WriteString("%PDF-1.1\n")
	obj := func(n int, body string) {
		offsets[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>")
	stream := "BT /F1 24 Tf 72 700 Td (" + text + ") Tj ET"
	obj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	obj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")

	xref := buf.Len()
	buf.WriteString("xref\n0 6\n")
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\n")
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestExtractPDF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "Paper Title.pdf")
	if err := os.WriteFile(p, buildPDF(t, "Hello PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := extractFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Paper Title" {
		t.Errorf("title = %q, want Paper Title", doc.Title)
	}
	if doc.DocType != "doc" {
		t.Errorf("doc_type = %q, want doc", doc.DocType)
	}
	if !strings.Contains(doc.Text, "Hello PDF") {
		t.Errorf("text = %q, want it to contain %q", doc.Text, "Hello PDF")
	}
}

func TestExtractPDFNotAPDF(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.pdf")
	if err := os.WriteFile(p, []byte("definitely not a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractPDF(p); err == nil || !strings.Contains(err.Error(), "open pdf") {
		t.Fatalf("err = %v, want open pdf", err)
	}
}
