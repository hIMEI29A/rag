// embed_llamacpp.go implements the goframe embeddings.Embedder interface on top
// of a local llama.cpp server started with `--embeddings`. It talks to the
// OpenAI-compatible /v1/embeddings endpoint, so no external service and no paid
// API are required (budget = 0).
//
// The server is expected to run the mxbai-embed-large-v1 GGUF model, e.g.:
//
//	llama-server -m mxbai-embed-large-v1.Q4_K_M.gguf \
//	  --embeddings --pooling cls --host 127.0.0.1 --port 8080 -c 512
//
// mxbai-embed-large-v1 uses CLS pooling (set on the server) and a fixed query
// prompt for retrieval; documents are embedded without any prompt.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sevigo/goframe/embeddings"
)

// embedHTTPBatch is the number of texts sent in a single HTTP request. Kept
// small so memory stays bounded and batches fit llama.cpp's default limits.
const embedHTTPBatch = 16

// LlamaCppEmbedder embeds text via a local llama.cpp server.
type LlamaCppEmbedder struct {
	baseURL     string
	model       string
	queryPrefix string

	dimOnce sync.Once
	dim     int
	dimErr  error

	client *http.Client
}

var _ embeddings.Embedder = (*LlamaCppEmbedder)(nil)

// NewLlamaCppEmbedder creates an embedder for the given server base URL, model
// name (sent as the request "model" field, informational for llama.cpp) and the
// prefix prepended to queries only.
func NewLlamaCppEmbedder(baseURL, model, queryPrefix string) *LlamaCppEmbedder {
	return &LlamaCppEmbedder{
		baseURL:     strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		model:       model,
		queryPrefix: queryPrefix,
		client:      &http.Client{Timeout: 5 * time.Minute},
	}
}

type llamaEmbedRequest struct {
	Input []string `json:"input"`
	Model string   `json:"model"`
}

type llamaEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	} `json:"error"`
}

func (e *LlamaCppEmbedder) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	return e.embed(ctx, texts)
}

func (e *LlamaCppEmbedder) EmbedQueries(ctx context.Context, texts []string) ([][]float32, error) {
	return e.embed(ctx, texts)
}

func (e *LlamaCppEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	vecs, err := e.embed(ctx, []string{e.queryPrefix + text})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, fmt.Errorf("embed query: empty response")
	}
	return vecs[0], nil
}

// GetDimension probes the server once and caches the embedding size. goframe
// calls this to size a new Qdrant collection, and it also acts as a readiness
// check: a server started without --embeddings returns 501 here.
func (e *LlamaCppEmbedder) GetDimension(ctx context.Context) (int, error) {
	e.dimOnce.Do(func() {
		vec, err := e.EmbedQuery(ctx, "dimension probe")
		if err != nil {
			e.dimErr = err
			return
		}
		e.dim = len(vec)
		if e.dim == 0 {
			e.dimErr = fmt.Errorf("embedding dimension is zero")
		}
	})
	return e.dim, e.dimErr
}

func (e *LlamaCppEmbedder) embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	out := make([][]float32, len(texts))
	for start := 0; start < len(texts); start += embedHTTPBatch {
		end := start + embedHTTPBatch
		if end > len(texts) {
			end = len(texts)
		}
		vecs, err := e.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		copy(out[start:end], vecs)
	}
	return out, nil
}

func (e *LlamaCppEmbedder) embedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	payload, err := json.Marshal(llamaEmbedRequest{Input: texts, Model: e.model})
	if err != nil {
		return nil, fmt.Errorf("marshal embedding request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/v1/embeddings", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("create embedding request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call llama.cpp embeddings at %s: %w", e.baseURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("read embedding response: %w", err)
	}

	var parsed llamaEmbedResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode embedding response (status %d): %w", resp.StatusCode, err)
	}

	if resp.StatusCode >= 300 || parsed.Error != nil {
		msg := strings.TrimSpace(string(body))
		if parsed.Error != nil && parsed.Error.Message != "" {
			msg = parsed.Error.Message
		}
		return nil, fmt.Errorf("llama.cpp embeddings failed (status %d): %s", resp.StatusCode, msg)
	}

	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("embedding count mismatch: sent %d, got %d", len(texts), len(parsed.Data))
	}

	sort.Slice(parsed.Data, func(i, j int) bool { return parsed.Data[i].Index < parsed.Data[j].Index })

	vecs := make([][]float32, len(parsed.Data))
	for i, d := range parsed.Data {
		vecs[i] = normalizeL2(d.Embedding)
	}
	return vecs, nil
}

// normalizeL2 returns the L2-normalised copy of v. Cosine distance is invariant
// to the scale, but normalising keeps binary quantisation meaningful.
func normalizeL2(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := 1 / math.Sqrt(sum)
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) * inv)
	}
	return out
}
