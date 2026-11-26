// llm_test.go exercises the OpenAI-compatible client against an httptest server,
// so no live inference provider is contacted and no credential leaves the
// process.
package llm_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hIMEI29A/rag/internal/llm"
	"github.com/hIMEI29A/rag/internal/prompt"
)

// testKey is a fake credential; it stands in for an environment value and pins
// that the client sends it verbatim and never leaks it.
const testKey = "test-api-key"

// newTestClient builds a client pointed at base with a fake credential.
func newTestClient(t *testing.T, base string, opts ...llm.Option) *llm.Client {
	t.Helper()

	opts = append([]llm.Option{
		llm.WithBaseURL(base),
		llm.WithModel("test-model"),
		llm.WithAPIKey(testKey),
	}, opts...)
	c, err := llm.New(opts...)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return c
}

// completion writes a minimal well-formed chat-completions response.
func completion(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	body, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"message": map[string]any{"role": "assistant", "content": content}},
		},
	})
	_, _ = w.Write(body)
}

func TestGenerateSuccessAndRequestShape(t *testing.T) {
	var (
		gotMethod      string
		gotPath        string
		gotAuth        string
		gotContentType string
		gotBody        []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		completion(w, "  hello world  ")
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, llm.WithHTTPClient(srv.Client()))

	got, err := c.Generate(context.Background(), prompt.Prompt{System: "be brief", User: "say hi"})
	if err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}
	if got != "hello world" {
		t.Errorf("Generate() = %q, want %q", got, "hello world")
	}

	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want %q", gotMethod, http.MethodPost)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("request path = %q, want %q", gotPath, "/chat/completions")
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer "+testKey)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}

	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("request body is not valid JSON: %v", err)
	}
	if req.Model != "test-model" {
		t.Errorf("request model = %q, want %q", req.Model, "test-model")
	}
	if len(req.Messages) != 2 {
		t.Fatalf("request messages = %d, want 2", len(req.Messages))
	}
	if req.Messages[0].Role != "system" || req.Messages[0].Content != "be brief" {
		t.Errorf("messages[0] = %+v, want {system be brief}", req.Messages[0])
	}
	if req.Messages[1].Role != "user" || req.Messages[1].Content != "say hi" {
		t.Errorf("messages[1] = %+v, want {user say hi}", req.Messages[1])
	}
}

func TestGenerateOmitsEmptySystem(t *testing.T) {
	var roles []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		for _, m := range req.Messages {
			roles = append(roles, m.Role)
		}
		completion(w, "ok")
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"}); err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}
	if len(roles) != 1 || roles[0] != "user" {
		t.Errorf("message roles = %v, want a single user message", roles)
	}
}

func TestGenerateNon2xxError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"invalid credentials"}`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	_, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"})
	if err == nil {
		t.Fatal("Generate() error = nil, want a non-nil error")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want it to name the status code", err)
	}
	if !strings.Contains(err.Error(), "invalid credentials") {
		t.Errorf("error = %q, want it to include the response body", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("error leaked the API key: %q", err)
	}
}

func TestGenerateMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"}); err == nil {
		t.Fatal("Generate() error = nil, want a JSON decode error")
	}
}

func TestGenerateNoChoicesError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"}); err == nil {
		t.Fatal("Generate() with no choices = nil error, want an error")
	}
}

func TestGenerateEmptyCompletionError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		completion(w, "   ")
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"}); err == nil {
		t.Fatal("Generate() with empty content = nil error, want an error")
	}
}

func TestGenerateContextCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, llm.WithHTTPClient(srv.Client()))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.Generate(ctx, prompt.Prompt{User: "hi"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Generate() error = %v, want context.Canceled", err)
	}
}

func TestGenerateEmptyUserErrorsWithoutRequest(t *testing.T) {
	called := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		completion(w, "should not happen")
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.Generate(context.Background(), prompt.Prompt{System: "s"}); err == nil {
		t.Fatal("Generate() with an empty user prompt = nil error, want an error")
	}
	if called {
		t.Error("Generate() sent a request for an empty user prompt")
	}
}

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name string
		opts []llm.Option
	}{
		{
			name: "missing base url",
			opts: []llm.Option{llm.WithModel("m"), llm.WithAPIKey("k")},
		},
		{
			name: "missing model",
			opts: []llm.Option{llm.WithBaseURL("https://example.com"), llm.WithAPIKey("k")},
		},
		{
			name: "missing api key",
			opts: []llm.Option{llm.WithBaseURL("https://example.com"), llm.WithModel("m")},
		},
		{
			name: "invalid base url",
			opts: []llm.Option{llm.WithBaseURL("://bad"), llm.WithModel("m"), llm.WithAPIKey("k")},
		},
		{
			name: "non-positive timeout",
			opts: []llm.Option{
				llm.WithBaseURL("https://example.com"),
				llm.WithModel("m"),
				llm.WithAPIKey("k"),
				llm.WithTimeout(0),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := llm.New(tt.opts...); err == nil {
				t.Fatalf("New() = nil error, want an error")
			}
		})
	}
}

func TestWithPathOverridesEndpoint(t *testing.T) {
	var gotPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		completion(w, "ok")
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, llm.WithPath("v1/chat/completions"))

	if _, err := c.Generate(context.Background(), prompt.Prompt{User: "hi"}); err != nil {
		t.Fatalf("Generate() error = %v, want nil", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("request path = %q, want %q", gotPath, "/v1/chat/completions")
	}
}
