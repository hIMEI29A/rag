// Package retrieval is the multi-collection query layer of the publishing bot.
//
// Given one natural-language query it retrieves the top-K chunks from every
// configured Qdrant collection, so a generated post can be grounded at once in
// technical material, atmospheric prose and conceptual passages that live in
// separate collections.
//
// The package performs no network I/O of its own: each collection is queried
// through a Searcher obtained from a caller-supplied Factory. That keeps the
// layer independent of the concrete store and embedding backend — the Qdrant
// Cloud store in internal/rag satisfies Searcher — and lets it be tested in
// memory, without a live cluster.
package retrieval
