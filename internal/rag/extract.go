// extract.go turns supported input files into plain text plus a little
// bibliographic metadata. Supported formats: .txt, .md, .epub, .fb2, .pdf.
//
// EPUB is a zip archive: META-INF/container.xml points at an OPF package that
// lists the metadata (title, author) and the spine order of XHTML documents;
// each document is reduced to text with goquery. FB2 is a single XML file with
// book-title/author and body sections. Both are common for English literary
// texts; .md/.txt cover technical documentation and .pdf is handled via a
// pure-Go reader (see extractPDF).
package rag

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/ledongthuc/pdf"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"
)

// maxExtractBytes bounds how much of a single file/entry we read into memory.
const maxExtractBytes = 128 << 20

type extractedDoc struct {
	Title   string
	Author  string
	DocType string // "book" or "doc"
	Text    string
}

var supportedExts = map[string]bool{
	".txt":  true,
	".md":   true,
	".epub": true,
	".fb2":  true,
	".pdf":  true,
}

func isSupported(path string) bool {
	return supportedExts[strings.ToLower(filepath.Ext(path))]
}

func extractFile(p string) (*extractedDoc, error) {
	switch ext := strings.ToLower(filepath.Ext(p)); ext {
	case ".txt", ".md":
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		return &extractedDoc{
			Title:   strings.TrimSuffix(filepath.Base(p), ext),
			DocType: "doc",
			Text:    string(b),
		}, nil
	case ".epub":
		return extractEPUB(p)
	case ".fb2":
		return extractFB2(p)
	case ".pdf":
		return extractPDF(p)
	default:
		return nil, fmt.Errorf("unsupported file type %q", ext)
	}
}

// --- EPUB ------------------------------------------------------------------

type epubContainer struct {
	Rootfiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type epubPackage struct {
	Metadata struct {
		Title    string   `xml:"title"`
		Creators []string `xml:"creator"`
	} `xml:"metadata"`
	Manifest []struct {
		ID   string `xml:"id,attr"`
		Href string `xml:"href,attr"`
	} `xml:"manifest>item"`
	Spine []struct {
		IDRef string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
}

func extractEPUB(p string) (*extractedDoc, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, fmt.Errorf("open epub: %w", err)
	}
	defer func() { _ = zr.Close() }()

	byName := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		byName[strings.TrimPrefix(f.Name, "./")] = f
	}

	readEntry := func(name string) ([]byte, error) {
		f, ok := byName[strings.TrimPrefix(name, "./")]
		if !ok {
			return nil, fmt.Errorf("epub entry %q not found", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadAll(io.LimitReader(rc, maxExtractBytes))
	}

	craw, err := readEntry("META-INF/container.xml")
	if err != nil {
		return nil, err
	}
	var container epubContainer
	if err := xml.Unmarshal(craw, &container); err != nil {
		return nil, fmt.Errorf("parse container.xml: %w", err)
	}
	if len(container.Rootfiles) == 0 {
		return nil, fmt.Errorf("epub has no rootfile")
	}
	opfPath := strings.TrimPrefix(container.Rootfiles[0].FullPath, "./")
	opfDir := path.Dir(opfPath)

	opfRaw, err := readEntry(opfPath)
	if err != nil {
		return nil, err
	}
	var pkg epubPackage
	if err := xml.Unmarshal(opfRaw, &pkg); err != nil {
		return nil, fmt.Errorf("parse opf: %w", err)
	}

	hrefByID := make(map[string]string, len(pkg.Manifest))
	for _, it := range pkg.Manifest {
		hrefByID[it.ID] = it.Href
	}

	var sb strings.Builder
	for _, ref := range pkg.Spine {
		href := hrefByID[ref.IDRef]
		if href == "" {
			continue
		}
		raw, err := readEntry(path.Join(opfDir, href))
		if err != nil {
			continue
		}
		text, err := htmlToText(raw)
		if err != nil || strings.TrimSpace(text) == "" {
			continue
		}
		sb.WriteString(text)
		sb.WriteString("\n\n")
	}

	title := strings.TrimSpace(pkg.Metadata.Title)
	if title == "" {
		title = baseNameNoExt(p)
	}
	return &extractedDoc{
		Title:   title,
		Author:  strings.Join(cleanStrings(pkg.Metadata.Creators), ", "),
		DocType: "book",
		Text:    sb.String(),
	}, nil
}

// --- FB2 -------------------------------------------------------------------

type fb2Book struct {
	Description struct {
		TitleInfo struct {
			BookTitle string `xml:"book-title"`
			Authors   []struct {
				First  string `xml:"first-name"`
				Middle string `xml:"middle-name"`
				Last   string `xml:"last-name"`
				Nick   string `xml:"nickname"`
			} `xml:"author"`
		} `xml:"title-info"`
	} `xml:"description"`
	Bodies []fb2Section `xml:"body"`
}

type fb2Section struct {
	Titles  []string     `xml:"title>p"`
	Paras   []string     `xml:"p"`
	Subsecs []fb2Section `xml:"section"`
}

func extractFB2(p string) (*extractedDoc, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}

	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.CharsetReader = charsetReader

	var book fb2Book
	if err := dec.Decode(&book); err != nil {
		return nil, fmt.Errorf("parse fb2: %w", err)
	}

	var names []string
	for _, a := range book.Description.TitleInfo.Authors {
		name := strings.Join(cleanStrings([]string{a.First, a.Middle, a.Last}), " ")
		if name == "" {
			name = strings.TrimSpace(a.Nick)
		}
		if name != "" {
			names = append(names, name)
		}
	}

	var sb strings.Builder
	for _, b := range book.Bodies {
		collectFB2(b, &sb)
	}

	title := strings.TrimSpace(book.Description.TitleInfo.BookTitle)
	if title == "" {
		title = baseNameNoExt(p)
	}
	return &extractedDoc{
		Title:   title,
		Author:  strings.Join(names, ", "),
		DocType: "book",
		Text:    sb.String(),
	}, nil
}

func collectFB2(s fb2Section, sb *strings.Builder) {
	for _, t := range s.Titles {
		if t = strings.TrimSpace(t); t != "" {
			sb.WriteString(t)
			sb.WriteString("\n\n")
		}
	}
	for _, para := range s.Paras {
		if para = strings.TrimSpace(para); para != "" {
			sb.WriteString(para)
			sb.WriteString("\n\n")
		}
	}
	for _, sub := range s.Subsecs {
		collectFB2(sub, sb)
	}
}

// --- PDF -------------------------------------------------------------------

// extractPDF reads the text of every page in a PDF. The reader cannot hand back
// document metadata, so the title falls back to the file name; PDFs are treated
// as technical documents ("doc") and can be reclassified with --doc-type.
func extractPDF(p string) (*extractedDoc, error) {
	text, err := pdfToText(p)
	if err != nil {
		return nil, err
	}
	return &extractedDoc{
		Title:   baseNameNoExt(p),
		DocType: "doc",
		Text:    text,
	}, nil
}

// pdfToText extracts the plain text from a PDF. The third-party reader panics
// on some malformed files, so a recover converts those panics into errors and
// the caller skips the file rather than crashing the whole run.
func pdfToText(p string) (text string, err error) {
	f, r, err := pdf.Open(p)
	if err != nil {
		return "", fmt.Errorf("open pdf: %w", err)
	}
	defer func() { _ = f.Close() }()

	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("parse pdf %s: %v", filepath.Base(p), rec)
		}
	}()

	raw, err := r.GetPlainText()
	if err != nil {
		return "", fmt.Errorf("parse pdf: %w", err)
	}
	b, err := io.ReadAll(io.LimitReader(raw, maxExtractBytes))
	if err != nil {
		return "", err
	}
	return cleanText(string(b)), nil
}

// charsetReader lets encoding/xml decode the legacy single-byte encodings that
// older FB2 files still use (windows-1251 / koi8-r).
func charsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii":
		return input, nil
	case "windows-1251", "cp1251":
		return transform.NewReader(input, charmap.Windows1251.NewDecoder()), nil
	case "koi8-r", "koi8r":
		return transform.NewReader(input, charmap.KOI8R.NewDecoder()), nil
	default:
		return nil, fmt.Errorf("unsupported charset %q", charset)
	}
}

// --- helpers ---------------------------------------------------------------

func htmlToText(raw []byte) (string, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	doc.Find("script, style, head, title").Remove()
	text := doc.Find("body").Text()
	if strings.TrimSpace(text) == "" {
		text = doc.Text()
	}
	return cleanText(text), nil
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		out = append(out, ln)
	}
	s = strings.Join(out, "\n")
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return strings.TrimSpace(s)
}

func cleanStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func baseNameNoExt(p string) string {
	return strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
}
