package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// stubStore is an in-memory vectorstores.VectorStore used to exercise the
// ingest and search paths without a live Qdrant server. It is safe for
// concurrent use because addDocumentsBatched fans out across goroutines.
type stubStore struct {
	mu sync.Mutex

	added    []schema.Document
	addErr   error
	searchIn []searchCall

	searchDocs []schema.Document
	searchErr  error
}

type searchCall struct {
	Query string
	Limit int
	Opts  []vectorstores.Option
}

var _ vectorstores.VectorStore = (*stubStore)(nil)

func (s *stubStore) AddDocuments(_ context.Context, docs []schema.Document, _ ...vectorstores.Option) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addErr != nil {
		return nil, s.addErr
	}
	s.added = append(s.added, docs...)
	ids := make([]string, len(docs))
	for i := range docs {
		ids[i] = "stub-id"
	}
	return ids, nil
}

func (s *stubStore) SimilaritySearch(_ context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]schema.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchIn = append(s.searchIn, searchCall{Query: query, Limit: numDocuments, Opts: opts})
	if s.searchErr != nil {
		return nil, s.searchErr
	}
	return s.searchDocs, nil
}

func (s *stubStore) SimilaritySearchBatch(_ context.Context, _ []string, _ int, _ ...vectorstores.Option) ([][]schema.Document, error) {
	return nil, nil
}

func (s *stubStore) SimilaritySearchWithScores(ctx context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]vectorstores.DocumentWithScore, error) {
	docs, err := s.SimilaritySearch(ctx, query, numDocuments, opts...)
	if err != nil {
		return nil, err
	}
	out := make([]vectorstores.DocumentWithScore, len(docs))
	for i, d := range docs {
		out[i] = vectorstores.DocumentWithScore{Document: d, Score: 1}
	}
	return out, nil
}

func (s *stubStore) ListCollections(_ context.Context) ([]string, error) { return nil, nil }

func (s *stubStore) DeleteCollection(_ context.Context, _ string) error { return nil }

func (s *stubStore) DeleteDocumentsByFilter(_ context.Context, _ map[string]any, _ ...vectorstores.Option) error {
	return nil
}

// addedDocs returns a copy of the documents recorded so far.
func (s *stubStore) addedDocs() []schema.Document {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]schema.Document, len(s.added))
	copy(out, s.added)
	return out
}

// calls returns a copy of the recorded search calls.
func (s *stubStore) calls() []searchCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]searchCall, len(s.searchIn))
	copy(out, s.searchIn)
	return out
}

// embedBackend is a fake llama.cpp /v1/embeddings server that returns a
// constant-dimension vector per input and counts the requests it receives.
type embedBackend struct {
	*httptest.Server

	dim      int
	mu       sync.Mutex
	requests int
}

func newEmbedBackend(t *testing.T, dim int) *embedBackend {
	t.Helper()
	be := &embedBackend{dim: dim}
	be.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		be.mu.Lock()
		be.requests++
		be.mu.Unlock()

		var req llamaEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp := llamaEmbedResponse{}
		for i := range req.Input {
			vec := make([]float32, dim)
			if dim > 0 {
				vec[0] = 1
			}
			resp.Data = append(resp.Data, struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}{Index: i, Embedding: vec})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(be.Close)
	return be
}
