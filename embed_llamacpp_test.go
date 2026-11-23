package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNewLlamaCppEmbedderTrimsURL(t *testing.T) {
	e := NewLlamaCppEmbedder("  http://example:9/  ", "m", "p")
	if e.baseURL != "http://example:9" {
		t.Errorf("baseURL = %q", e.baseURL)
	}
	if e.model != "m" || e.queryPrefix != "p" {
		t.Errorf("model/prefix = %q/%q", e.model, e.queryPrefix)
	}
}

func TestNormalizeL2(t *testing.T) {
	if got := normalizeL2([]float32{0, 0, 0}); len(got) != 3 {
		t.Errorf("zero vector length = %d, want 3", len(got))
	}

	got := normalizeL2([]float32{3, 4})
	if math.Abs(float64(got[0])-0.6) > 1e-6 || math.Abs(float64(got[1])-0.8) > 1e-6 {
		t.Errorf("normalizeL2([3 4]) = %v, want [0.6 0.8]", got)
	}

	// Result must be unit length.
	var sum float64
	for _, x := range got {
		sum += float64(x) * float64(x)
	}
	if math.Abs(sum-1) > 1e-6 {
		t.Errorf("norm = %v, want 1", sum)
	}
}

func TestEmbedBatchSortsAndNormalizes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Return the two embeddings out of order and unnormalized.
		_, _ = fmt.Fprint(w, `{"data":[
			{"index":1,"embedding":[0,5]},
			{"index":0,"embedding":[3,4]}
		]}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "")
	vecs, err := e.embedBatch(t.Context(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 2 {
		t.Fatalf("got %d vectors, want 2", len(vecs))
	}
	if math.Abs(float64(vecs[0][0])-0.6) > 1e-6 {
		t.Errorf("vector 0 = %v, want [0.6 0.8]", vecs[0])
	}
	if math.Abs(float64(vecs[1][1])-1) > 1e-6 {
		t.Errorf("vector 1 = %v, want [0 1]", vecs[1])
	}
}

func TestEmbedBatchErrors(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{
			name:    "http error status",
			handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			want:    "status 500",
		},
		{
			name: "json error field",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, `{"error":{"message":"boom","code":42}}`)
			},
			want: "boom",
		},
		{
			name:    "invalid json",
			handler: func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "not json") },
			want:    "decode embedding response",
		},
		{
			name: "count mismatch",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1]}]}`)
			},
			want: "count mismatch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			e := NewLlamaCppEmbedder(srv.URL, "m", "")
			_, err := e.embedBatch(t.Context(), []string{"a", "b"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
}

func TestEmbedUnreachableServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	e := NewLlamaCppEmbedder(url, "m", "")
	if _, err := e.embedBatch(t.Context(), []string{"a"}); err == nil {
		t.Fatal("expected an error for an unreachable server")
	}
}

func TestEmbedEmptyAndBatching(t *testing.T) {
	var requests int32
	var batchSizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		var req llamaEmbedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		batchSizes = append(batchSizes, len(req.Input))
		resp := llamaEmbedResponse{}
		for i := range req.Input {
			resp.Data = append(resp.Data, struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}{Index: i, Embedding: []float32{1, 0}})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "")

	if vecs, err := e.embed(t.Context(), nil); err != nil || len(vecs) != 0 {
		t.Fatalf("embed(nil) = %v, %v", vecs, err)
	}
	if atomic.LoadInt32(&requests) != 0 {
		t.Fatal("no request expected for empty input")
	}

	texts := make([]string, embedHTTPBatch+4)
	for i := range texts {
		texts[i] = fmt.Sprintf("text-%d", i)
	}
	vecs, err := e.embed(t.Context(), texts)
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("got %d vectors, want %d", len(vecs), len(texts))
	}
	if atomic.LoadInt32(&requests) != 2 {
		t.Errorf("requests = %d, want 2", requests)
	}
	if len(batchSizes) != 2 || batchSizes[0] != embedHTTPBatch || batchSizes[1] != 4 {
		t.Errorf("batch sizes = %v", batchSizes)
	}
}

func TestEmbedQueryAppliesPrefix(t *testing.T) {
	var got llamaEmbedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "model-x", "PREFIX: ")
	vec, err := e.EmbedQuery(t.Context(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	if len(vec) != 2 {
		t.Fatalf("vector = %v", vec)
	}
	if got.Model != "model-x" {
		t.Errorf("model = %q, want model-x", got.Model)
	}
	if len(got.Input) != 1 || got.Input[0] != "PREFIX: hello" {
		t.Errorf("input = %v, want [PREFIX: hello]", got.Input)
	}
}

func TestEmbedDocumentsAndQueriesNoPrefix(t *testing.T) {
	var got llamaEmbedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[0,1]}]}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "PREFIX: ")
	if _, err := e.EmbedDocuments(t.Context(), []string{"doc-a", "doc-b"}); err != nil {
		t.Fatal(err)
	}
	if got.Input[0] != "doc-a" {
		t.Errorf("documents must not carry the query prefix: %v", got.Input)
	}

	if _, err := e.EmbedQueries(t.Context(), []string{"q-a", "q-b"}); err != nil {
		t.Fatal(err)
	}
	if got.Input[0] != "q-a" {
		t.Errorf("EmbedQueries should not add a prefix: %v", got.Input)
	}
}

func TestGetDimension(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,2,3]}]}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "")
	dim, err := e.GetDimension(t.Context())
	if err != nil || dim != 3 {
		t.Fatalf("GetDimension = %d, %v; want 3", dim, err)
	}
	// Result is cached: a second call must not hit the server again.
	if dim, err := e.GetDimension(t.Context()); err != nil || dim != 3 {
		t.Fatalf("cached GetDimension = %d, %v", dim, err)
	}
	if atomic.LoadInt32(&requests) != 1 {
		t.Errorf("requests = %d, want 1 (cached)", requests)
	}
}

func TestGetDimensionZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"data":[{"index":0,"embedding":[]}]}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "")
	if _, err := e.GetDimension(t.Context()); err == nil {
		t.Fatal("expected an error for a zero-length embedding")
	}
}

func TestGetDimensionError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = fmt.Fprint(w, `{"error":{"message":"embeddings not enabled"}}`)
	}))
	defer srv.Close()

	e := NewLlamaCppEmbedder(srv.URL, "m", "")
	if _, err := e.GetDimension(context.Background()); err == nil {
		t.Fatal("expected an error when the backend lacks --embeddings")
	}
}
