package rag

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// mustParseURL parses raw as an absolute URL or fails the test.
func mustParseURL(t *testing.T, raw string) url.URL {
	t.Helper()

	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	return *parsed
}

func TestNewPingerRejectsEmptyURL(t *testing.T) {
	t.Parallel()

	if _, err := NewPinger(url.URL{}, "key"); err == nil {
		t.Fatal("NewPinger() error = nil, want an error for an empty URL")
	}
}

func TestPingerPingSendsAuthenticatedGet(t *testing.T) {
	t.Parallel()

	const apiKey = "test-qdrant-key"

	var (
		gotMethod string
		gotPath   string
		gotKey    string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotKey = r.Header.Get("api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pinger, err := NewPinger(mustParseURL(t, srv.URL), apiKey)
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	if err := pinger.Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v, want nil", err)
	}

	if gotMethod != http.MethodGet {
		t.Errorf("method = %q, want %q", gotMethod, http.MethodGet)
	}
	if gotPath != "/collections" {
		t.Errorf("path = %q, want %q", gotPath, "/collections")
	}
	if gotKey != apiKey {
		t.Errorf("api-key header = %q, want %q", gotKey, apiKey)
	}
}

func TestPingerPingOmitsAPIKeyWhenEmpty(t *testing.T) {
	t.Parallel()

	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pinger, err := NewPinger(mustParseURL(t, srv.URL), "")
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	if err := pinger.Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v, want nil", err)
	}
	if gotKey != "" {
		t.Errorf("api-key header = %q, want it absent when no key is configured", gotKey)
	}
}

func TestPingerPingNon2xxIsError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	pinger, err := NewPinger(mustParseURL(t, srv.URL), "key")
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	if err := pinger.Ping(context.Background()); err == nil {
		t.Fatal("Ping() error = nil, want an error for a 500 response")
	}
}

func TestPingerPingTransportError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := mustParseURL(t, srv.URL)
	srv.Close()

	pinger, err := NewPinger(baseURL, "key")
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	if err := pinger.Ping(context.Background()); err == nil {
		t.Fatal("Ping() error = nil, want an error for a closed server")
	}
}

func TestPingerPingCancelledContext(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	pinger, err := NewPinger(mustParseURL(t, srv.URL), "key")
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := pinger.Ping(ctx); err == nil {
		t.Fatal("Ping() error = nil, want an error for a cancelled context")
	}
}

func TestPingerErrorDoesNotLeakAPIKey(t *testing.T) {
	t.Parallel()

	const apiKey = "secret-qdrant-key"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	pinger, err := NewPinger(mustParseURL(t, srv.URL), apiKey)
	if err != nil {
		t.Fatalf("NewPinger() error = %v, want nil", err)
	}

	err = pinger.Ping(context.Background())
	if err == nil {
		t.Fatal("Ping() error = nil, want an error")
	}
	if strings.Contains(err.Error(), apiKey) {
		t.Errorf("error %q leaks the API key", err)
	}
}
