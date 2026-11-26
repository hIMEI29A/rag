// telegram.go implements the Telegram Bot API client: it posts a text message to
// the configured channel and returns the sent message's id.
package telegram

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
)

const (
	// defaultBaseURL is the Telegram Bot API origin used when WithBaseURL is not
	// given. The bot token is appended to it as a path segment.
	defaultBaseURL = "https://api.telegram.org"
	// sendMessageMethod is the Bot API method that posts a text message.
	sendMessageMethod = "sendMessage"
	// defaultTimeout bounds a single request when WithTimeout is not given, so a
	// slow upstream cannot block the caller indefinitely.
	defaultTimeout = 30 * time.Second
	// maxErrorBody caps how much of a failed response body is copied into an
	// error, so a large or hostile body cannot flood the logs.
	maxErrorBody = 2048
)

// ErrEmptyText reports that SendMessage was given empty or whitespace-only text;
// no request is sent. Callers classify it with errors.Is.
var ErrEmptyText = errors.New("telegram: text is empty")

// Client is a Telegram Bot API client bound to one channel. It is safe for
// concurrent use once constructed: SendMessage reads only the immutable
// configuration and the injected HTTP client. Construct it with New.
type Client struct {
	baseURL    string
	token      string
	chatID     string
	timeout    time.Duration
	httpClient *http.Client
	logger     *slog.Logger
}

// Option configures a Client. An option returns an error when given a value that
// cannot be part of a valid client, so a misconfiguration is reported by New
// rather than surfacing at the first request.
type Option func(*Client) error

// WithToken sets the bot token, a secret (constitution XV). It is required and
// must not be blank. The value is sent only in the request URL path and is never
// logged or included in an error.
func WithToken(token string) Option {
	return func(c *Client) error {
		if strings.TrimSpace(token) == "" {
			return errors.New("telegram: token is required")
		}
		c.token = token
		return nil
	}
}

// WithChatID sets the target chat: a channel username such as "@mychannel", or a
// numeric chat id such as "-1001234567890". It is required and must not be blank.
func WithChatID(chatID string) Option {
	return func(c *Client) error {
		chatID = strings.TrimSpace(chatID)
		if chatID == "" {
			return errors.New("telegram: chat id is required")
		}
		c.chatID = chatID
		return nil
	}
}

// WithBaseURL sets the Bot API origin, for example "https://api.telegram.org".
// The sendMessage path is appended to it. The URL must be absolute and use http
// or https; tests pass an httptest server URL here.
func WithBaseURL(base string) Option {
	return func(c *Client) error {
		base = strings.TrimSpace(base)
		if base == "" {
			return errors.New("telegram: base url is required")
		}
		u, err := url.Parse(base)
		if err != nil {
			return fmt.Errorf("telegram: parse base url: %w", err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("telegram: base url must use http or https, got %q", u.Scheme)
		}
		if u.Host == "" {
			return errors.New("telegram: base url has no host")
		}
		c.baseURL = strings.TrimRight(base, "/")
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
			return fmt.Errorf("telegram: timeout must be positive, got %s", d)
		}
		c.timeout = d
		return nil
	}
}

// WithLogger sets the logger used for diagnostics; a nil logger restores the
// default (slog.Default). The client never logs the token.
func WithLogger(l *slog.Logger) Option {
	return func(c *Client) error {
		c.logger = l
		return nil
	}
}

// New builds a Client from the given options. A token and a chat id are
// required; the base URL defaults to the Telegram Bot API origin, the timeout to
// 30 seconds, and the HTTP client to http.DefaultClient. It returns an error —
// never a panic — when a required option is missing or malformed, so a
// misconfigured client fails at construction rather than at the first request.
func New(opts ...Option) (*Client, error) {
	c := &Client{
		baseURL:    defaultBaseURL,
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

	if c.token == "" {
		return nil, errors.New("telegram: token is required")
	}
	if c.chatID == "" {
		return nil, errors.New("telegram: chat id is required")
	}
	if c.httpClient == nil {
		c.httpClient = http.DefaultClient
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	return c, nil
}

// sendMessageRequest is the request body of a sendMessage call.
type sendMessageRequest struct {
	ChatID string `json:"chat_id"`
	Text   string `json:"text"`
}

// message is the subset of a Telegram Message the client needs.
type message struct {
	MessageID int `json:"message_id"`
}

// apiResponse is the Telegram Bot API response envelope. On failure OK is false
// and Description carries the human-readable reason; Result is present only on
// success.
type apiResponse struct {
	OK          bool    `json:"ok"`
	Result      message `json:"result"`
	ErrorCode   int     `json:"error_code"`
	Description string  `json:"description"`
}

// SendMessage posts text to the configured channel and returns the id of the
// sent message. The text is trimmed of surrounding whitespace; empty or
// whitespace-only text is rejected with ErrEmptyText and no request is sent.
//
// SendMessage blocks until Telegram responds, the context is cancelled, or the
// configured timeout elapses. A transport failure, a non-2xx status, a Telegram
// ok:false envelope, or a malformed body is returned as a descriptive error; the
// bot token never appears in it. If the context is cancelled, ctx.Err() is
// surfaced for the caller to classify with errors.Is.
//
// SendMessage is safe for concurrent use.
func (c *Client) SendMessage(ctx context.Context, text string) (int, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, ErrEmptyText
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	body, err := json.Marshal(sendMessageRequest{ChatID: c.chatID, Text: text})
	if err != nil {
		return 0, fmt.Errorf("telegram: encode request: %w", err)
	}

	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	resp, err := c.do(ctx, body)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return 0, statusError(resp)
	}

	var out apiResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, fmt.Errorf("telegram: decode response: %w", err)
	}
	if !out.OK {
		return 0, apiError(out)
	}
	return out.Result.MessageID, nil
}

// do sends one request. The context carries any timeout; the response body is
// left for the caller to close and read.
//
// The request URL embeds the bot token, and a net/http transport error is a
// *url.Error whose message embeds that URL — so a raw error would leak the token
// (constitution XV). The error is therefore unwrapped to the underlying cause,
// which names the network address but never the request URL or the token.
func (c *Client) do(ctx context.Context, body []byte) (*http.Response, error) {
	endpoint := c.baseURL + "/bot" + c.token + "/" + sendMessageMethod

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("telegram: build request: %w", sanitize(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	c.logger.DebugContext(ctx, "telegram: sending message", "method", sendMessageMethod)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("telegram: send request: %w", sanitize(err))
	}
	return resp, nil
}

// sanitize removes the request URL — and therefore the bot token — from an
// error returned by net/http. A *url.Error carries the full URL in its message;
// its wrapped cause names only the network address. Any other error is returned
// unchanged, since only net/http errors can embed the URL.
func sanitize(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

// statusError builds an error for a non-2xx response, naming the status code and
// including a bounded copy of the body. The token is never included.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		return fmt.Errorf("telegram: request failed: status %d", resp.StatusCode)
	}
	return fmt.Errorf("telegram: request failed: status %d: %s", resp.StatusCode, msg)
}

// apiError builds an error for a Telegram ok:false envelope, naming the
// description and, when present, the error code. The description is bounded so a
// hostile body cannot flood the logs; the token is never included.
func apiError(resp apiResponse) error {
	desc := strings.TrimSpace(resp.Description)
	if len(desc) > maxErrorBody {
		desc = desc[:maxErrorBody]
	}
	if desc == "" {
		return fmt.Errorf("telegram: sendMessage failed: error code %d", resp.ErrorCode)
	}
	if resp.ErrorCode == 0 {
		return fmt.Errorf("telegram: sendMessage failed: %s", desc)
	}
	return fmt.Errorf("telegram: sendMessage failed: error code %d: %s", resp.ErrorCode, desc)
}
