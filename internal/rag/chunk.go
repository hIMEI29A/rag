// chunk.go splits extracted text into overlapping chunks suitable for
// embedding. It is deliberately structure-aware:
//
//   - Blocks are separated on blank lines, so paragraphs and Markdown sections
//     stay intact.
//   - In Markdown, fenced code blocks (``` / ~~~) are never split, which keeps
//     code samples in technical documentation whole.
//   - Blocks larger than the token budget are broken at sentence boundaries,
//     and only as a last resort at arbitrary whitespace.
//   - Consecutive chunks overlap by a few trailing sentences so context is not
//     lost across a boundary.
//
// Token counts come from the heuristicTokenizer (see tokenizer.go), which is a
// rune/ratio estimate and needs no external tokenizer.
package rag

import (
	"regexp"
	"strings"
)

type chunkOptions struct {
	MaxTokens     int
	OverlapTokens int
	Markdown      bool
}

var sentenceRe = regexp.MustCompile(`[^.!?\n]+[.!?]*\s*`)

func chunkDocument(text string, opts chunkOptions, tok *heuristicTokenizer) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 512
	}
	if opts.OverlapTokens < 0 {
		opts.OverlapTokens = 0
	}
	if opts.OverlapTokens >= opts.MaxTokens {
		opts.OverlapTokens = opts.MaxTokens / 2
	}

	units := make([]string, 0, 64)
	for _, block := range splitBlocks(text, opts.Markdown) {
		if tok.estimate(block) <= opts.MaxTokens {
			units = append(units, block)
			continue
		}
		units = append(units, splitOversized(block, opts.MaxTokens, tok)...)
	}

	var chunks []string
	var cur []string
	curTokens := 0

	flush := func() {
		if len(cur) == 0 {
			return
		}
		chunks = append(chunks, strings.TrimSpace(strings.Join(cur, "\n\n")))
		cur = trailingUnits(cur, opts.OverlapTokens, tok)
		curTokens = 0
		for _, u := range cur {
			curTokens += tok.estimate(u)
		}
	}

	for _, u := range units {
		ut := tok.estimate(u)
		if curTokens > 0 && curTokens+ut > opts.MaxTokens {
			flush()
			// The overlap tail can leave no room for u when a single trailing
			// unit is large; drop it instead of emitting an over-budget chunk.
			if curTokens > 0 && curTokens+ut > opts.MaxTokens {
				cur = nil
				curTokens = 0
			}
		}
		cur = append(cur, u)
		curTokens += ut
	}
	if len(cur) > 0 {
		chunks = append(chunks, strings.TrimSpace(strings.Join(cur, "\n\n")))
	}

	return dedupeEmpty(chunks)
}

func splitBlocks(text string, markdown bool) []string {
	lines := strings.Split(text, "\n")
	var blocks []string
	var cur []string
	inFence := false
	fence := ""

	flush := func() {
		if joined := strings.TrimSpace(strings.Join(cur, "\n")); joined != "" {
			blocks = append(blocks, joined)
		}
		cur = nil
	}

	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if markdown {
			if inFence {
				cur = append(cur, ln)
				if strings.HasPrefix(trimmed, fence) {
					inFence = false
				}
				continue
			}
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				flush()
				inFence = true
				fence = trimmed[:3]
				cur = append(cur, ln)
				continue
			}
		}
		if trimmed == "" {
			flush()
			continue
		}
		cur = append(cur, ln)
	}
	flush()
	return blocks
}

func splitOversized(block string, maxTokens int, tok *heuristicTokenizer) []string {
	var out []string
	for _, s := range splitSentences(block) {
		if tok.estimate(s) <= maxTokens {
			out = append(out, s)
		} else {
			out = append(out, hardSplit(s, maxTokens, tok)...)
		}
	}
	return out
}

func splitSentences(s string) []string {
	var out []string
	for _, p := range sentenceRe.FindAllString(s, -1) {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func hardSplit(s string, maxTokens int, tok *heuristicTokenizer) []string {
	maxChars := int(float64(maxTokens) * tok.charsPerToken)
	if maxChars < 1 {
		maxChars = 1
	}
	var out []string
	for len(s) > maxChars {
		cut := maxChars
		if idx := strings.LastIndexAny(s[:maxChars], " \n"); idx > maxChars/2 {
			cut = idx + 1
		}
		if t := strings.TrimSpace(s[:cut]); t != "" {
			out = append(out, t)
		}
		s = strings.TrimSpace(s[cut:])
	}
	if t := strings.TrimSpace(s); t != "" {
		out = append(out, t)
	}
	return out
}

// trailingUnits returns the shortest suffix of units whose total token count is
// at least overlapTokens (but never the whole slice when overlap is requested,
// so progress is always made).
func trailingUnits(units []string, overlapTokens int, tok *heuristicTokenizer) []string {
	if overlapTokens <= 0 {
		return nil
	}
	var tail []string
	total := 0
	for i := len(units) - 1; i >= 0; i-- {
		t := tok.estimate(units[i])
		if len(tail) > 0 && total+t > overlapTokens {
			break
		}
		tail = append([]string{units[i]}, tail...)
		total += t
	}
	if len(tail) == len(units) {
		return nil
	}
	return tail
}

func dedupeEmpty(in []string) []string {
	out := in[:0]
	for _, s := range in {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}
