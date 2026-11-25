// Command rag is the collection creator CLI: it ingests books and technical
// documentation into a Qdrant collection and runs semantic search over it.
//
// It contains no business logic. Environment loading, logging and command
// dispatch live in the shared core (internal/rag); this binary only wires the
// process to it.
package main

import "github.com/hIMEI29A/rag/internal/rag"

func main() {
	rag.Main()
}
