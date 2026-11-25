// qdrant_cloud.go implements a Qdrant vector store backed by Qdrant Cloud
// Inference. Qdrant embeds both documents (on upsert) and queries (on search)
// server-side with a single, named, free-tier model, so the CLI performs no
// local embedding and cannot drift between two vector spaces.
//
// The store talks to Qdrant's REST API directly: the sevigo/goframe wrapper
// embeds on the client and exposes no hook for server-side inference. Requests
// carry a Document inference object — {"text": ..., "model": ...} — in the
// "vector" field on upsert and in the "query" field on search.
//
// Because the inference input is not persisted by Qdrant, the chunk text is also
// written to the point payload under contentPayloadKey and reconstructed as the
// document body on read.
package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

const (
	// defaultEmbedModel is the free, multilingual (EN+RU) Qdrant Cloud Inference
	// model. The collection dimension MUST match this model.
	defaultEmbedModel = "intfloat/multilingual-e5-small"
	// defaultEmbedDim is the output dimension of defaultEmbedModel.
	defaultEmbedDim = 384
	// contentPayloadKey is the payload field that holds the chunk text. It is
	// separate from the metadata so retrieved documents carry their body.
	contentPayloadKey = "content"
	// qdrantHTTPTimeout bounds every Qdrant REST request, including inference.
	qdrantHTTPTimeout = 2 * time.Minute
)

// filterPayloadIndexes lists the payload keys the CLI filters on: --doc-type
// restricts search results and --replace deletes a file's old points by source.
// Qdrant rejects filters on unindexed keys, so each needs a keyword index.
var filterPayloadIndexes = []string{"source", "doc_type"}

// CloudStore is a Qdrant vector store that delegates embedding to Qdrant Cloud
// Inference. It implements vectorstores.VectorStore.
type CloudStore struct {
	baseURL    string
	apiKey     string
	collection string
	model      string
	dimension  int
	logger     *slog.Logger
	client     *http.Client

	mu       sync.Mutex
	ensured  bool // collection exists, matches the model dimension, indexes ready
	verified bool // collection exists and matches the model dimension (search)
}

var _ vectorstores.VectorStore = (*CloudStore)(nil)

// NewCloudStore creates a store for the given collection, Cloud Inference model
// and model dimension. It performs no network I/O: the collection is created
// lazily on the first upsert. model and dimension MUST describe the same model,
// and the collection's vector size MUST equal dimension; a collection that does
// not match is refused by EnsureCollection and by search (see the constitution's
// embedding contract invariant).
func NewCloudStore(collectionName, model string, dimension int, qdrantURL url.URL, apiKey string, logger *slog.Logger) (*CloudStore, error) {
	if strings.TrimSpace(collectionName) == "" {
		return nil, fmt.Errorf("qdrant: collection name is required")
	}
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("qdrant: inference model is required")
	}
	if dimension <= 0 {
		return nil, fmt.Errorf("qdrant: embedding dimension must be positive, got %d", dimension)
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &CloudStore{
		baseURL:    strings.TrimRight(qdrantURL.String(), "/"),
		apiKey:     apiKey,
		collection: strings.TrimSpace(collectionName),
		model:      strings.TrimSpace(model),
		dimension:  dimension,
		logger:     logger,
		client:     &http.Client{Timeout: qdrantHTTPTimeout},
	}, nil
}

// AddDocuments upserts documents into Qdrant, asking Cloud Inference to embed
// each chunk. The chunk text is stored in the payload so it can be returned on
// search. It returns the point IDs in input order (empty-content documents are
// skipped), matching the vectorstores.VectorStore contract.
func (s *CloudStore) AddDocuments(ctx context.Context, docs []schema.Document, _ ...vectorstores.Option) ([]string, error) {
	if len(docs) == 0 {
		return []string{}, nil
	}
	if err := s.EnsureCollection(ctx); err != nil {
		return nil, err
	}

	points := make([]map[string]any, 0, len(docs))
	ids := make([]string, 0, len(docs))
	for _, doc := range docs {
		text := strings.TrimSpace(doc.PageContent)
		if text == "" {
			s.logger.WarnContext(ctx, "Skipping upsert for an empty document")
			continue
		}
		id := pointID(doc)
		points = append(points, map[string]any{
			"id":      id,
			"vector":  map[string]any{"text": doc.PageContent, "model": s.model},
			"payload": payloadFor(doc),
		})
		ids = append(ids, id)
	}
	if len(points) == 0 {
		return ids, nil
	}

	path := fmt.Sprintf("/collections/%s/points?wait=true", s.collection)
	status, body, err := s.request(ctx, http.MethodPut, path, map[string]any{"points": points})
	if err != nil {
		return nil, fmt.Errorf("upsert points: %w", err)
	}
	if status >= 300 {
		return nil, fmt.Errorf("upsert points: %w", qdrantStatusError(body))
	}
	return ids, nil
}

// SimilaritySearch embeds the query with Cloud Inference and returns the top-K
// most similar chunks.
func (s *CloudStore) SimilaritySearch(ctx context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]schema.Document, error) {
	scored, err := s.SimilaritySearchWithScores(ctx, query, numDocuments, opts...)
	if err != nil {
		return nil, err
	}
	docs := make([]schema.Document, len(scored))
	for i, d := range scored {
		docs[i] = d.Document
	}
	return docs, nil
}

// SimilaritySearchWithScores returns the top-K chunks together with their
// similarity scores.
func (s *CloudStore) SimilaritySearchWithScores(ctx context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]vectorstores.DocumentWithScore, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("qdrant: query is empty")
	}
	if numDocuments <= 0 {
		return nil, fmt.Errorf("qdrant: number of documents must be positive")
	}
	if err := s.ensureSearchable(ctx); err != nil {
		return nil, err
	}

	options := vectorstores.ParseOptions(opts...)
	req := map[string]any{
		"query":        map[string]any{"text": query, "model": s.model},
		"limit":        numDocuments,
		"with_payload": true,
	}
	if filter := filterFromMap(options.Filters); filter != nil {
		req["filter"] = filter
	}

	path := fmt.Sprintf("/collections/%s/points/query", s.collection)
	status, body, err := s.request(ctx, http.MethodPost, path, req)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("query points: %w", qdrantStatusError(body))
	}

	var parsed struct {
		Result struct {
			Points []struct {
				Payload map[string]any `json:"payload"`
				Score   float32        `json:"score"`
			} `json:"points"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode query response: %w", err)
	}

	docs := make([]vectorstores.DocumentWithScore, len(parsed.Result.Points))
	for i, p := range parsed.Result.Points {
		docs[i] = vectorstores.DocumentWithScore{
			Document: documentFromPayload(p.Payload),
			Score:    p.Score,
		}
	}
	return docs, nil
}

// SimilaritySearchBatch runs one search per query and returns the results in
// input order.
func (s *CloudStore) SimilaritySearchBatch(ctx context.Context, queries []string, numDocuments int, opts ...vectorstores.Option) ([][]schema.Document, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	out := make([][]schema.Document, len(queries))
	for i, q := range queries {
		docs, err := s.SimilaritySearch(ctx, q, numDocuments, opts...)
		if err != nil {
			return nil, err
		}
		out[i] = docs
	}
	return out, nil
}

// ListCollections returns every collection name in the Qdrant instance.
func (s *CloudStore) ListCollections(ctx context.Context) ([]string, error) {
	status, body, err := s.request(ctx, http.MethodGet, "/collections", nil)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("list collections: %w", qdrantStatusError(body))
	}
	var parsed struct {
		Result struct {
			Collections []struct {
				Name string `json:"name"`
			} `json:"collections"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode collections response: %w", err)
	}
	names := make([]string, len(parsed.Result.Collections))
	for i, c := range parsed.Result.Collections {
		names[i] = c.Name
	}
	return names, nil
}

// DeleteCollection drops the named collection. A missing collection is not an
// error.
func (s *CloudStore) DeleteCollection(ctx context.Context, collectionName string) error {
	return deleteCollection(ctx, s.baseURL, s.apiKey, collectionName)
}

// DeleteDocumentsByFilter deletes the points matching every key/value pair in
// filters.
func (s *CloudStore) DeleteDocumentsByFilter(ctx context.Context, filters map[string]any, _ ...vectorstores.Option) error {
	filter := filterFromMap(filters)
	if filter == nil {
		return fmt.Errorf("qdrant: cannot delete with an empty filter")
	}
	path := fmt.Sprintf("/collections/%s/points/delete?wait=true", s.collection)
	status, body, err := s.request(ctx, http.MethodPost, path, map[string]any{"filter": filter})
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("delete points: %w", qdrantStatusError(body))
	}
	return nil
}

// EnsureCollection validates that the collection exists and its vector size
// equals the configured model dimension, creating the collection with cosine
// distance, that dimension and binary quantization when it is missing, and makes
// sure the payload keys used by filters are indexed. A failure is not cached, so
// a transient error can be retried on the next call.
//
// It writes no points, so ingest calls it before any --replace deletion: a
// collection that holds a different vector space is never mutated.
func (s *CloudStore) EnsureCollection(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ensured {
		return nil
	}

	size, exists, err := s.collectionVectorSize(ctx)
	if err != nil {
		return err
	}
	if !exists {
		if err := s.createCollection(ctx); err != nil {
			return err
		}
	} else if err := s.checkDimension(size); err != nil {
		return err
	}

	if err := s.ensurePayloadIndexes(ctx); err != nil {
		return err
	}

	s.ensured = true
	s.verified = true
	return nil
}

// ensureSearchable refuses to search a collection that does not exist or whose
// vector size differs from the configured model dimension. Unlike
// EnsureCollection it never creates a collection: a search must not invent an
// empty one.
func (s *CloudStore) ensureSearchable(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.verified {
		return nil
	}

	size, exists, err := s.collectionVectorSize(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("qdrant: collection %q does not exist; ingest into it first (rag ingest --collection %s <path>)",
			s.collection, s.collection)
	}
	if err := s.checkDimension(size); err != nil {
		return err
	}

	s.verified = true
	return nil
}

// collectionVectorSize reads the size of the collection's single vector. The
// second return value reports whether the collection exists.
func (s *CloudStore) collectionVectorSize(ctx context.Context) (int, bool, error) {
	status, body, err := s.request(ctx, http.MethodGet, "/collections/"+s.collection, nil)
	if err != nil {
		return 0, false, err
	}
	switch {
	case status == http.StatusNotFound:
		return 0, false, nil
	case status >= 300:
		return 0, false, fmt.Errorf("check collection: %w", qdrantStatusError(body))
	}

	size, err := parseCollectionVectorSize(body)
	if err != nil {
		return 0, true, fmt.Errorf("check collection %q: %w", s.collection, err)
	}
	return size, true, nil
}

// checkDimension refuses a collection whose vector size differs from the
// configured model's dimension: writing to or searching it would mix vector
// spaces, which the embedding contract forbids.
func (s *CloudStore) checkDimension(size int) error {
	if size == s.dimension {
		return nil
	}
	return fmt.Errorf(
		"qdrant: collection %q stores %d-dimensional vectors but model %q has dimension %d (EMBED_DIM); "+
			"refusing to use it — pick another collection name or set EMBED_MODEL/EMBED_DIM to match",
		s.collection, size, s.model, s.dimension,
	)
}

// parseCollectionVectorSize extracts the size of the collection's single
// (unnamed) vector from a Qdrant collection-info response. Collections with
// named vectors are rejected: this CLI always writes one unnamed vector.
func parseCollectionVectorSize(body []byte) (int, error) {
	var parsed struct {
		Result struct {
			Config struct {
				Params struct {
					Vectors json.RawMessage `json:"vectors"`
				} `json:"params"`
			} `json:"config"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, fmt.Errorf("decode collection info: %w", err)
	}

	raw := bytes.TrimSpace(parsed.Result.Config.Params.Vectors)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, errors.New("collection info carries no vector configuration")
	}

	var single struct {
		Size *int `json:"size"`
	}
	if err := json.Unmarshal(raw, &single); err == nil && single.Size != nil {
		return *single.Size, nil
	}

	var named map[string]json.RawMessage
	if err := json.Unmarshal(raw, &named); err == nil && len(named) > 0 {
		return 0, fmt.Errorf("collection uses %d named vectors; this CLI requires a single unnamed vector", len(named))
	}
	return 0, fmt.Errorf("unrecognised vector configuration: %.120s", raw)
}

func (s *CloudStore) createCollection(ctx context.Context) error {
	s.logger.InfoContext(ctx, "creating Qdrant collection",
		"collection", s.collection, "model", s.model, "dim", s.dimension)

	req := map[string]any{
		"vectors": map[string]any{
			"size":     s.dimension,
			"distance": "Cosine",
		},
		// Binary quantization keeps the free-tier cluster's memory bounded while
		// original vectors stay on disk for rescoring.
		"quantization_config": map[string]any{
			"binary": map[string]any{"always_ram": true},
		},
	}
	status, body, err := s.request(ctx, http.MethodPut, "/collections/"+s.collection, req)
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("create collection: %w", qdrantStatusError(body))
	}
	return nil
}

// ensurePayloadIndexes creates a keyword index for every payload key the CLI
// filters on. The call is idempotent: Qdrant returns success when the index
// already exists. Without the indexes Qdrant rejects filtered deletes and
// searches with a 400, so a failure is reported rather than ignored.
func (s *CloudStore) ensurePayloadIndexes(ctx context.Context) error {
	for _, field := range filterPayloadIndexes {
		req := map[string]any{"field_name": field, "field_schema": "keyword"}
		path := fmt.Sprintf("/collections/%s/index?wait=true", s.collection)
		status, body, err := s.request(ctx, http.MethodPut, path, req)
		if err != nil {
			return err
		}
		if status >= 300 {
			return fmt.Errorf("create payload index %q: %w", field, qdrantStatusError(body))
		}
	}
	return nil
}

// request performs one REST call. It returns the HTTP status code and the raw
// body; a non-nil error means the call could not be made or the body could not
// be read. HTTP error statuses are left to the caller.
func (s *CloudStore) request(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, reader)
	if err != nil {
		return 0, nil, fmt.Errorf("create request: %w", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.apiKey != "" {
		req.Header.Set("api-key", s.apiKey)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("qdrant request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("read qdrant response: %w", err)
	}
	return resp.StatusCode, body, nil
}

// payloadFor copies the document metadata and adds the chunk text under
// contentPayloadKey.
func payloadFor(doc schema.Document) map[string]any {
	payload := make(map[string]any, len(doc.Metadata)+1)
	for k, v := range doc.Metadata {
		payload[k] = v
	}
	payload[contentPayloadKey] = doc.PageContent
	return payload
}

// documentFromPayload rebuilds a document from a Qdrant payload, promoting
// contentPayloadKey to the body and keeping the remaining fields as metadata.
func documentFromPayload(payload map[string]any) schema.Document {
	meta := make(map[string]any, len(payload))
	for k, v := range payload {
		meta[k] = v
	}
	content, _ := meta[contentPayloadKey].(string)
	delete(meta, contentPayloadKey)
	return schema.NewDocument(content, meta)
}

// pointID returns the deterministic point ID from the document metadata, or a
// fresh UUID when none is set.
func pointID(doc schema.Document) string {
	if id, ok := doc.Metadata["id"].(string); ok && id != "" {
		return id
	}
	return uuid.NewString()
}

// filterFromMap builds a Qdrant "must match all" filter from a key/value map.
// It returns nil for an empty map.
func filterFromMap(filters map[string]any) map[string]any {
	if len(filters) == 0 {
		return nil
	}
	must := make([]map[string]any, 0, len(filters))
	for k, v := range filters {
		must = append(must, map[string]any{
			"key":   k,
			"match": map[string]any{"value": v},
		})
	}
	return map[string]any{"must": must}
}

// qdrantStatusError extracts the error message from a Qdrant error envelope
// ({"status": {"error": "..."}}) or falls back to the raw body.
func qdrantStatusError(body []byte) error {
	var envelope struct {
		Status struct {
			Error string `json:"error"`
		} `json:"status"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Status.Error != "" {
		return errors.New(envelope.Status.Error)
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return errors.New("qdrant returned an empty error response")
	}
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	return errors.New(msg)
}
