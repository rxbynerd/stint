// Package anthropic collects organisation-wide token usage and spend
// from Anthropic's Admin API. Usage and cost are reported by separate
// endpoints that group differently — usage by model/workspace/API key,
// cost by workspace/description — so this collector emits both grains
// independently, as docs/SCHEMA.md requires.
package anthropic

import (
	"context"
	"fmt"
	"net/http"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

const (
	defaultBaseURL = "https://api.anthropic.com"
	apiVersion     = "2023-06-01"

	usageReportPath = "/v1/organizations/usage_report/messages"
	costReportPath  = "/v1/organizations/cost_report"
)

// Collector implements the collector seam for Anthropic.
type Collector struct {
	adminKey   string
	baseURL    string
	httpClient *http.Client
	client     *httpx.Client
}

// Option configures the collector.
type Option func(*Collector)

// WithBaseURL points the collector at a different API host (tests).
// The default is https://api.anthropic.com.
func WithBaseURL(u string) Option {
	return func(c *Collector) { c.baseURL = u }
}

// WithHTTPClient substitutes the underlying *http.Client.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Collector) { c.httpClient = h }
}

// New builds the collector. adminKey — an Anthropic Admin API key
// (sk-ant-admin…, see STINT_ANTHROPIC_ADMIN_KEY) — may be empty, in
// which case the collector reports itself unavailable.
func New(adminKey string, opts ...Option) *Collector {
	c := &Collector{adminKey: adminKey, baseURL: defaultBaseURL}
	for _, opt := range opts {
		opt(c)
	}
	var hopts []httpx.Option
	if c.httpClient != nil {
		hopts = append(hopts, httpx.WithHTTPClient(c.httpClient))
	}
	c.client = httpx.New(c.baseURL, map[string]string{
		"x-api-key":         adminKey,
		"anthropic-version": apiVersion,
	}, hopts...)
	return c
}

// Provider implements collector.Collector.
func (c *Collector) Provider() types.Provider { return types.ProviderAnthropic }

// Available implements collector.Collector.
func (c *Collector) Available() (bool, string) {
	if c.adminKey == "" {
		return false, "credential STINT_ANTHROPIC_ADMIN_KEY not set (an Anthropic Admin API key, sk-ant-admin…)"
	}
	return true, ""
}

// Collect implements collector.Collector: usage_report then cost_report,
// each contributing records independently so one failing surface does
// not discard the other.
func (c *Collector) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	var result collector.Result
	var firstErr error

	records, warnings, err := fetchUsage(ctx, c.client, day)
	result.Records = append(result.Records, records...)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil && firstErr == nil {
		firstErr = fmt.Errorf("usage report: %w", err)
	}

	records, warnings, err = fetchCost(ctx, c.client, day)
	result.Records = append(result.Records, records...)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil && firstErr == nil {
		firstErr = fmt.Errorf("cost report: %w", err)
	}

	return result, firstErr
}
