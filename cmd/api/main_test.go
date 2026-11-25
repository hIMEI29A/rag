package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewHandlerPlaceholders(t *testing.T) {
	h := newHandler()
	for _, path := range []string{"/api/post", "/api/webhook"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s status = %d, want %d", path, rec.Code, http.StatusNotImplemented)
		}
	}
}

func TestPortDefault(t *testing.T) {
	t.Setenv("PORT", "")
	if got := port(); got != defaultPort {
		t.Errorf("port() with empty PORT = %q, want %q", got, defaultPort)
	}
	t.Setenv("PORT", "8080")
	if got := port(); got != "8080" {
		t.Errorf("port() = %q, want 8080", got)
	}
}
