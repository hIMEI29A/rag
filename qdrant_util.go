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
	defer resp.Body.Close()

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
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("delete collection failed: status %d", resp.StatusCode)
	}

	return nil
}
