// retrieval.go implements the collection-agnostic query engine: it runs the
// same similarity query against each configured collection and returns the
// top-K chunks per collection through an injected Factory.
package retrieval

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/sevigo/goframe/schema"
	"github.com/sevigo/goframe/vectorstores"
)

// DefaultLimit is the number of documents retrieved from each collection when
// WithLimit is not given.
const DefaultLimit = 5

// Searcher is the subset of a vector store the retrieval layer needs: the
// top-K documents most similar to a query. A vectorstores.VectorStore — for
// example the Qdrant Cloud store in internal/rag — satisfies it.
type Searcher interface {
	SimilaritySearch(ctx context.Context, query string, numDocuments int, opts ...vectorstores.Option) ([]schema.Document, error)
}

// Factory opens a Searcher for a named Qdrant collection. Implementations are
// supplied by the caller, so a Retriever carries no endpoint, model or
// credential of its own. A Factory MUST be safe for concurrent use.
type Factory func(collection string) (Searcher, error)

// Result holds the documents retrieved from one collection.
type Result struct {
	// Collection is the Qdrant collection the documents came from.
	Collection string
	// Documents are the retrieved chunks, most similar first. It is empty when
	// the collection matched nothing.
	Documents []schema.Document
}

// Retriever queries several collections with the same query. It is safe for
// concurrent use once constructed: concurrent Retrieve calls share only the
// immutable Factory, logger and limit.
type Retriever struct {
	open   Factory
	logger *slog.Logger
	limit  int
}

// Option configures a Retriever.
type Option func(*Retriever)

// WithLimit sets the number of documents retrieved from each collection. New
// rejects a non-positive limit.
func WithLimit(n int) Option {
	return func(r *Retriever) { r.limit = n }
}

// WithLogger sets the logger used for diagnostics; a nil logger restores the
// default (slog.Default).
func WithLogger(l *slog.Logger) Option {
	return func(r *Retriever) { r.logger = l }
}

// New builds a Retriever over the given Factory. open is required and the
// default limit is DefaultLimit documents per collection. It returns an error
// for a nil factory or a non-positive limit, so a misconfigured retriever fails
// at construction rather than at the first query.
func New(open Factory, opts ...Option) (*Retriever, error) {
	if open == nil {
		return nil, fmt.Errorf("retrieval: factory is required")
	}

	r := &Retriever{open: open, logger: slog.Default(), limit: DefaultLimit}
	for _, opt := range opts {
		opt(r)
	}
	if r.limit <= 0 {
		return nil, fmt.Errorf("retrieval: limit must be positive, got %d", r.limit)
	}
	if r.logger == nil {
		r.logger = slog.Default()
	}
	return r, nil
}

// Retrieve queries every collection in order with the same query and returns
// one Result per collection. The query is trimmed; an empty query or an empty
// collection list is an error.
//
// The first collection that cannot be opened or queried aborts the retrieval
// and the returned error names that collection. No partial result is returned,
// so a caller never grounds a post in a silently truncated context set.
func (r *Retriever) Retrieve(ctx context.Context, query string, collections []string) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("retrieval: query is empty")
	}
	if len(collections) == 0 {
		return nil, fmt.Errorf("retrieval: no collections given")
	}

	results := make([]Result, 0, len(collections))
	for _, name := range collections {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("retrieval: collection name is empty")
		}

		docs, err := r.search(ctx, name, query)
		if err != nil {
			return nil, err
		}
		results = append(results, Result{Collection: name, Documents: docs})
	}
	return results, nil
}

// search opens and queries a single collection. It checks the context before
// opening so a cancelled request performs no work.
func (r *Retriever) search(ctx context.Context, collection, query string) ([]schema.Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	searcher, err := r.open(collection)
	if err != nil {
		return nil, fmt.Errorf("retrieval: open collection %q: %w", collection, err)
	}
	if searcher == nil {
		return nil, fmt.Errorf("retrieval: open collection %q: factory returned no searcher", collection)
	}

	docs, err := searcher.SimilaritySearch(ctx, query, r.limit)
	if err != nil {
		return nil, fmt.Errorf("retrieval: query collection %q: %w", collection, err)
	}
	if len(docs) == 0 {
		r.logger.WarnContext(ctx, "retrieval: no documents matched", "collection", collection)
	}
	return docs, nil
}
