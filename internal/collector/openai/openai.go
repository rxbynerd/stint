// Package openai collects usage and cost from OpenAI's organization
// Admin APIs. Both surfaces are native: the usage endpoints give
// per-model token breakdowns and the costs endpoint gives billed USD,
// so no pricing table is involved. The endpoints require an Admin API
// key (sk-admin…) — project and legacy user keys are rejected upstream.
package openai

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

const defaultBaseURL = "https://api.openai.com"

// Collector implements the collector seam for OpenAI.
type Collector struct {
	adminKey   string
	baseURL    string
	httpClient *http.Client
	client     *httpx.Client
}

// Option configures the collector.
type Option func(*Collector)

// WithBaseURL points the collector at a different API host (tests).
func WithBaseURL(u string) Option {
	return func(c *Collector) { c.baseURL = u }
}

// WithHTTPClient substitutes the underlying *http.Client.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Collector) { c.httpClient = h }
}

// New builds the collector. adminKey may be empty, in which case the
// collector reports itself unavailable.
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
		"Authorization": "Bearer " + adminKey,
	}, hopts...)
	return c
}

// Provider implements collector.Collector.
func (c *Collector) Provider() types.Provider { return types.ProviderOpenAI }

// Available implements collector.Collector.
func (c *Collector) Available() (bool, string) {
	if c.adminKey == "" {
		return false, "credential STINT_OPENAI_ADMIN_KEY not set (mint an Admin key, sk-admin…, at platform.openai.com/settings/organization/admin-keys)"
	}
	return true, ""
}

// Collect implements collector.Collector: completions usage, embeddings
// usage, then billed costs, each independently contributing records so
// one failing surface does not discard the others.
func (c *Collector) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	var result collector.Result
	var firstErr error

	usagePaths := []string{
		"/v1/organization/usage/completions",
		"/v1/organization/usage/embeddings",
	}
	for _, path := range usagePaths {
		records, warnings, err := c.collectUsage(ctx, path, day)
		result.Records = append(result.Records, records...)
		result.Warnings = append(result.Warnings, warnings...)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", path, err)
		}
	}

	records, warnings, err := c.collectCosts(ctx, day)
	result.Records = append(result.Records, records...)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil && firstErr == nil {
		firstErr = fmt.Errorf("/v1/organization/costs: %w", err)
	}

	return result, firstErr
}

// usageResponse is the wire shape shared by the organization usage
// endpoints (completions, embeddings).
type usageResponse struct {
	Data     []usageBucket `json:"data"`
	HasMore  bool          `json:"has_more"`
	NextPage string        `json:"next_page"`
}

type usageBucket struct {
	StartTime int64         `json:"start_time"`
	EndTime   int64         `json:"end_time"`
	Results   []usageResult `json:"results"`
}

type usageResult struct {
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	InputCachedTokens int64  `json:"input_cached_tokens"`
	InputAudioTokens  int64  `json:"input_audio_tokens"`
	OutputAudioTokens int64  `json:"output_audio_tokens"`
	NumModelRequests  int64  `json:"num_model_requests"`
	ProjectID         string `json:"project_id"`
	Model             string `json:"model"`
	APIKeyID          string `json:"api_key_id"`
	Batch             *bool  `json:"batch"`
}

func (c *Collector) collectUsage(ctx context.Context, path string, day types.Day) ([]types.UsageRecord, []string, error) {
	query := url.Values{
		"start_time":   {strconv.FormatInt(day.Start().Unix(), 10)},
		"end_time":     {strconv.FormatInt(day.End().Unix(), 10)},
		"bucket_width": {"1d"},
		"group_by":     {"project_id", "model", "api_key_id"},
	}

	var records []types.UsageRecord
	var warnings []string
	for page := ""; ; {
		if page != "" {
			query.Set("page", page)
		}
		var resp usageResponse
		if err := c.client.GetJSON(ctx, path, query, &resp); err != nil {
			return records, warnings, err
		}
		for _, bucket := range resp.Data {
			if bucketDay := types.DayOf(unixUTC(bucket.StartTime)); bucketDay != day {
				warnings = append(warnings, fmt.Sprintf(
					"%s: skipped bucket starting %s outside requested day %s", path, bucketDay, day))
				continue
			}
			for _, row := range bucket.Results {
				records = append(records, usageRecord(day, row))
			}
		}
		if !resp.HasMore || resp.NextPage == "" {
			break
		}
		page = resp.NextPage
	}
	return records, warnings, nil
}

// usageRecord normalises one usage row. OpenAI's input_tokens includes
// the cached subset, but stint's "input" class means uncached input —
// the subtraction keeps the classes disjoint so summing them never
// double-counts a token.
func usageRecord(day types.Day, row usageResult) types.UsageRecord {
	tokens := map[types.TokenClass]int64{}
	if uncached := row.InputTokens - row.InputCachedTokens; uncached > 0 {
		tokens[types.TokenInput] = uncached
	}
	setNonZero(tokens, types.TokenCacheRead, row.InputCachedTokens)
	setNonZero(tokens, types.TokenOutput, row.OutputTokens)
	setNonZero(tokens, types.TokenInputAudio, row.InputAudioTokens)
	setNonZero(tokens, types.TokenOutputAudio, row.OutputAudioTokens)
	if len(tokens) == 0 {
		tokens = nil
	}

	dims := map[string]string{}
	setNonEmpty(dims, types.DimProjectID, row.ProjectID)
	setNonEmpty(dims, types.DimAPIKeyID, row.APIKeyID)
	if row.Batch != nil && *row.Batch {
		dims[types.DimServiceTier] = "batch"
	}
	if len(dims) == 0 {
		dims = nil
	}

	return types.UsageRecord{
		Date:       day,
		Provider:   types.ProviderOpenAI,
		Model:      row.Model,
		Dimensions: dims,
		Tokens:     tokens,
		Requests:   row.NumModelRequests,
	}
}

type costsResponse struct {
	Data     []costBucket `json:"data"`
	HasMore  bool         `json:"has_more"`
	NextPage string       `json:"next_page"`
}

type costBucket struct {
	StartTime int64        `json:"start_time"`
	EndTime   int64        `json:"end_time"`
	Results   []costResult `json:"results"`
}

type costResult struct {
	Amount struct {
		Value    float64 `json:"value"`
		Currency string  `json:"currency"`
	} `json:"amount"`
	LineItem  string `json:"line_item"`
	ProjectID string `json:"project_id"`
}

func (c *Collector) collectCosts(ctx context.Context, day types.Day) ([]types.UsageRecord, []string, error) {
	query := url.Values{
		"start_time":   {strconv.FormatInt(day.Start().Unix(), 10)},
		"end_time":     {strconv.FormatInt(day.End().Unix(), 10)},
		"bucket_width": {"1d"},
		"group_by":     {"project_id", "line_item"},
	}

	var records []types.UsageRecord
	var warnings []string
	for page := ""; ; {
		if page != "" {
			query.Set("page", page)
		}
		var resp costsResponse
		if err := c.client.GetJSON(ctx, "/v1/organization/costs", query, &resp); err != nil {
			return records, warnings, err
		}
		for _, bucket := range resp.Data {
			if bucketDay := types.DayOf(unixUTC(bucket.StartTime)); bucketDay != day {
				warnings = append(warnings, fmt.Sprintf(
					"costs: skipped bucket starting %s outside requested day %s", bucketDay, day))
				continue
			}
			for _, row := range bucket.Results {
				dims := map[string]string{}
				setNonEmpty(dims, types.DimLineItem, row.LineItem)
				setNonEmpty(dims, types.DimProjectID, row.ProjectID)
				if len(dims) == 0 {
					dims = nil
				}
				records = append(records, types.UsageRecord{
					Date:       day,
					Provider:   types.ProviderOpenAI,
					Dimensions: dims,
					Cost: &types.Cost{
						Amount:   round6(row.Amount.Value),
						Currency: strings.ToUpper(row.Amount.Currency),
						Source:   types.CostNative,
					},
				})
			}
		}
		if !resp.HasMore || resp.NextPage == "" {
			break
		}
		page = resp.NextPage
	}
	return records, warnings, nil
}

func setNonZero(m map[types.TokenClass]int64, class types.TokenClass, v int64) {
	if v > 0 {
		m[class] = v
	}
}

func setNonEmpty(m map[string]string, key, v string) {
	if v != "" {
		m[key] = v
	}
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

func unixUTC(sec int64) time.Time { return time.Unix(sec, 0).UTC() }
