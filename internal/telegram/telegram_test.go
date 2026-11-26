// telegram_test.go exercises the Telegram Bot API client against an httptest
// server, so no live Telegram endpoint is contacted and the bot token never
// leaves the process. Every path the client can take is covered: success, a
// non-2xx response, a Telegram ok:false envelope, malformed JSON, empty text,
// transport failure and context cancellation.
package telegram_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hIMEI29A/rag/internal/telegram"
)

// testToken is a fake bot token; it stands in for an environment value and pins
// that the client sends it in the URL path and never leaks it in an error.
const testToken = "123456:test-token-abcdef"

// testChatID is a fake channel identifier.
const testChatID = "-1001234567890"

// newTestClient builds a client pointed at base with a fake token and chat id.
func newTestClient(t *testing.T, base string, opts ...telegram.Option) *telegram.Client {
	t.Helper()

	opts = append([]telegram.Option{
		telegram.WithToken(testToken),
		telegram.WithChatID(testChatID),
		telegram.WithBaseURL(base),
	}, opts...)
	c, err := telegram.New(opts...)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	return c
}

// okResponse writes a minimal well-formed sendMessage response carrying id.
func okResponse(w http.ResponseWriter, id int) {
	w.Header().Set("Content-Type", "application/json")
	body, _ := json.Marshal(map[string]any{
		"ok":     true,
		"result": map[string]any{"message_id": id},
	})
	_, _ = w.Write(body)
}

func TestSendMessageSuccessAndRequestShape(t *testing.T) {
	var (
		gotMethod      string
		gotPath        string
		gotContentType string
		gotBody        []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		okResponse(w, 42)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, telegram.WithHTTPClient(srv.Client()))

	got, err := c.SendMessage(context.Background(), "  hello channel  ")
	if err != nil {
		t.Fatalf("SendMessage() error = %v, want nil", err)
	}
	if got != 42 {
		t.Errorf("SendMessage() = %d, want 42", got)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("request method = %q, want %q", gotMethod, http.MethodPost)
	}
	if want := "/bot" + testToken + "/sendMessage"; gotPath != want {
		t.Errorf("request path = %q, want %q", gotPath, want)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}

	var req struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("request body is not valid JSON: %v", err)
	}
	if req.ChatID != testChatID {
		t.Errorf("request chat_id = %q, want %q", req.ChatID, testChatID)
	}
	if req.Text != "hello channel" {
		t.Errorf("request text = %q, want %q", req.Text, "hello channel")
	}
}

func TestSendMessageNon2xxError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"ok":false,"description":"Unauthorized"}`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	_, err := c.SendMessage(context.Background(), "hi")
	if err == nil {
		t.Fatal("SendMessage() error = nil, want a non-nil error")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want it to name the status code", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error leaked the bot token: %q", err)
	}
}

func TestSendMessageTelegramOkFalseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	_, err := c.SendMessage(context.Background(), "hi")
	if err == nil {
		t.Fatal("SendMessage() error = nil, want a non-nil error")
	}
	if !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("error = %q, want it to include the Telegram description", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error leaked the bot token: %q", err)
	}
}

func TestSendMessageMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":`)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	if _, err := c.SendMessage(context.Background(), "hi"); err == nil {
		t.Fatal("SendMessage() error = nil, want a JSON decode error")
	}
}

func TestSendMessageEmptyTextRejectedWithoutRequest(t *testing.T) {
	called := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		okResponse(w, 1)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	for _, text := range []string{"", "   ", "\n\t "} {
		_, err := c.SendMessage(context.Background(), text)
		if !errors.Is(err, telegram.ErrEmptyText) {
			t.Errorf("SendMessage(%q) error = %v, want ErrEmptyText", text, err)
		}
	}
	if called {
		t.Error("SendMessage() sent a request for empty text")
	}
}

func TestSendMessageContextCancelled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		okResponse(w, 1)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.SendMessage(ctx, "hi"); !errors.Is(err, context.Canceled) {
		t.Errorf("SendMessage() error = %v, want context.Canceled", err)
	}
}

func TestSendMessageTransportErrorHidesToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		okResponse(w, 1)
	}))
	base := srv.URL
	srv.Close() // close immediately so the request cannot connect

	c := newTestClient(t, base)

	_, err := c.SendMessage(context.Background(), "hi")
	if err == nil {
		t.Fatal("SendMessage() error = nil, want a transport error")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("transport error leaked the bot token: %q", err)
	}
}

// roundTripFunc adapts a function to http.RoundTripper, so a test can inspect
// the outbound request without opening a socket.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendMessageDefaultBaseURL(t *testing.T) {
	var gotURL string

	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotURL = r.URL.String()
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":{"message_id":9}}`)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})}

	// No WithBaseURL: the default Telegram Bot API origin must be used.
	c, err := telegram.New(
		telegram.WithToken(testToken),
		telegram.WithChatID(testChatID),
		telegram.WithHTTPClient(hc),
		telegram.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}

	got, err := c.SendMessage(context.Background(), "hi")
	if err != nil {
		t.Fatalf("SendMessage() error = %v, want nil", err)
	}
	if got != 9 {
		t.Errorf("SendMessage() = %d, want 9", got)
	}
	if want := "https://api.telegram.org/bot" + testToken + "/sendMessage"; gotURL != want {
		t.Errorf("request url = %q, want %q", gotURL, want)
	}
}

func TestNewAcceptsNilOptionAndRestoresDefaults(t *testing.T) {
	c, err := telegram.New(
		telegram.WithToken(testToken),
		telegram.WithChatID(testChatID),
		nil,
		telegram.WithHTTPClient(nil),
		telegram.WithLogger(nil),
	)
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}
	if c == nil {
		t.Fatal("New() = nil, want a client")
	}
}

func TestSendMessageOkFalseVariants(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "description without error code",
			body: `{"ok":false,"description":"Forbidden"}`,
			want: "Forbidden",
		},
		{
			name: "empty description",
			body: `{"ok":false,"error_code":500}`,
			want: "error code 500",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(srv.Close)

			c := newTestClient(t, srv.URL)

			_, err := c.SendMessage(context.Background(), "hi")
			if err == nil {
				t.Fatal("SendMessage() error = nil, want a non-nil error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestSendMessageNon2xxEmptyBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)

	_, err := c.SendMessage(context.Background(), "hi")
	if err == nil {
		t.Fatal("SendMessage() error = nil, want a non-nil error")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error = %q, want it to name the status code", err)
	}
}

func TestNewValidation(t *testing.T) {
	tests := []struct {
		name string
		opts []telegram.Option
	}{
		{
			name: "missing token",
			opts: []telegram.Option{telegram.WithChatID(testChatID)},
		},
		{
			name: "blank token",
			opts: []telegram.Option{telegram.WithToken("   "), telegram.WithChatID(testChatID)},
		},
		{
			name: "missing chat id",
			opts: []telegram.Option{telegram.WithToken(testToken)},
		},
		{
			name: "blank chat id",
			opts: []telegram.Option{telegram.WithToken(testToken), telegram.WithChatID("  ")},
		},
		{
			name: "invalid base url",
			opts: []telegram.Option{telegram.WithToken(testToken), telegram.WithChatID(testChatID), telegram.WithBaseURL("://bad")},
		},
		{
			name: "non-positive timeout",
			opts: []telegram.Option{telegram.WithToken(testToken), telegram.WithChatID(testChatID), telegram.WithTimeout(0)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := telegram.New(tt.opts...); err == nil {
				t.Fatalf("New() = nil error, want an error")
			}
		})
	}
}
