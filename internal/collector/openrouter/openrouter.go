// Package openrouter collects token usage and spend from OpenRouter's
// analytics API into normalised UsageRecords. OpenRouter prices usage
// natively — every cost figure comes straight off the wire, never a
// pricing table — but its activity endpoint only covers the trailing
// 30 completed UTC days, so Collect refuses to run outside that window
// rather than silently returning nothing for a day it can never
// recover.
package openrouter

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

// defaultBaseURL is OpenRouter's production API host.
const defaultBaseURL = "https://openrouter.ai"

// retentionDays is how many trailing completed UTC days the activity
// endpoint covers, per
// https://openrouter.ai/docs/api-reference/analytics/get-user-activity
// (retrieved 2026-07-12; the response schema is flagged provisional
// there and parsed leniently below).
const retentionDays = 30

// keyMismatchThresholdPct is how far /key's usage_daily may drift from
// the day's summed activity usage before the cross-check warns.
const keyMismatchThresholdPct = 5.0

// Collector collects OpenRouter usage via the management key
// (/activity, /credits) and, optionally, cross-checks against the
// account API key (/key).
type Collector struct {
	managementKey string
	apiKey        string
	now           func() time.Time
	baseURL       string
	httpClient    *http.Client
}

// Option configures a Collector.
type Option func(*Collector)

// WithBaseURL overrides the default OpenRouter base URL — the
// httptest seam.
func WithBaseURL(base string) Option {
	return func(c *Collector) { c.baseURL = base }
}

// WithHTTPClient substitutes the underlying *http.Client.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Collector) { c.httpClient = h }
}

// New builds a Collector. managementKey drives /activity and /credits
// and must be present for the collector to be Available. apiKey is
// optional: empty disables the /key cross-check entirely. now is
// injected so the retention guard and the /key recency check are
// testable without a wall-clock dependency.
func New(managementKey, apiKey string, now func() time.Time, opts ...Option) *Collector {
	c := &Collector{
		managementKey: managementKey,
		apiKey:        apiKey,
		now:           now,
		baseURL:       defaultBaseURL,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Provider implements collector.Collector.
func (c *Collector) Provider() types.Provider { return types.ProviderOpenRouter }

// Available implements collector.Collector.
func (c *Collector) Available() (bool, string) {
	if c.managementKey == "" {
		return false, "credential STINT_OPENROUTER_MANAGEMENT_KEY not set (an OpenRouter management key)"
	}
	return true, ""
}

// client builds an httpx.Client bearing bearer against the collector's
// current base URL and HTTP client. Built per call rather than cached
// so Option values applied after New (as the tests do) are always
// honoured.
func (c *Collector) client(bearer string) *httpx.Client {
	var opts []httpx.Option
	if c.httpClient != nil {
		opts = append(opts, httpx.WithHTTPClient(c.httpClient))
	}
	return httpx.New(c.baseURL, map[string]string{"Authorization": "Bearer " + bearer}, opts...)
}

// activityResponse is GET /api/v1/activity's envelope. Parsed
// leniently: unknown fields (model_permaslug, endpoint_id, and any
// future addition) are ignored by encoding/json's default behaviour.
type activityResponse struct {
	Data []activityRow `json:"data"`
}

// activityRow is one model/day/upstream-provider activity bucket.
// requests and the token counts are declared float64 because
// OpenRouter's docs show them arriving as either JSON integers or
// floats; encoding/json accepts both into a float64 field, and the
// counts are coerced to int64 when building records.
type activityRow struct {
	Date               string  `json:"date"`
	Model              string  `json:"model"`
	ProviderName       string  `json:"provider_name"`
	Usage              float64 `json:"usage"`
	BYOKUsageInference float64 `json:"byok_usage_inference"`
	Requests           float64 `json:"requests"`
	PromptTokens       float64 `json:"prompt_tokens"`
	CompletionTokens   float64 `json:"completion_tokens"`
	ReasoningTokens    float64 `json:"reasoning_tokens"`
}

// creditsResponse is GET /api/v1/credits's envelope.
type creditsResponse struct {
	Data struct {
		TotalCredits float64 `json:"total_credits"`
		TotalUsage   float64 `json:"total_usage"`
	} `json:"data"`
}

// keyResponse is the subset of GET /api/v1/key's envelope this
// collector cross-checks against.
type keyResponse struct {
	Data struct {
		UsageDaily float64 `json:"usage_daily"`
	} `json:"data"`
}

// Collect implements collector.Collector.
func (c *Collector) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	var result collector.Result

	if err := checkRetention(day, c.now()); err != nil {
		return result, err
	}

	var activity activityResponse
	query := url.Values{"date": {string(day)}}
	if err := c.client(c.managementKey).GetJSON(ctx, "/api/v1/activity", query, &activity); err != nil {
		return result, fmt.Errorf("openrouter: fetch activity for %s: %w", day, err)
	}

	var summedUsage float64
	for _, row := range activity.Data {
		if row.Date != string(day) {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"activity: row for model %q reports date %s, expected %s — skipped", row.Model, row.Date, day))
			continue
		}
		summedUsage += row.Usage
		result.Records = append(result.Records, activityRecord(day, row))
		if row.BYOKUsageInference > 0 {
			result.Records = append(result.Records, byokRecord(day, row))
		}
	}

	// Cross-checks are informational: neither ever turns a successful
	// activity fetch into a collection error.
	c.checkCredits(ctx, &result)
	c.checkKey(ctx, day, summedUsage, &result)

	return result, nil
}

// checkRetention enforces the 30-day activity retention window before
// any network call is made.
func checkRetention(day types.Day, now time.Time) error {
	today := types.DayOf(now)
	cutoff := types.DayOf(today.Start().AddDate(0, 0, -retentionDays))
	if day.Start().Before(cutoff.Start()) {
		return fmt.Errorf("openrouter: %s is outside the 30-day activity retention window — collect daily to avoid unrecoverable gaps", day)
	}
	return nil
}

// activityRecord builds the usage record for one matched activity row.
func activityRecord(day types.Day, row activityRow) types.UsageRecord {
	rec := types.UsageRecord{
		Date:     day,
		Provider: types.ProviderOpenRouter,
		Model:    row.Model,
		Requests: toInt64(row.Requests),
		Cost: &types.Cost{
			Amount:   round6(row.Usage),
			Currency: "USD",
			Source:   types.CostNative,
		},
	}
	if row.ProviderName != "" {
		rec.Dimensions = map[string]string{"upstream_provider": row.ProviderName}
	}
	if tokens := tokenMap(row); len(tokens) > 0 {
		rec.Tokens = tokens
	}
	return rec
}

// byokRecord builds the additional cost-only record distinguishing
// bring-your-own-key upstream spend from OpenRouter-credit spend on
// the same row. It deliberately carries no tokens or requests: those
// already appear once on activityRecord, and BYOK spend is a cost
// breakdown of that same usage, not additional usage.
func byokRecord(day types.Day, row activityRow) types.UsageRecord {
	dims := map[string]string{"byok": "true"}
	if row.ProviderName != "" {
		dims["upstream_provider"] = row.ProviderName
	}
	return types.UsageRecord{
		Date:       day,
		Provider:   types.ProviderOpenRouter,
		Model:      row.Model,
		Dimensions: dims,
		Cost: &types.Cost{
			Amount:   round6(row.BYOKUsageInference),
			Currency: "USD",
			Source:   types.CostNative,
		},
	}
}

// tokenMap coerces a row's token counts to int64, omitting zero
// classes.
func tokenMap(row activityRow) map[types.TokenClass]int64 {
	tokens := map[types.TokenClass]int64{}
	if v := toInt64(row.PromptTokens); v != 0 {
		tokens[types.TokenInput] = v
	}
	if v := toInt64(row.CompletionTokens); v != 0 {
		tokens[types.TokenOutput] = v
	}
	if v := toInt64(row.ReasoningTokens); v != 0 {
		tokens[types.TokenReasoning] = v
	}
	return tokens
}

// checkCredits appends an informational warning summarising account
// credit consumption, or a warning naming the HTTP failure. Either way
// it never fails collection.
func (c *Collector) checkCredits(ctx context.Context, result *collector.Result) {
	var credits creditsResponse
	if err := c.client(c.managementKey).GetJSON(ctx, "/api/v1/credits", nil, &credits); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("credits: %v", err))
		return
	}
	result.Warnings = append(result.Warnings, fmt.Sprintf(
		"credits: total usage $%.2f of $%.2f purchased", credits.Data.TotalUsage, credits.Data.TotalCredits))
}

// checkKey cross-checks the API key's self-reported usage_daily
// against this run's summed activity usage, but only for a day recent
// enough for usage_daily to describe (today or yesterday UTC — /key
// does not accept a date parameter). Non-fatal on any error, and
// silent when apiKey is unset or the day is out of range.
func (c *Collector) checkKey(ctx context.Context, day types.Day, summedUsage float64, result *collector.Result) {
	if c.apiKey == "" {
		return
	}
	today := types.DayOf(c.now())
	yesterday := types.DayOf(today.Start().AddDate(0, 0, -1))
	if day != today && day != yesterday {
		return
	}

	var key keyResponse
	if err := c.client(c.apiKey).GetJSON(ctx, "/api/v1/key", nil, &key); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("key: %v", err))
		return
	}
	if diff := percentDiff(key.Data.UsageDaily, summedUsage); diff > keyMismatchThresholdPct {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"key: usage_daily $%.4f differs from summed activity usage $%.4f by %.1f%%", key.Data.UsageDaily, summedUsage, diff))
	}
}

// percentDiff is the symmetric percentage difference between a and b,
// relative to whichever has the larger magnitude — avoiding a
// division by zero when one side is legitimately zero spend.
func percentDiff(a, b float64) float64 {
	denom := math.Max(math.Abs(a), math.Abs(b))
	if denom == 0 {
		return 0
	}
	return math.Abs(a-b) / denom * 100
}

// round6 rounds a USD amount to the day file's six-decimal-place
// money precision.
func round6(usd float64) float64 {
	return math.Round(usd*1e6) / 1e6
}

// toInt64 coerces a wire count that may have arrived as a JSON float
// to the nearest int64.
func toInt64(f float64) int64 {
	return int64(math.Round(f))
}
