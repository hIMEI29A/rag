package rag

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// fqReq records a single request seen by the fake Qdrant server.
type fqReq struct {
	Method string
	Path   string
	Query  string
	APIKey string
	Body   map[string]any
}

// fakeQdrant is a minimal in-memory stand-in for the Qdrant REST API. It records
// every request and serves canned responses so the Cloud Inference store can be
// exercised without a live cluster.
type fakeQdrant struct {
	mu sync.Mutex

	exists bool
	dim    int  // vector size of an existing collection; 0 means DefaultEmbedDim
	named  bool // report named vectors instead of one unnamed vector
	points []map[string]any
	reqs   []fqReq
}

func newFakeQdrant(t *testing.T) (*fakeQdrant, *url.URL) {
	t.Helper()
	f := &fakeQdrant{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return f, u
}

func (f *fakeQdrant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var parsed map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &parsed)
	}

	f.mu.Lock()
	f.reqs = append(f.reqs, fqReq{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		APIKey: r.Header.Get("api-key"),
		Body:   parsed,
	})
	exists := f.exists
	dim := f.dim
	named := f.named
	points := f.points
	f.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/collections":
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"result": map[string]any{"collections": []any{map[string]any{"name": "lib"}}},
			"status": "ok",
		})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/collections/"):
		if !exists {
			writeJSONResponse(w, http.StatusNotFound, map[string]any{
				"status": map[string]any{"error": "Collection `lib` doesn't exist!"},
				"result": nil,
				"time":   0,
			})
			return
		}
		writeJSONResponse(w, http.StatusOK, collectionInfoResponse(dim, named))
	case r.Method == http.MethodPut && strings.HasSuffix(path, "/points"):
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"result": map[string]any{"operation_id": 1, "status": "completed"},
			"status": "ok",
		})
	case strings.HasSuffix(path, "/points/query"):
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"result": map[string]any{"points": points},
			"status": "ok",
		})
	case strings.HasSuffix(path, "/points/delete"):
		writeJSONResponse(w, http.StatusOK, map[string]any{
			"result": map[string]any{"operation_id": 1, "status": "completed"},
			"status": "ok",
		})
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/collections/"):
		f.mu.Lock()
		f.exists = true
		f.mu.Unlock()
		writeJSONResponse(w, http.StatusOK, map[string]any{"result": true, "status": "ok"})
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/collections/"):
		f.mu.Lock()
		f.exists = false
		f.mu.Unlock()
		writeJSONResponse(w, http.StatusOK, map[string]any{"result": true, "status": "ok"})
	default:
		writeJSONResponse(w, http.StatusNotFound, map[string]any{
			"status": map[string]any{"error": "unexpected request " + r.Method + " " + path},
			"result": nil,
		})
	}
}

// fakeVectors renders the collection-info "vectors" field: one unnamed vector
// by default, or a named-vector map when named is set.
func fakeVectors(dim int, named bool) map[string]any {
	if dim == 0 {
		dim = DefaultEmbedDim
	}
	if named {
		return map[string]any{"text": map[string]any{"size": dim, "distance": "Cosine"}}
	}
	return map[string]any{"size": dim, "distance": "Cosine"}
}

// collectionInfoResponse renders a Qdrant collection-info body for handlers that
// only care about one aspect of the response.
func collectionInfoResponse(dim int, named bool) map[string]any {
	return map[string]any{
		"result": map[string]any{
			"config": map[string]any{"params": map[string]any{"vectors": fakeVectors(dim, named)}},
		},
		"status": "ok",
	}
}

// requests returns a copy of the recorded requests.
func (f *fakeQdrant) requests() []fqReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fqReq, len(f.reqs))
	copy(out, f.reqs)
	return out
}

// firstRequest returns the first recorded request with the given method and path suffix.
func (f *fakeQdrant) firstRequest(method, suffix string) (fqReq, bool) {
	for _, r := range f.requests() {
		if r.Method == method && strings.HasSuffix(r.Path, suffix) {
			return r, true
		}
	}
	return fqReq{}, false
}

func writeJSONResponse(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func newTestCloudStore(t *testing.T, f *fakeQdrant, u *url.URL) *CloudStore {
	t.Helper()
	s, err := NewCloudStore("lib", DefaultEmbedModel, DefaultEmbedDim, *u, "secret", discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewCloudStoreValidation(t *testing.T) {
	u := url.URL{Scheme: "http", Host: "127.0.0.1:6333"}
	if _, err := NewCloudStore("", DefaultEmbedModel, DefaultEmbedDim, u, "", discardLogger()); err == nil {
		t.Error("expected an error for an empty collection name")
	}
	if _, err := NewCloudStore("lib", "", DefaultEmbedDim, u, "", discardLogger()); err == nil {
		t.Error("expected an error for an empty model")
	}
	if _, err := NewCloudStore("lib", DefaultEmbedModel, 0, u, "", discardLogger()); err == nil {
		t.Error("expected an error for a non-positive dimension")
	}
}

func TestCloudStoreUpsertUsesInferenceAndStoresText(t *testing.T) {
	f, u := newFakeQdrant(t)
	store := newTestCloudStore(t, f, u)

	doc := schema.NewDocument("hello world chunk", map[string]any{
		"id":          "11111111-1111-1111-1111-111111111111",
		"source":      "docs/a.md",
		"doc_type":    "doc",
		"chunk_index": 0,
	})
	ids, err := store.AddDocuments(context.Background(), []schema.Document{doc})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("ids = %v, want the deterministic point id", ids)
	}

	// The collection is created first, with the model's dimension and cosine distance.
	create, ok := f.firstRequest(http.MethodPut, "/collections/lib")
	if !ok {
		t.Fatalf("no collection-create request; requests = %+v", f.requests())
	}
	vectors := create.Body["vectors"].(map[string]any)
	if vectors["distance"] != "Cosine" {
		t.Errorf("distance = %v, want Cosine", vectors["distance"])
	}
	if vectors["size"] != float64(DefaultEmbedDim) {
		t.Errorf("size = %v, want %d", vectors["size"], DefaultEmbedDim)
	}

	// The upsert carries a server-side inference document and the chunk text in
	// the payload (inference input is not persisted by Qdrant).
	upsert, ok := f.firstRequest(http.MethodPut, "/collections/lib/points")
	if !ok {
		t.Fatalf("no upsert request; requests = %+v", f.requests())
	}
	if upsert.Query != "wait=true" {
		t.Errorf("upsert query = %q, want wait=true", upsert.Query)
	}
	if upsert.APIKey != "secret" {
		t.Errorf("api-key = %q, want secret", upsert.APIKey)
	}
	points := upsert.Body["points"].([]any)
	if len(points) != 1 {
		t.Fatalf("points = %d, want 1", len(points))
	}
	point := points[0].(map[string]any)
	if point["id"] != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("point id = %v", point["id"])
	}
	vector := point["vector"].(map[string]any)
	if vector["text"] != "hello world chunk" {
		t.Errorf("inference text = %v, want the chunk text", vector["text"])
	}
	if vector["model"] != DefaultEmbedModel {
		t.Errorf("inference model = %v, want %s", vector["model"], DefaultEmbedModel)
	}
	payload := point["payload"].(map[string]any)
	if payload["content"] != "hello world chunk" {
		t.Errorf("payload content = %v, want the chunk text", payload["content"])
	}
	if payload["source"] != "docs/a.md" || payload["doc_type"] != "doc" {
		t.Errorf("payload metadata missing: %#v", payload)
	}
}

func TestCloudStoreReusesExistingCollection(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	store := newTestCloudStore(t, f, u)

	if _, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.firstRequest(http.MethodPut, "/collections/lib"); ok {
		t.Error("existing collection must not be recreated")
	}
}

func TestCloudStoreRejectsDimensionMismatchOnIngest(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.dim = 1024
	store := newTestCloudStore(t, f, u)

	_, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	})
	if err == nil || !strings.Contains(err.Error(), "1024") || !strings.Contains(err.Error(), "384") {
		t.Fatalf("err = %v, want a dimension-mismatch error naming both sizes", err)
	}
	if _, ok := f.firstRequest(http.MethodPut, "/collections/lib/points"); ok {
		t.Error("no upsert may be attempted against a mismatched collection")
	}
	if _, ok := f.firstRequest(http.MethodPut, "/collections/lib/index"); ok {
		t.Error("no payload index may be created on a mismatched collection")
	}
}

func TestCloudStoreRejectsDimensionMismatchOnSearch(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.dim = 96
	store := newTestCloudStore(t, f, u)

	_, err := store.SimilaritySearch(context.Background(), "q", 1)
	if err == nil || !strings.Contains(err.Error(), "96") || !strings.Contains(err.Error(), "384") {
		t.Fatalf("err = %v, want a dimension-mismatch error naming both sizes", err)
	}
	if _, ok := f.firstRequest(http.MethodPost, "/points/query"); ok {
		t.Error("no query may be sent to a mismatched collection")
	}
}

func TestCloudStoreSearchMissingCollection(t *testing.T) {
	f, u := newFakeQdrant(t) // collection does not exist
	store := newTestCloudStore(t, f, u)

	_, err := store.SimilaritySearch(context.Background(), "q", 1)
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want a missing-collection error", err)
	}
	if _, ok := f.firstRequest(http.MethodPost, "/points/query"); ok {
		t.Error("no query may be sent to a missing collection")
	}
	if _, ok := f.firstRequest(http.MethodPut, "/collections/lib"); ok {
		t.Error("search must not create a collection")
	}
}

func TestCloudStoreRejectsNamedVectors(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.named = true
	store := newTestCloudStore(t, f, u)

	_, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	})
	if err == nil || !strings.Contains(err.Error(), "named vectors") {
		t.Fatalf("err = %v, want a named-vectors error", err)
	}
}

func TestParseCollectionVectorSize(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    int
		wantErr string
	}{
		{
			name: "single unnamed vector",
			body: `{"result":{"config":{"params":{"vectors":{"size":384,"distance":"Cosine"}}}}}`,
			want: 384,
		},
		{
			name:    "named vectors",
			body:    `{"result":{"config":{"params":{"vectors":{"text":{"size":96,"distance":"Cosine"}}}}}}`,
			wantErr: "named vectors",
		},
		{
			name:    "no vector configuration",
			body:    `{"result":{"config":{"params":{}}}}`,
			wantErr: "no vector configuration",
		},
		{
			name:    "malformed response",
			body:    `{`,
			wantErr: "decode collection info",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCollectionVectorSize([]byte(tc.body))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("size = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCloudStoreCreatesFilterPayloadIndexes(t *testing.T) {
	f, u := newFakeQdrant(t)
	store := newTestCloudStore(t, f, u)

	if _, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	}); err != nil {
		t.Fatal(err)
	}

	got := make(map[string]bool, len(filterPayloadIndexes))
	for _, r := range f.requests() {
		if r.Method != http.MethodPut || !strings.HasSuffix(r.Path, "/collections/lib/index") {
			continue
		}
		if r.Query != "wait=true" {
			t.Errorf("index query = %q, want wait=true", r.Query)
		}
		if r.Body["field_schema"] != "keyword" {
			t.Errorf("field_schema = %v, want keyword", r.Body["field_schema"])
		}
		field, _ := r.Body["field_name"].(string)
		got[field] = true
	}
	for _, want := range filterPayloadIndexes {
		if !got[want] {
			t.Errorf("no payload index for %q; requests = %+v", want, f.requests())
		}
	}
}

func TestCloudStorePayloadIndexError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/index"):
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{
				"status": map[string]any{"error": "index quota exceeded"},
				"result": nil,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/collections/"):
			writeJSONResponse(w, http.StatusOK, collectionInfoResponse(0, false))
		default:
			writeJSONResponse(w, http.StatusOK, map[string]any{"result": true, "status": "ok"})
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	store := newTestCloudStore(t, &fakeQdrant{}, u)

	_, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	})
	if err == nil || !strings.Contains(err.Error(), "index quota exceeded") {
		t.Fatalf("err = %v, want the index error", err)
	}
}

func TestCloudStoreSkipsEmptyContent(t *testing.T) {
	f, u := newFakeQdrant(t)
	store := newTestCloudStore(t, f, u)

	ids, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("   ", map[string]any{"id": "a"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 0 {
		t.Errorf("ids = %v, want none for empty content", ids)
	}
	if _, ok := f.firstRequest(http.MethodPut, "/collections/lib/points"); ok {
		t.Error("no upsert expected when every document is empty")
	}
}

func TestCloudStoreSimilaritySearch(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.points = []map[string]any{
		{
			"id":    "p1",
			"score": 0.91,
			"payload": map[string]any{
				"content":  "retrieved chunk",
				"source":   "docs/a.md",
				"doc_type": "doc",
			},
		},
	}
	store := newTestCloudStore(t, f, u)

	docs, err := store.SimilaritySearch(context.Background(), "how to configure", 5,
		vectorstores.WithFilters(map[string]any{"doc_type": "doc"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("docs = %d, want 1", len(docs))
	}
	if docs[0].PageContent != "retrieved chunk" {
		t.Errorf("PageContent = %q, want the payload content", docs[0].PageContent)
	}
	if docs[0].Metadata["source"] != "docs/a.md" || docs[0].Metadata["doc_type"] != "doc" {
		t.Errorf("metadata missing: %#v", docs[0].Metadata)
	}
	if _, ok := docs[0].Metadata[contentPayloadKey]; ok {
		t.Error("content must be promoted to PageContent, not duplicated in metadata")
	}
	for _, r := range f.requests() {
		if r.Method == http.MethodPut {
			t.Errorf("search must not write: %s %s", r.Method, r.Path)
		}
	}

	search, ok := f.firstRequest(http.MethodPost, "/points/query")
	if !ok {
		t.Fatalf("no query request; requests = %+v", f.requests())
	}
	q := search.Body["query"].(map[string]any)
	if q["text"] != "how to configure" || q["model"] != DefaultEmbedModel {
		t.Errorf("query = %#v", q)
	}
	if search.Body["limit"] != float64(5) {
		t.Errorf("limit = %v, want 5", search.Body["limit"])
	}
	if search.Body["with_payload"] != true {
		t.Errorf("with_payload = %v, want true", search.Body["with_payload"])
	}
	filter := search.Body["filter"].(map[string]any)
	must := filter["must"].([]any)
	if len(must) != 1 {
		t.Fatalf("filter must = %#v", must)
	}
	cond := must[0].(map[string]any)
	if cond["key"] != "doc_type" {
		t.Errorf("filter key = %v, want doc_type", cond["key"])
	}
	if cond["match"].(map[string]any)["value"] != "doc" {
		t.Errorf("filter match = %#v", cond["match"])
	}
}

func TestCloudStoreSimilaritySearchNoFilter(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	store := newTestCloudStore(t, f, u)

	if _, err := store.SimilaritySearch(context.Background(), "q", 3); err != nil {
		t.Fatal(err)
	}
	search, _ := f.firstRequest(http.MethodPost, "/points/query")
	if _, ok := search.Body["filter"]; ok {
		t.Errorf("no filter expected: %#v", search.Body)
	}
}

func TestCloudStoreSimilaritySearchWithScores(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.points = []map[string]any{
		{"id": "p1", "score": 0.75, "payload": map[string]any{"content": "hit"}},
	}
	store := newTestCloudStore(t, f, u)

	docs, err := store.SimilaritySearchWithScores(context.Background(), "q", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 || docs[0].Document.PageContent != "hit" {
		t.Fatalf("docs = %#v", docs)
	}
	if docs[0].Score != 0.75 {
		t.Errorf("score = %v, want 0.75", docs[0].Score)
	}
}

func TestCloudStoreSimilaritySearchBatch(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	f.points = []map[string]any{{"id": "p1", "score": 0.5, "payload": map[string]any{"content": "hit"}}}
	store := newTestCloudStore(t, f, u)

	batches, err := store.SimilaritySearchBatch(context.Background(), []string{"a", "b"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || len(batches[0]) != 1 {
		t.Fatalf("batches = %#v", batches)
	}
}

func TestCloudStoreListCollections(t *testing.T) {
	f, u := newFakeQdrant(t)
	store := newTestCloudStore(t, f, u)

	names, err := store.ListCollections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 1 || names[0] != "lib" {
		t.Errorf("names = %v, want [lib]", names)
	}
}

func TestCloudStoreDeleteCollection(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	store := newTestCloudStore(t, f, u)

	if err := store.DeleteCollection(context.Background(), "lib"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.firstRequest(http.MethodDelete, "/collections/lib"); !ok {
		t.Error("expected a delete-collection request")
	}
}

func TestCloudStoreDeleteDocumentsByFilter(t *testing.T) {
	f, u := newFakeQdrant(t)
	f.exists = true
	store := newTestCloudStore(t, f, u)

	if err := store.DeleteDocumentsByFilter(context.Background(), map[string]any{"source": "docs/a.md"}); err != nil {
		t.Fatal(err)
	}
	del, ok := f.firstRequest(http.MethodPost, "/points/delete")
	if !ok {
		t.Fatal("expected a delete-points request")
	}
	must := del.Body["filter"].(map[string]any)["must"].([]any)
	if must[0].(map[string]any)["key"] != "source" {
		t.Errorf("filter key = %#v", must[0])
	}
}

func TestCloudStoreUpsertError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/points"):
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{
				"status": map[string]any{"error": "Wrong input: vector dimension error"},
				"result": nil,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/collections/"):
			writeJSONResponse(w, http.StatusOK, collectionInfoResponse(0, false))
		default:
			writeJSONResponse(w, http.StatusOK, map[string]any{"result": true, "status": "ok"})
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	store := newTestCloudStore(t, &fakeQdrant{}, u)

	_, err := store.AddDocuments(context.Background(), []schema.Document{
		schema.NewDocument("text", map[string]any{"id": "a"}),
	})
	if err == nil || !strings.Contains(err.Error(), "vector dimension error") {
		t.Fatalf("err = %v, want the Qdrant error message", err)
	}
}

func TestCloudStoreSearchError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/points/query") {
			writeJSONResponse(w, http.StatusInternalServerError, map[string]any{
				"status": map[string]any{"error": "boom"},
				"result": nil,
			})
			return
		}
		writeJSONResponse(w, http.StatusOK, map[string]any{"result": true, "status": "ok"})
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	store := newTestCloudStore(t, &fakeQdrant{}, u)

	if _, err := store.SimilaritySearch(context.Background(), "q", 1); err == nil {
		t.Fatal("expected a search error")
	}
}
