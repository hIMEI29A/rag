// retrieval_test.go exercises the multi-collection retrieval layer with an
// in-memory Searcher stub, so no live Qdrant cluster is required.
package retrieval_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"

	"github.com/hIMEI29A/rag/internal/rag"
	"github.com/hIMEI29A/rag/internal/retrieval"
)

// The real Qdrant Cloud store must satisfy the retrieval seam. If the store's
// search signature ever drifts, wiring it into the retriever would silently
// stop compiling; this assertion fails the build instead.
var _ retrieval.Searcher = (*rag.CloudStore)(nil)

// stubSearcher records every search it receives and returns canned documents.
type stubSearcher struct {
	mu    sync.Mutex
	docs  []schema.Document
	err   error
	calls []call
}

type call struct {
	query string
	limit int
}

func (s *stubSearcher) SimilaritySearch(_ context.Context, query string, numDocuments int, _ ...vectorstores.Option) ([]schema.Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call{query: query, limit: numDocuments})
	if s.err != nil {
		return nil, s.err
	}
	return s.docs, nil
}

func (s *stubSearcher) recorded() []call {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]call, len(s.calls))
	copy(out, s.calls)
	return out
}

// stubFactory opens a canned Searcher per collection, or fails for the
// collections configured in failOpen.
type stubFactory struct {
	searchers map[string]*stubSearcher
	failOpen  map[string]error
}

func (f *stubFactory) open(collection string) (retrieval.Searcher, error) {
	if err := f.failOpen[collection]; err != nil {
		return nil, err
	}
	s, ok := f.searchers[collection]
	if !ok {
		return nil, errors.New("unknown collection " + collection)
	}
	return s, nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRetrieveQueriesEveryCollectionInOrder(t *testing.T) {
	tech := &stubSearcher{docs: []schema.Document{schema.NewDocument("tech chunk", map[string]any{"source": "a.md"})}}
	cyber := &stubSearcher{docs: []schema.Document{schema.NewDocument("cyber chunk", nil)}}
	philo := &stubSearcher{docs: []schema.Document{schema.NewDocument("philo chunk", nil)}}
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech, "cyber": cyber, "philo": philo}}

	r, err := retrieval.New(f.open, retrieval.WithLimit(3), retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}

	got, err := r.Retrieve(context.Background(), "  how to design an API  ", []string{"tech", "cyber", "philo"})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"tech", "cyber", "philo"}
	if len(got) != len(want) {
		t.Fatalf("results = %d, want %d", len(got), len(want))
	}
	for i, name := range want {
		if got[i].Collection != name {
			t.Errorf("result[%d].Collection = %q, want %q", i, got[i].Collection, name)
		}
		if len(got[i].Documents) != 1 {
			t.Errorf("result[%d] documents = %d, want 1", i, len(got[i].Documents))
		}
	}
	if got[0].Documents[0].PageContent != "tech chunk" {
		t.Errorf("first document = %q, want the tech chunk", got[0].Documents[0].PageContent)
	}

	for _, s := range []*stubSearcher{tech, cyber, philo} {
		calls := s.recorded()
		if len(calls) != 1 {
			t.Fatalf("searcher called %d times, want 1", len(calls))
		}
		if calls[0].query != "how to design an API" {
			t.Errorf("query = %q, want the trimmed query", calls[0].query)
		}
		if calls[0].limit != 3 {
			t.Errorf("limit = %d, want 3", calls[0].limit)
		}
	}
}

func TestRetrieveDefaultsLimit(t *testing.T) {
	tech := &stubSearcher{}
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech}}

	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retrieve(context.Background(), "q", []string{"tech"}); err != nil {
		t.Fatal(err)
	}
	if calls := tech.recorded(); calls[0].limit != retrieval.DefaultLimit {
		t.Errorf("limit = %d, want the default %d", calls[0].limit, retrieval.DefaultLimit)
	}
}

func TestRetrieveEmptyQueryErrors(t *testing.T) {
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": {}}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retrieve(context.Background(), "   ", []string{"tech"}); err == nil {
		t.Fatal("expected an error for an empty query")
	}
}

func TestRetrieveNoCollectionsErrors(t *testing.T) {
	f := &stubFactory{}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retrieve(context.Background(), "q", nil); err == nil {
		t.Fatal("expected an error when no collections are given")
	}
}

func TestRetrieveEmptyCollectionNameErrors(t *testing.T) {
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": {}}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retrieve(context.Background(), "q", []string{"tech", "  "}); err == nil {
		t.Fatal("expected an error for an empty collection name")
	}
}

func TestRetrieveWrapsOpenError(t *testing.T) {
	f := &stubFactory{failOpen: map[string]error{"tech": errors.New("boom")}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Retrieve(context.Background(), "q", []string{"tech"})
	if err == nil {
		t.Fatal("expected the open error")
	}
	if !strings.Contains(err.Error(), "tech") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v, want it to name the collection and the cause", err)
	}
}

func TestRetrieveWrapsSearchError(t *testing.T) {
	tech := &stubSearcher{err: errors.New("inference throttled")}
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Retrieve(context.Background(), "q", []string{"tech"})
	if err == nil {
		t.Fatal("expected the search error")
	}
	if !strings.Contains(err.Error(), "tech") || !strings.Contains(err.Error(), "inference throttled") {
		t.Errorf("err = %v, want it to name the collection and the cause", err)
	}
}

func TestRetrieveEmptyResultKeepsCollection(t *testing.T) {
	tech := &stubSearcher{} // no documents
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Retrieve(context.Background(), "q", []string{"tech"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Collection != "tech" || len(got[0].Documents) != 0 {
		t.Errorf("results = %#v, want one empty tech result", got)
	}
}

func TestRetrieveHonoursContextCancellation(t *testing.T) {
	tech := &stubSearcher{}
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(discardLogger()))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Retrieve(ctx, "q", []string{"tech"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(tech.recorded()) != 0 {
		t.Error("no search may run for a cancelled context")
	}
}

func TestNewRejectsNilFactory(t *testing.T) {
	if _, err := retrieval.New(nil); err == nil {
		t.Fatal("expected an error for a nil factory")
	}
}

func TestNewRejectsNonPositiveLimit(t *testing.T) {
	f := &stubFactory{}
	for _, n := range []int{0, -1} {
		if _, err := retrieval.New(f.open, retrieval.WithLimit(n)); err == nil {
			t.Errorf("expected an error for limit %d", n)
		}
	}
}

func TestWithLoggerNilUsesDefault(t *testing.T) {
	tech := &stubSearcher{}
	f := &stubFactory{searchers: map[string]*stubSearcher{"tech": tech}}
	r, err := retrieval.New(f.open, retrieval.WithLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Retrieve(context.Background(), "q", []string{"tech"}); err != nil {
		t.Fatal(err)
	}
}
