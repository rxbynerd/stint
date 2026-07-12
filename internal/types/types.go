// Package types holds the stable domain model for stint's day files.
// Provider wire types never appear here: each collector maps its
// provider's API responses into these records, so API churn stays in
// the adapters and every consumer (store, CLI, future report/rollup/
// DuckDB stages) reads one schema.
package types

import (
	"fmt"
	"time"
)

// SchemaVersion identifies the day-file schema. It is bumped only on a
// breaking change; additive fields (for example future sub-day bucket
// annotations) do not bump it. The store refuses to merge day files
// across versions.
const SchemaVersion = "1"

// Provider identifies an LLM provider stint collects from.
type Provider string

// The providers stint knows about. The set grows additively; removing
// or renaming a value is a breaking schema change.
const (
	ProviderAnthropic  Provider = "anthropic"
	ProviderOpenAI     Provider = "openai"
	ProviderOpenRouter Provider = "openrouter"
	ProviderBedrock    Provider = "bedrock"
	ProviderAzure      Provider = "azure-openai"
	ProviderCerebras   Provider = "cerebras"
)

// Day is a UTC calendar day in ISO 8601 form ("2026-07-11") — the
// partition key for every record and day file.
type Day string

// ParseDay validates s as a real UTC calendar day.
func ParseDay(s string) (Day, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return "", fmt.Errorf("day %q: %w (want YYYY-MM-DD)", s, err)
	}
	// time.Parse normalises out-of-range components (2026-02-30 →
	// 2026-03-02) only under lenient formats; DateOnly rejects them,
	// but re-format to guarantee canonical zero-padded form.
	if canonical := t.Format(time.DateOnly); canonical != s {
		return "", fmt.Errorf("day %q: not canonical (want %s)", s, canonical)
	}
	return Day(s), nil
}

// DayOf returns the UTC calendar day containing t.
func DayOf(t time.Time) Day {
	return Day(t.UTC().Format(time.DateOnly))
}

// Start returns the day's inclusive UTC lower bound (00:00:00Z).
func (d Day) Start() time.Time {
	t, _ := time.Parse(time.DateOnly, string(d))
	return t
}

// End returns the day's exclusive UTC upper bound (the next day's
// 00:00:00Z), the natural form for half-open API time ranges.
func (d Day) End() time.Time {
	return d.Start().AddDate(0, 0, 1)
}

// Next returns the following UTC day.
func (d Day) Next() Day {
	return DayOf(d.End())
}

func (d Day) String() string { return string(d) }

// TokenClass names a class of tokens in a UsageRecord. The vocabulary
// is open but registered: collectors use the canonical classes below
// where a provider's reporting matches, and prefix genuinely
// provider-specific classes "x_<provider>_<name>". Unknown classes are
// preserved end to end, never dropped.
type TokenClass string

// Canonical token classes.
const (
	TokenInput        TokenClass = "input"          // uncached input tokens
	TokenOutput       TokenClass = "output"         // output tokens, reasoning included unless reported separately
	TokenCacheRead    TokenClass = "cache_read"     // cache-hit input tokens
	TokenCacheWrite5m TokenClass = "cache_write_5m" // cache creation, 5-minute TTL (Anthropic)
	TokenCacheWrite1h TokenClass = "cache_write_1h" // cache creation, 1-hour TTL (Anthropic)
	TokenReasoning    TokenClass = "reasoning"      // reasoning tokens where reported separately
	TokenInputAudio   TokenClass = "input_audio"
	TokenOutputAudio  TokenClass = "output_audio"
)

// Registered dimension keys for UsageRecord.Dimensions. Collectors only
// attach dimensions the provider actually reported; consumers treat
// absent keys as "not broken down by this dimension".
const (
	DimWorkspaceID = "workspace_id" // Anthropic workspace
	DimProjectID   = "project_id"   // OpenAI project
	DimAPIKeyID    = "api_key_id"
	DimServiceTier = "service_tier"
	DimRegion      = "region"      // cloud region (Bedrock, Azure)
	DimResourceID  = "resource_id" // Azure resource
	DimDeployment  = "deployment"  // Azure deployment name
	DimLineItem    = "line_item"   // OpenAI cost line item
	DimDescription = "description" // Anthropic cost description
)

// CostSource records how a Cost figure was derived.
type CostSource string

const (
	// CostNative came from the provider's own billing or cost API.
	CostNative CostSource = "native"
	// CostEstimated was computed from token counts and a pricing table.
	CostEstimated CostSource = "estimated"
	// CostReconciled is an estimate adjusted against a native total.
	CostReconciled CostSource = "reconciled"
)

// Cost is a monetary amount attached to a record. Amounts are USD
// float64 rounded to at most six decimal places; daily aggregates sit
// far inside float64's precision, and the DuckDB stage will store
// DECIMAL(18,6). Revisit if per-request grain ever lands.
type Cost struct {
	Amount   float64    `json:"amount"`
	Currency string     `json:"currency"` // "USD" in v1
	Source   CostSource `json:"source"`
	// PricingRef identifies the price used for estimated costs, for
	// example "litellm@2026-07-01:bedrock/anthropic.claude-sonnet-4-5".
	PricingRef string `json:"pricing_ref,omitempty"`
}

// UsageRecord is one normalised observation: tokens and/or cost for
// (UTC day, provider, model, dimensions). Records are dual-grain —
// usage rows carry tokens (and estimated cost where a price is known);
// cost rows carry native cost and often no model or tokens, because
// provider cost APIs group differently from their usage APIs. Consumers
// sum tokens and cost independently and never join the two grains.
type UsageRecord struct {
	Date       Day                  `json:"date"`
	Provider   Provider             `json:"provider"`
	Model      string               `json:"model,omitempty"`
	Dimensions map[string]string    `json:"dimensions,omitempty"`
	Tokens     map[TokenClass]int64 `json:"tokens,omitempty"`
	Requests   int64                `json:"requests,omitempty"`
	Cost       *Cost                `json:"cost,omitempty"` // nil ⇒ tokens-only row (for example unpriced model)
}

// Reconciliation compares a pricing-table estimate against the
// provider's coarse native cost feed for the same day. Only the
// telemetry-shaped collectors (Bedrock, Azure) produce one.
type Reconciliation struct {
	EstimatedTotal float64 `json:"estimated_total"`
	NativeTotal    float64 `json:"native_total"`
	// DeltaPct is (estimated − native) / native × 100; 0 when the
	// native total is 0.
	DeltaPct float64 `json:"delta_pct"`
}

// Provider collection statuses.
const (
	StatusOK          = "ok"          // collected without error
	StatusPartial     = "partial"     // some records collected, then an error
	StatusSkipped     = "skipped"     // credentials or config absent; no network call made
	StatusUnsupported = "unsupported" // provider has no usable API (Cerebras)
	StatusError       = "error"       // collection attempted and failed
)

// ProviderResult records the outcome of one provider's collection for
// the day, whether or not it produced records.
type ProviderResult struct {
	Provider       Provider        `json:"provider"`
	Status         string          `json:"status"`
	Reason         string          `json:"reason,omitempty"` // names env vars, never echoes values
	Records        int             `json:"records"`
	Warnings       []string        `json:"warnings,omitempty"`
	CollectedAt    time.Time       `json:"collected_at,omitzero"`
	Reconciliation *Reconciliation `json:"reconciliation,omitempty"`
}

// ToolInfo identifies the stint build that wrote a day file.
type ToolInfo struct {
	Name    string `json:"name"`    // "stint"
	Version string `json:"version"` // "dev" until releases exist
}

// DayReport is the day file: everything stint knows about one UTC day.
type DayReport struct {
	SchemaVersion string           `json:"schema_version"`
	Date          Day              `json:"date"`
	GeneratedAt   time.Time        `json:"generated_at"`
	Stint         ToolInfo         `json:"stint"`
	Providers     []ProviderResult `json:"providers"`
	Records       []UsageRecord    `json:"records"`
}
