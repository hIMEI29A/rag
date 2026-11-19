package main

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/sevigo/goframe/textsplitter"
)

// heuristicTokenizer — реализация textsplitter.Tokenizer на основе эвристик.
// Для кода средняя длина токена ~3–4 символа; для текста — ~4 символа.
// Значения консервативны, чтобы чанки гарантированно помещались в контекст.
type heuristicTokenizer struct {
	charsPerToken float64
}

// NewHeuristicTokenizer создаёт токенизатор с указанным соотношением символов/токенов.
// Если передать 0, используется значение по умолчанию 3.5.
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

	// Режем по границам предложений/строк, чтобы не рвать код посередине идентификатора.
	var chunks []string
	for len(text) > maxChars {
		cut := maxChars
		// Ищем последний перенос строки или точку с запятой/фигурную скобку в пределах лимита.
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
	// Типичный безопасный размер чанка для RAG по коду.
	return 512
}

func (t *heuristicTokenizer) GetOptimalOverlapTokens(_ context.Context, _ string) int {
	// 10–15% от размера чанка.
	return 64
}

func (t *heuristicTokenizer) GetMaxContextWindow(_ context.Context, _ string) int {
	// Консервативное значение по умолчанию; при необходимости замените на реальное для вашей LLM.
	return 8192
}

func (t *heuristicTokenizer) estimate(text string) int {
	if text == "" {
		return 0
	}
	// Грубая оценка: длина в рунах / charsPerToken.
	runes := utf8.RuneCountInString(text)
	tokens := int(float64(runes) / t.charsPerToken)
	if tokens < 1 {
		tokens = 1
	}
	return tokens
}
