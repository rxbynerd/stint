// Package httpx is the shared HTTP plumbing for the hand-rolled
// provider clients: base-URL override (the httptest seam), static auth
// headers, JSON decoding with useful errors, and bounded retry with
// backoff for idempotent GETs. Anything provider-specific — endpoints,
// pagination cursors, wire types — stays in the collector packages.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError is a non-2xx response. The body is retained (truncated) for
// diagnosis; every CLI output path scrubs, so a body quoting request
// headers cannot leak a credential.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body)
}

// Client issues authenticated JSON GETs against one provider API.
type Client struct {
	baseURL string
	headers map[string]string
	http    *http.Client
	// sleep is a seam for the retry tests; time.Sleep in production.
	sleep func(time.Duration)
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient substitutes the underlying *http.Client.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithSleep substitutes the retry backoff sleeper (tests).
func WithSleep(sleep func(time.Duration)) Option {
	return func(c *Client) { c.sleep = sleep }
}

// New builds a Client for baseURL (no trailing slash needed) sending
// headers on every request.
func New(baseURL string, headers map[string]string, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		headers: headers,
		http:    &http.Client{Timeout: 2 * time.Minute},
		sleep:   time.Sleep,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

const (
	maxAttempts   = 3
	baseBackoff   = 500 * time.Millisecond
	maxBodyRetain = 1 << 10 // 1 KiB of error body is plenty for diagnosis
)

// GetJSON fetches path?query and decodes the response into v. GETs are
// idempotent, so 429s, 5xxs, and transport errors are retried up to
// maxAttempts with exponential backoff and jitter; a Retry-After header
// is honoured when longer than the computed backoff. Other statuses
// fail immediately with an *APIError.
func (c *Client) GetJSON(ctx context.Context, path string, query url.Values, v any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			backoff := baseBackoff << (attempt - 1)
			backoff += rand.N(backoff / 2) // jitter
			if ra := retryAfter(lastErr); ra > backoff {
				backoff = ra
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				c.sleep(backoff)
			}
		}

		lastErr = c.getOnce(ctx, u, v)
		if lastErr == nil {
			return nil
		}
		if !retryable(lastErr) {
			return lastErr
		}
	}
	return fmt.Errorf("after %d attempts: %w", maxAttempts, lastErr)
}

func (c *Client) getOnce(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	for k, val := range c.headers {
		req.Header.Set(k, val)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyRetain))
		apiErr := &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			return &retryAfterError{APIError: apiErr, after: parseRetryAfter(ra)}
		}
		return apiErr
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

type retryAfterError struct {
	*APIError
	after time.Duration
}

func (e *retryAfterError) Unwrap() error { return e.APIError }

func parseRetryAfter(v string) time.Duration {
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return 0
}

func retryAfter(err error) time.Duration {
	if ra, ok := errors.AsType[*retryAfterError](err); ok {
		return ra.after
	}
	return 0
}

// retryable: transport errors and throttling/server statuses. Auth and
// client errors fail fast — a 401 will not improve on attempt three.
func retryable(err error) bool {
	if apiErr, ok := errors.AsType[*APIError](err); ok {
		return apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= 500
	}
	// Decode failures are not transport errors; do not retry them.
	return !strings.Contains(err.Error(), "decode response")
}
