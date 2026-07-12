// Package pricing resolves per-token prices for models whose provider
// exposes no native cost figure (Bedrock and Azure per-model spend, all
// of Cerebras). The table is LiteLLM's community-maintained
// model_prices_and_context_window.json, vendored under data/ with
// provenance metadata and refreshed via `just refresh-pricing`. An
// unknown model is never guessed at: collectors emit tokens-only
// records and a warning instead.
package pricing

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

//go:embed data/model_prices.json data/metadata.json
var embedded embed.FS

// Price is one model's per-token pricing in USD.
type Price struct {
	InputPerToken      float64
	OutputPerToken     float64
	CacheReadPerToken  float64
	CacheWritePerToken float64
	// Ref records provenance for day files, for example
	// "litellm@2026-07-12:anthropic.claude-sonnet-4-5-20250929-v1:0".
	Ref string
}

// Estimate prices a token map. Reasoning tokens bill as output; both
// cache-write TTL classes bill at the cache-write rate. The result is
// rounded to six decimal places, the day-file money precision.
func (p Price) Estimate(tokens map[types.TokenClass]int64) float64 {
	var usd float64
	for class, n := range tokens {
		t := float64(n)
		switch class {
		case types.TokenInput:
			usd += t * p.InputPerToken
		case types.TokenOutput, types.TokenReasoning:
			usd += t * p.OutputPerToken
		case types.TokenCacheRead:
			usd += t * p.CacheReadPerToken
		case types.TokenCacheWrite5m, types.TokenCacheWrite1h:
			usd += t * p.CacheWritePerToken
		default:
			// Unknown classes are deliberately not priced: silently
			// pricing an audio token at the text rate would be wrong
			// in both directions.
		}
	}
	return math.Round(usd*1e6) / 1e6
}

// Table is a loaded price table.
type Table struct {
	entries   map[string]entry
	fetchedAt time.Time
	source    string // "litellm@YYYY-MM-DD" or "file:<path>"
}

type entry struct {
	InputCostPerToken       float64 `json:"input_cost_per_token"`
	OutputCostPerToken      float64 `json:"output_cost_per_token"`
	CacheReadInputTokenCost float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputCost  float64 `json:"cache_creation_input_token_cost"`
	LiteLLMProvider         string  `json:"litellm_provider"`
}

type metadata struct {
	SourceURL string    `json:"source_url"`
	FetchedAt time.Time `json:"fetched_at"`
	SHA256    string    `json:"sha256"`
}

// Load returns the price table: the file at overridePath when set
// (STINT_PRICING_FILE), otherwise the embedded vendored copy.
func Load(overridePath string) (*Table, error) {
	if overridePath != "" {
		data, err := os.ReadFile(overridePath)
		if err != nil {
			return nil, fmt.Errorf("pricing override: %w", err)
		}
		t, err := parse(data)
		if err != nil {
			return nil, fmt.Errorf("pricing override %s: %w", overridePath, err)
		}
		t.source = "file:" + overridePath
		return t, nil
	}

	data, err := embedded.ReadFile("data/model_prices.json")
	if err != nil {
		return nil, err
	}
	t, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("embedded price table: %w", err)
	}
	metaRaw, err := embedded.ReadFile("data/metadata.json")
	if err != nil {
		return nil, err
	}
	var meta metadata
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		return nil, fmt.Errorf("embedded price metadata: %w", err)
	}
	t.fetchedAt = meta.FetchedAt
	t.source = "litellm@" + meta.FetchedAt.UTC().Format(time.DateOnly)
	return t, nil
}

func parse(data []byte) (*Table, error) {
	// The table's first key is "sample_spec", documentation rather than
	// a model; it decodes harmlessly and never matches a lookup.
	var entries map[string]entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	return &Table{entries: entries}, nil
}

// StaleAfter is how old the vendored table may grow before lookups
// start warning.
const StaleAfter = 30 * 24 * time.Hour

// Staleness returns a warning when the table's provenance is older
// than StaleAfter, and "" otherwise.
func (t *Table) Staleness(now time.Time) string {
	if t.fetchedAt.IsZero() {
		return "" // override files carry no provenance
	}
	if age := now.Sub(t.fetchedAt); age > StaleAfter {
		return fmt.Sprintf("pricing table is %d days old (run `just refresh-pricing`)", int(age.Hours()/24))
	}
	return ""
}

// Source describes the table for pricing_ref provenance.
func (t *Table) Source() string { return t.source }

// litellmProviders maps a stint provider to the litellm_provider values
// its models may legitimately resolve through. A candidate key whose
// entry belongs to a different provider family is skipped: bare model
// names collide across families and a silent cross-family match would
// misprice.
var litellmProviders = map[types.Provider][]string{
	types.ProviderAnthropic:  {"anthropic"},
	types.ProviderOpenAI:     {"openai"},
	types.ProviderBedrock:    {"bedrock", "bedrock_converse"},
	types.ProviderAzure:      {"azure"},
	types.ProviderOpenRouter: {"openrouter"},
	types.ProviderCerebras:   {"cerebras"},
}

// reBedrockGeo strips cross-region inference-profile geo prefixes:
// "eu.anthropic.claude…" → "anthropic.claude…". Geo-prefixed keys often
// exist in the table directly; the stripped form is the fallback.
var reBedrockGeo = regexp.MustCompile(`^([a-z]{2}(-[a-z]+)?|global)\.`)

// Lookup resolves the price for model as reported by provider. The
// boolean is false when no table entry matches; callers emit a
// tokens-only record and a warning, never a guessed price.
func (t *Table) Lookup(provider types.Provider, model string) (Price, bool) {
	var candidates []string
	switch provider {
	case types.ProviderBedrock:
		candidates = []string{model}
		if stripped := reBedrockGeo.ReplaceAllString(model, ""); stripped != model {
			candidates = append(candidates, stripped)
		}
	case types.ProviderAzure:
		candidates = []string{"azure/" + model, model}
	case types.ProviderOpenRouter:
		candidates = []string{"openrouter/" + model, model}
	case types.ProviderCerebras:
		candidates = []string{"cerebras/" + model, model}
	default:
		candidates = []string{model}
	}

	allowed := litellmProviders[provider]
	for _, key := range candidates {
		e, ok := t.entries[key]
		if !ok {
			continue
		}
		if !providerAllowed(e.LiteLLMProvider, allowed) {
			continue
		}
		if e.InputCostPerToken == 0 && e.OutputCostPerToken == 0 {
			continue // context-window-only entries carry no price
		}
		return Price{
			InputPerToken:      e.InputCostPerToken,
			OutputPerToken:     e.OutputCostPerToken,
			CacheReadPerToken:  e.CacheReadInputTokenCost,
			CacheWritePerToken: e.CacheCreationInputCost,
			Ref:                t.source + ":" + key,
		}, true
	}
	return Price{}, false
}

func providerAllowed(got string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if strings.EqualFold(got, a) {
			return true
		}
	}
	return false
}
