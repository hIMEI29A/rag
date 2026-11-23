// qdrant_util.go contains low-level helpers that talk to Qdrant's REST API
// directly, bypassing the sevigo/goframe vectorstore wrapper.
//
// The goframe qdrant store exposes only document-oriented operations
// (AddDocuments, SimilaritySearch, etc.) and does not surface point-level
// deletion or collection management. Two operations are needed by the
// indexer that fall outside that surface:
//
//   - deletePointsBySource removes all points whose payload "source"
//     matches a given relative file path. This is used by incremental
//     reindexing (rag index --changed) so that re-committing a modified
//     file replaces its old chunks instead of appending duplicates.
//
//   - deleteCollection drops the entire collection. This is used by
//     rag index --recreate to perform a clean rebuild.
//
// Both helpers use net/http with a short timeout and honour the QDRANT_HOST
// (base URL) and QDRANT_API_KEY (api-key header) environment variables,
// matching the conventions of the rest of the package. They return nil on
// a 404 from deleteCollection so that --recreate is idempotent on a fresh
// cluster. Keep these helpers thin: any richer filtering logic belongs in
// the indexer, and if goframe ever exposes these operations natively these
// functions should be replaced by the upstream API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type qdrantFilter struct {
	Must []qdrantCondition `json:"must"`
}

type qdrantCondition struct {
	Key   string      `json:"key"`
	Match qdrantMatch `json:"match"`
}

type qdrantMatch struct {
	Value string `json:"value"`
}

func deletePointsBySource(ctx context.Context, baseURL, apiKey, collection, source string) error {
	if baseURL == "" || collection == "" {
		return fmt.Errorf("qdrant url or collection is empty")
	}

	payload := map[string]any{
		"filter": qdrantFilter{
			Must: []qdrantCondition{
				{
					Key:   "source",
					Match: qdrantMatch{Value: source},
				},
			},
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal delete filter: %w", err)
	}

	url := fmt.Sprintf("%s/collections/%s/points/delete?wait=true", baseURL, collection)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create delete request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("api-key", apiKey)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("delete request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		// Nothing to delete yet (e.g. the collection does not exist).
		return nil
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("delete points failed: status %d", resp.StatusCode)
	}

	return nil
}

func deleteCollection(ctx context.Context, baseURL, apiKey, collection string) error {
	url := fmt.Sprintf("%s/collections/%s", baseURL, collection)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("create delete collection request: %w", err)
	}
	if apiKey != "" {
		req.Header.Set("api-key", apiKey)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("delete collection request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("delete collection failed: status %d", resp.StatusCode)
	}

	return nil
}
