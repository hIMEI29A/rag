// ping.go implements a cheap, read-only Qdrant keep-alive. Qdrant free-tier
// clusters suspend after roughly a week without activity (constitution XIV), so
// the serverless publishing bot pings the collections endpoint on its daily
// cron. The request is a plain GET: it embeds nothing, mutates nothing and
// returns only the cluster's collection list.
package rag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// pingTimeout bounds one keep-alive request. A keep-alive is a liveness
	// check, so it must not hold a serverless invocation open.
	pingTimeout = 30 * time.Second
	// collectionsPath lists the cluster's collections: the cheapest read that
	// still counts as activity.
	collectionsPath = "/collections"
	// apiKeyHeader is the Qdrant API-key header.
	apiKeyHeader = "api-key"
)

// Pinger keeps a Qdrant cluster alive with a read-only request. It is safe for
// concurrent use once constructed: Ping reads only immutable state and its own
// request-scoped values.
type Pinger struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewPinger builds a keep-alive client for the Qdrant cluster at qdrantURL. It
// performs no network I/O: the first request happens on Ping. An empty or
// non-absolute URL is rejected. apiKey may be empty for a local cluster without
// auth; when set it is sent as the api-key header and never appears in an error.
func NewPinger(qdrantURL url.URL, apiKey string) (*Pinger, error) {
	if strings.TrimSpace(qdrantURL.String()) == "" {
		return nil, errors.New("rag: qdrant URL is required")
	}
	if qdrantURL.Scheme == "" || qdrantURL.Host == "" {
		return nil, errors.New("rag: qdrant URL must be absolute")
	}
	return &Pinger{
		baseURL: strings.TrimRight(qdrantURL.String(), "/"),
		apiKey:  apiKey,
		client:  &http.Client{Timeout: pingTimeout},
	}, nil
}

// Ping issues GET {base}/collections and reports whether the cluster answered
// with a 2xx. The response body is drained and closed so the connection can be
// reused. A non-2xx status, a transport failure or a cancelled context is an
// error; the error never contains the API key.
func (p *Pinger) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+collectionsPath, nil)
	if err != nil {
		return fmt.Errorf("rag: build keep-alive request: %w", err)
	}
	if p.apiKey != "" {
		req.Header.Set(apiKeyHeader, p.apiKey)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("rag: keep-alive request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return fmt.Errorf("rag: drain keep-alive response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("rag: keep-alive returned status %d", resp.StatusCode)
	}
	return nil
}
