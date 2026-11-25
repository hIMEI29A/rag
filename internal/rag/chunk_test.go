package rag

import (
	"strings"
	"testing"
)

func TestNewHeuristicTokenizerDefaults(t *testing.T) {
	for _, in := range []float64{0, -1} {
		tok := NewHeuristicTokenizer(in)
		if tok.charsPerToken != 3.5 {
			t.Errorf("NewHeuristicTokenizer(%v).charsPerToken = %v, want 3.5", in, tok.charsPerToken)
		}
	}
	if tok := NewHeuristicTokenizer(2); tok.charsPerToken != 2 {
		t.Errorf("charsPerToken = %v, want 2", tok.charsPerToken)
	}
}

func TestEstimate(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	if got := tok.estimate(""); got != 0 {
		t.Errorf("estimate(\"\") = %d, want 0", got)
	}
	if got := tok.estimate("a"); got != 1 {
		t.Errorf("estimate(\"a\") = %d, want 1 (minimum)", got)
	}
	if got := tok.estimate(strings.Repeat("x", 40)); got != 10 {
		t.Errorf("estimate(40 chars) = %d, want 10", got)
	}
}

func TestTokenizerInterfaceMethods(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	ctx := t.Context()
	text := strings.Repeat("a", 40)

	if got := tok.CountTokens(ctx, "model", text); got != 10 {
		t.Errorf("CountTokens = %d, want 10", got)
	}
	if got := tok.EstimateTokens(ctx, "model", text); got != 10 {
		t.Errorf("EstimateTokens = %d, want 10", got)
	}
	if got := tok.GetRecommendedChunkSize(ctx, "model"); got != 512 {
		t.Errorf("GetRecommendedChunkSize = %d, want 512", got)
	}
	if got := tok.GetOptimalOverlapTokens(ctx, "model"); got != 64 {
		t.Errorf("GetOptimalOverlapTokens = %d, want 64", got)
	}
	if got := tok.GetMaxContextWindow(ctx, "model"); got != 8192 {
		t.Errorf("GetMaxContextWindow = %d, want 8192", got)
	}
}

func TestSplitTextByTokens(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	ctx := t.Context()

	if _, err := tok.SplitTextByTokens(ctx, "m", "text", 0); err == nil {
		t.Error("expected error for maxTokens <= 0")
	}
	if got, err := tok.SplitTextByTokens(ctx, "m", "   ", 10); err != nil || got != nil {
		t.Errorf("blank text = %v, %v; want nil, nil", got, err)
	}

	// A newline near the middle is used as the cut point.
	text := "line one\nline two\nline three"
	got, err := tok.SplitTextByTokens(ctx, "m", text, 3) // 12 chars limit
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Fatalf("expected multiple parts, got %#v", got)
	}
	for _, p := range got {
		if strings.TrimSpace(p) != p {
			t.Errorf("part not trimmed: %q", p)
		}
	}
	if joined := strings.Join(got, "\n"); !strings.Contains(joined, "line three") {
		t.Errorf("lost trailing text: %q", joined)
	}

	// Whole text fits: single element.
	got, err = tok.SplitTextByTokens(ctx, "m", "short", 100)
	if err != nil || len(got) != 1 || got[0] != "short" {
		t.Errorf("fits = %v, %v; want [short]", got, err)
	}
}

func TestChunkDocumentDefaultsAndNormalization(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)

	// MaxTokens <= 0 falls back to the default; CRLF is normalised.
	got := chunkDocument("a\r\n\r\nb", chunkOptions{MaxTokens: 0, OverlapTokens: -5}, tok)
	if len(got) != 1 {
		t.Fatalf("expected one chunk, got %#v", got)
	}
	if strings.Contains(got[0], "\r") {
		t.Errorf("carriage return not normalised: %q", got[0])
	}
}

func TestChunkDocumentOverlapAtLeastMax(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	var paras []string
	for i := 0; i < 20; i++ {
		paras = append(paras, strings.Repeat("word ", 8))
	}
	text := strings.Join(paras, "\n\n")

	// Overlap >= Max must be clamped (to Max/2) so chunking terminates.
	chunks := chunkDocument(text, chunkOptions{MaxTokens: 10, OverlapTokens: 50}, tok)
	if len(chunks) < 2 {
		t.Fatalf("expected several chunks, got %d", len(chunks))
	}
}

func TestChunkDocumentRespectsMaxTokensWithLargeOverlapUnit(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)

	// 4 runes per estimated token: 100, 250 and 500 tokens respectively.
	b1 := strings.Repeat("a", 400)
	b2 := strings.Repeat("b", 1000)
	b3 := strings.Repeat("c", 2000)
	text := strings.Join([]string{b1, b2, b3}, "\n\n")

	// b1+b2 fill 350 tokens; adding b3 forces a flush, after which the b2
	// overlap tail (250 tokens) cannot also hold b3 (500 tokens).
	chunks := chunkDocument(text, chunkOptions{MaxTokens: 512, OverlapTokens: 64}, tok)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %#v", len(chunks), chunks)
	}
	for i, c := range chunks {
		if n := tok.estimate(c); n > 512 {
			t.Errorf("chunk %d is over budget: %d tokens", i, n)
		}
	}
	if !strings.Contains(chunks[1], b3) {
		t.Errorf("second chunk lost the oversized unit")
	}
}

func TestSplitBlocksMarkdownFences(t *testing.T) {
	// Closed fence: the fence and its body stay in one block.
	blocks := splitBlocks("intro\n\n```go\nx := 1\n```\n\nend", true)
	if len(blocks) != 3 {
		t.Fatalf("expected 3 blocks, got %d: %#v", len(blocks), blocks)
	}
	if !strings.Contains(blocks[1], "x := 1") || !strings.HasPrefix(blocks[1], "```") {
		t.Errorf("fence block wrong: %q", blocks[1])
	}

	// Unclosed fence consumes the rest of the document as one block.
	blocks = splitBlocks("```go\nx := 1", true)
	if len(blocks) != 1 || !strings.Contains(blocks[0], "x := 1") {
		t.Fatalf("unclosed fence = %#v", blocks)
	}

	// Tilde fences are treated the same way.
	blocks = splitBlocks("~~~\ncode\n~~~", true)
	if len(blocks) != 1 {
		t.Fatalf("tilde fence = %#v", blocks)
	}

	// With markdown disabled, fences are ordinary text.
	blocks = splitBlocks("```go\nx := 1\n```", false)
	if len(blocks) != 1 {
		t.Fatalf("markdown disabled = %#v", blocks)
	}

	// Blank-only input yields no blocks.
	if got := splitBlocks("  \n\n  ", true); got != nil {
		t.Errorf("blank input = %#v, want nil", got)
	}
}

func TestSplitSentences(t *testing.T) {
	got := splitSentences("One. Two! Three?")
	want := []string{"One.", "Two!", "Three?"}
	if len(got) != len(want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sentence %d = %q, want %q", i, got[i], want[i])
		}
	}

	if got := splitSentences("   "); got != nil {
		t.Errorf("blank = %#v, want nil", got)
	}
	if got := splitSentences("no punctuation"); len(got) != 1 || got[0] != "no punctuation" {
		t.Errorf("no punctuation = %#v", got)
	}
}

func TestSplitOversized(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	block := "Short one. " + strings.Repeat("x", 100) // second sentence has no punctuation

	parts := splitOversized(block, 5, tok) // 5 tokens -> 20 chars per hard split
	if len(parts) < 2 {
		t.Fatalf("expected the block to be split, got %#v", parts)
	}
	if parts[0] != "Short one." {
		t.Errorf("first part = %q, want %q", parts[0], "Short one.")
	}
	for i, p := range parts {
		if len(p) > 20 {
			t.Errorf("part %d exceeds hard-split width: %d", i, len(p))
		}
	}
}

func TestHardSplit(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	parts := hardSplit(strings.Repeat("x", 100), 10, tok) // 40 chars per part
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d: %#v", len(parts), parts)
	}
	for i, p := range parts {
		if len(p) > 40 {
			t.Errorf("part %d too wide: %d", i, len(p))
		}
	}

	// A single short string is returned untouched.
	if got := hardSplit("small", 10, tok); len(got) != 1 || got[0] != "small" {
		t.Errorf("small input = %#v", got)
	}
}

func TestTrailingUnits(t *testing.T) {
	tok := NewHeuristicTokenizer(4.0)
	units := []string{"alpha alpha alpha", "beta beta", "gamma"}

	if got := trailingUnits(units, 0, tok); got != nil {
		t.Errorf("overlap 0 = %#v, want nil", got)
	}
	got := trailingUnits(units, 2, tok)
	if len(got) == 0 || len(got) == len(units) {
		t.Errorf("unexpected trailing units: %#v", got)
	}
	// Overlap larger than the whole slice never returns everything.
	if got := trailingUnits(units, 1000, tok); got != nil {
		t.Errorf("huge overlap = %#v, want nil", got)
	}
	// Single unit cannot be its own overlap.
	if got := trailingUnits([]string{"only"}, 10, tok); got != nil {
		t.Errorf("single unit = %#v, want nil", got)
	}
}

func TestDedupeEmpty(t *testing.T) {
	got := dedupeEmpty([]string{"a", "  ", "", "b"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("dedupeEmpty = %#v", got)
	}
}
