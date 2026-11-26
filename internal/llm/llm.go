// llm.go implements the OpenAI-compatible chat-completions client: it builds the
// request for a system+user prompt, sends it to the configured endpoint, and
// returns the generated text.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hIMEI29A/rag/internal/prompt"
)

const (
	// defaultPath is the chat-completions path appended to the base URL when
	// WithPath is not given. It is the OpenAI-compatible convention shared by
	// every supported provider.
	defaultPath = "/chat/completions"
	// defaultTimeout bounds a single request when WithTimeout is not given, so a
	// slow upstream cannot block the caller indefinitely.
	defaultTimeout = 60 * time.Second
	// maxErrorBody caps how much of a failed response body is copied into an
	// error, so a large or hostile body cannot flood the logs.
	maxErrorBody = 2048
)

// Client is a provider-agnostic, OpenAI-compatible inference client. It is safe
// for concurrent use once constructed: Generate reads only the immutable
// configuration and the injected HTTP client. Construct it with New.
type Client struct {
	baseURL    string
	model      string
	apiKey     string
	path       string
	timeout    time.Duration
	httpClient *http.Client
	logger     *slog.Logger
}

// Option configures a Client. An option returns an error when it is given a
// value that cannot be part of a valid client, so a misconfiguration is reported
// by New rather than surfacing at the first request.
type Option func(*Client) error

// WithBaseURL sets the provider base URL, for example "https://api.openai.com/v1"
// or a Gemini-compatibility base. The chat-completions path is appended to it.
// The URL must be absolute and use http or https.
func WithBaseURL(base string) Option {
	return func(c *Client) error {
		base = strings.TrimSpace(base)
		if base == "" {
			return errors.New("llm: base url is required")
		}
		u, err := url.Parse(base)
		if err != nil {
			return fmt.Errorf("llm: parse base url: %w", err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("llm: base url must use http or https, got %q", u.Scheme)
		}
		if u.Host == "" {
			return errors.New("llm: base url has no host")
		}
		c.baseURL = strings.TrimRight(base, "/")
		return nil
	}
}

// WithModel sets the model name sent in every request.
func WithModel(model string) Option {
	return func(c *Client) error {
		model = strings.TrimSpace(model)
		if model == "" {
			return errors.New("llm: model is required")
		}
		c.model = model
		return nil
	}
}

// WithAPIKey sets the credential sent in the Authorization header. The value is
// never logged and never included in an error (constitution XV).
func WithAPIKey(key string) Option {
	return func(c *Client) error {
		if strings.TrimSpace(key) == "" {
			return errors.New("llm: api key is required")
		}
		c.apiKey = key
		return nil
	}
}

// WithPath overrides the request path appended to the base URL, for a provider
// whose chat endpoint is not the default "/chat/completions". A leading slash is
// added when the path lacks one.
func WithPath(path string) Option {
	return func(c *Client) error {
		path = strings.TrimSpace(path)
		if path == "" {
			return errors.New("llm: path is required")
		}
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		c.path = path
		return nil
	}
}

// WithHTTPClient sets the HTTP client used for requests. It is how tests inject
// an httptest client. A nil client restores the default (http.DefaultClient).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) error {
		c.httpClient = hc
		return nil
	}
}

// WithTimeout bounds a single request. A non-positive duration is an error.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) error {
		if d <= 0 {
			return fmt.Errorf("llm: timeout must be positive, got %s", d)
		}
		c.timeout = d
		return nil
	}
}

// WithLogger sets the logger used for diagnostics; a nil logger restores the
// default (slog.Default). The client never logs the API key.
func WithLogger(l *slog.Logger) Option {
	return func(c *Client) error {
		c.logger = l
		return nil
	}
}

// New builds a Client from the given options. A base URL, a model and an API key
// are required; the path defaults to "/chat/completions", the timeout to 60
// seconds, and the HTTP client to http.DefaultClient. It returns an error when a
// required option is missing or malformed, so a misconfigured client fails at
// construction rather than at the first request.
func New(opts ...Option) (*Client, error) {
	c := &Client{
		path:       defaultPath,
		timeout:    defaultTimeout,
		httpClient: http.DefaultClient,
		logger:     slog.Default(),
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(c); err != nil {
			return nil, err
		}
	}

	if c.baseURL == "" {
		return nil, errors.New("llm: base url is required")
	}
	if c.model == "" {
		return nil, errors.New("llm: model is required")
	}
	if c.apiKey == "" {
		return nil, errors.New("llm: api key is required")
	}
	if c.httpClient == nil {
		c.httpClient = http.DefaultClient
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	return c, nil
}

// chatMessage is one message in a chat-completions request and response.
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatRequest is the request body of a chat-completions call.
type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

// chatResponse is the subset of a chat-completions response the client needs.
type chatResponse struct {
	Choices []chatChoice `json:"choices"`
}

// chatChoice is one generated choice.
type chatChoice struct {
	Message chatMessage `json:"message"`
}

// Generate sends the system and user prompts to the configured provider and
// returns the generated text, trimmed of surrounding whitespace. The system
// message is omitted when the prompt carries no system text; an empty user
// prompt is an error and no request is sent. If the response is not a 2xx, the
// returned error names the status code and includes a bounded copy of the body.
//
// Generate blocks until the provider responds, the context is cancelled, or the
// configured timeout elapses, and it is safe for concurrent use.
func (c *Client) Generate(ctx context.Context, p prompt.Prompt) (string, error) {
	if strings.TrimSpace(p.User) == "" {
		return "", errors.New("llm: user prompt is empty")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	body, err := json.Marshal(c.request(p))
	if err != nil {
		return "", fmt.Errorf("llm: encode request: %w", err)
	}

	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	resp, err := c.do(ctx, body)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", statusError(resp)
	}

	var out chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("llm: decode response: %w", err)
	}
	return content(out)
}

// request assembles the chat-completions request for a prompt. The system
// message is included only when the prompt has system text. Prompt content is
// sent verbatim: the client neither adds to nor rewrites it.
func (c *Client) request(p prompt.Prompt) chatRequest {
	messages := make([]chatMessage, 0, 2)
	if strings.TrimSpace(p.System) != "" {
		messages = append(messages, chatMessage{Role: "system", Content: p.System})
	}
	messages = append(messages, chatMessage{Role: "user", Content: p.User})
	return chatRequest{Model: c.model, Messages: messages}
}

// do sends one request with the auth header and content type. The context
// carries any timeout; the response body is left for the caller to close and
// read.
func (c *Client) do(ctx context.Context, body []byte) (*http.Response, error) {
	endpoint := c.baseURL + c.path

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("llm: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	c.logger.DebugContext(ctx, "llm: sending request", "model", c.model, "endpoint", endpoint)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("llm: send request: %w", err)
	}
	return resp, nil
}

// statusError builds an error for a non-2xx response, naming the status code and
// including a bounded copy of the body. The API key is never included.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return fmt.Errorf("llm: request failed: status %d", resp.StatusCode)
	}
	return fmt.Errorf("llm: request failed: status %d: %s", resp.StatusCode, msg)
}

// content extracts the generated text from a response, trimmed. A response with
// no choices or with empty content is an error, so a caller never publishes an
// empty segment silently.
func content(resp chatResponse) (string, error) {
	if len(resp.Choices) == 0 {
		return "", errors.New("llm: response contained no choices")
	}
	text := strings.TrimSpace(resp.Choices[0].Message.Content)
	if text == "" {
		return "", errors.New("llm: response contained no text")
	}
	return text, nil
}
