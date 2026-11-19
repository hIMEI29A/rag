package main

import (
	"context"
	"fmt"
	"math"

	"github.com/Kardbord/hfgo/v4"
	"github.com/Kardbord/hfgo/v4/hftypes"
	"github.com/sevigo/goframe/embeddings"
)

type HuggingFaceEmbedder struct {
	client *hfgo.Client
}

var _ embeddings.Embedder = (*HuggingFaceEmbedder)(nil)

func NewHuggingFaceEmbedder(client *hfgo.Client) *HuggingFaceEmbedder {
	return &HuggingFaceEmbedder{client: client}
}

func (h *HuggingFaceEmbedder) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}

	// ExtractPooledFeaturesBatch возвращает [][]float64
	batch64, err := h.client.ExtractPooledFeaturesBatch(ctx, hftypes.FeatureExtractionBatchRequest{
		Inputs: texts,
	})
	if err != nil {
		return nil, fmt.Errorf("hfgo extract pooled features batch: %w", err)
	}

	result := make([][]float32, len(batch64))
	for i, vec64 := range batch64 {
		f, err := float64SliceTo32Safe(vec64)
		if err != nil {
			return nil, err
		}

		result[i] = f
	}

	return result, nil
}

func (h *HuggingFaceEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	// ExtractPooledFeatures возвращает FeatureExtractionPooledEmbedding ([]float64).
	vec64, err := h.client.ExtractPooledFeatures(ctx, hftypes.FeatureExtractionRequest{
		Input: text,
	})
	if err != nil {
		return nil, fmt.Errorf("hfgo extract pooled features: %w", err)
	}

	return float64SliceTo32Safe(vec64)
}

func (h *HuggingFaceEmbedder) EmbedQueries(ctx context.Context, texts []string) ([][]float32, error) {
	return h.EmbedDocuments(ctx, texts)
}

func (h *HuggingFaceEmbedder) GetDimension(ctx context.Context) (int, error) {
	vec, err := h.EmbedQuery(ctx, "dimension probe")
	if err != nil {
		return 0, fmt.Errorf("probe dimension: %w", err)
	}
	return len(vec), nil
}

func float64SliceTo32Safe(src []float64) ([]float32, error) {
	dst := make([]float32, len(src))
	for i, v := range src {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			dst[i] = float32(v) // NaN/Inf корректно преобразуются
			continue
		}
		if v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return nil, fmt.Errorf("element %d: value %v overflows float32", i, v)
		}
		dst[i] = float32(v)
	}
	return dst, nil
}
