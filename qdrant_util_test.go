package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeletePointsBySourceValidation(t *testing.T) {
	ctx := context.Background()
	if err := deletePointsBySource(ctx, "", "", "lib", "src"); err == nil {
		t.Error("expected error for empty base URL")
	}
	if err := deletePointsBySource(ctx, "http://x", "", "", "src"); err == nil {
		t.Error("expected error for empty collection")
	}
}

func TestDeletePointsBySourceSuccess(t *testing.T) {
	var (
		method string
		path   string
		query  string
		apiKey string
		body   map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, query = r.Method, r.URL.Path, r.URL.RawQuery
		apiKey = r.Header.Get("api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	err := deletePointsBySource(context.Background(), srv.URL, "secret", "lib", "docs/a.md")
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPost {
		t.Errorf("method = %s, want POST", method)
	}
	if path != "/collections/lib/points/delete" {
		t.Errorf("path = %s", path)
	}
	if query != "wait=true" {
		t.Errorf("query = %s", query)
	}
	if apiKey != "secret" {
		t.Errorf("api-key = %q, want secret", apiKey)
	}

	filter, ok := body["filter"].(map[string]any)
	if !ok {
		t.Fatalf("body has no filter: %#v", body)
	}
	must, _ := filter["must"].([]any)
	if len(must) != 1 {
		t.Fatalf("must = %#v", must)
	}
	cond := must[0].(map[string]any)
	if cond["key"] != "source" {
		t.Errorf("filter key = %v, want source", cond["key"])
	}
	match, _ := cond["match"].(map[string]any)
	if match["value"] != "docs/a.md" {
		t.Errorf("match value = %v, want docs/a.md", match["value"])
	}
}

func TestDeletePointsBySourceNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if err := deletePointsBySource(context.Background(), srv.URL, "", "lib", "x"); err != nil {
		t.Fatalf("404 should be treated as nothing to delete, got %v", err)
	}
}

func TestDeletePointsBySourceServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	err := deletePointsBySource(context.Background(), srv.URL, "", "lib", "x")
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("err = %v, want status 500", err)
	}
}

func TestDeletePointsBySourceRequestError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	if err := deletePointsBySource(context.Background(), url, "", "lib", "x"); err == nil {
		t.Fatal("expected a request error for an unreachable server")
	}
}

func TestDeleteCollection(t *testing.T) {
	var (
		method string
		path   string
		apiKey string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, apiKey = r.Method, r.URL.Path, r.Header.Get("api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := deleteCollection(context.Background(), srv.URL, "key", "lib"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", method)
	}
	if path != "/collections/lib" {
		t.Errorf("path = %s", path)
	}
	if apiKey != "key" {
		t.Errorf("api-key = %q", apiKey)
	}
}

func TestDeleteCollectionNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	if err := deleteCollection(context.Background(), srv.URL, "", "lib"); err != nil {
		t.Fatalf("404 should be idempotent, got %v", err)
	}
}

func TestDeleteCollectionServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	err := deleteCollection(context.Background(), srv.URL, "", "lib")
	if err == nil || !strings.Contains(err.Error(), "status 502") {
		t.Fatalf("err = %v, want status 502", err)
	}
}

func TestDeleteCollectionRequestError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	if err := deleteCollection(context.Background(), url, "", "lib"); err == nil {
		t.Fatal("expected a request error for an unreachable server")
	}
}
