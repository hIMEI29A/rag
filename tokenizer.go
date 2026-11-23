package main

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/sevigo/goframe/textsplitter"
)

// heuristicTokenizer — an implementation of [textsplitter.Tokenizer] based on heuristics.
type heuristicTokenizer struct {
	charsPerToken float64
}

// NewHeuristicTokenizer creates a tokenizer with the specified character-to-token ratio.
// If 0 is passed, a default value of 3.5 is used.
func NewHeuristicTokenizer(charsPerToken float64) *heuristicTokenizer {
	if charsPerToken <= 0 {
		charsPerToken = 3.5
	}
	return &heuristicTokenizer{charsPerToken: charsPerToken}
}

var _ = textsplitter.Tokenizer((*heuristicTokenizer)(nil))

func (t *heuristicTokenizer) CountTokens(_ context.Context, _ string, text string) int {
	return t.estimate(text)
}

func (t *heuristicTokenizer) EstimateTokens(_ context.Context, _ string, text string) int {
	return t.estimate(text)
}

func (t *heuristicTokenizer) SplitTextByTokens(
	_ context.Context,
	_ string,
	text string,
	maxTokens int,
) ([]string, error) {
	if maxTokens <= 0 {
		return nil, fmt.Errorf("maxTokens must be positive")
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	maxChars := int(float64(maxTokens) * t.charsPerToken)
	if maxChars < 1 {
		maxChars = 1
	}

	// We split at sentence/line boundaries to avoid breaking code in the middle of an identifier.
	var chunks []string
	for len(text) > maxChars {
		cut := maxChars
		// Look for the last newline, semicolon, or curly brace within the limit.
		if idx := strings.LastIndexAny(text[:maxChars], "\n;{}"); idx > maxChars/2 {
			cut = idx + 1
		}
		chunks = append(chunks, strings.TrimSpace(text[:cut]))
		text = strings.TrimSpace(text[cut:])
	}
	if text != "" {
		chunks = append(chunks, text)
	}
	return chunks, nil
}

func (t *heuristicTokenizer) GetRecommendedChunkSize(_ context.Context, _ string) int {
	// A typical safe chunk size for RAG on code.
	return 512
}

func (t *heuristicTokenizer) GetOptimalOverlapTokens(_ context.Context, _ string) int {
	// 10–15% of chunk size.
	return 64
}

func (t *heuristicTokenizer) GetMaxContextWindow(_ context.Context, _ string) int {
	// A conservative default value; replace with the actual value for your LLM if necessary.
	return 8192
}

func (t *heuristicTokenizer) estimate(text string) int {
	if text == "" {
		return 0
	}
	// Rough estimate: length in runes / charsPerToken.
	runes := utf8.RuneCountInString(text)
	tokens := int(float64(runes) / t.charsPerToken)
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}
