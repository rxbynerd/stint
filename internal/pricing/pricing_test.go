package pricing

import (
	"strings"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

// table returns a Table over a hand-written entry set so lookup tests
// do not depend on the vendored file's churn.
func table() *Table {
	return &Table{
		entries: map[string]entry{
			"claude-sonnet-4-5": {
				InputCostPerToken: 3e-6, OutputCostPerToken: 1.5e-5,
				CacheReadInputTokenCost: 3e-7, CacheCreationInputCost: 3.75e-6,
				LiteLLMProvider: "anthropic",
			},
			"gpt-5.4": {
				InputCostPerToken: 1.25e-6, OutputCostPerToken: 1e-5,
				LiteLLMProvider: "openai",
			},
			"anthropic.claude-sonnet-4-5-20250929-v1:0": {
				InputCostPerToken: 3e-6, OutputCostPerToken: 1.5e-5,
				LiteLLMProvider: "bedrock_converse",
			},
			"eu.anthropic.claude-haiku-4-5-20251001-v1:0": {
				InputCostPerToken: 1e-6, OutputCostPerToken: 5e-6,
				LiteLLMProvider: "bedrock_converse",
			},
			"azure/gpt-5.4": {
				InputCostPerToken: 1.25e-6, OutputCostPerToken: 1e-5,
				LiteLLMProvider: "azure",
			},
			// A bare key from a different family, to prove the
			// provider check refuses cross-family matches.
			"qwen-3-coder": {
				InputCostPerToken: 1e-6, OutputCostPerToken: 2e-6,
				LiteLLMProvider: "dashscope",
			},
			// Context-window-only entry: present, but priceless.
			"claude-instant-legacy": {
				LiteLLMProvider: "anthropic",
			},
		},
		fetchedAt: time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC),
		source:    "litellm@2026-07-12",
	}
}

func TestLookup(t *testing.T) {
	tests := []struct {
		name     string
		provider types.Provider
		model    string
		wantOK   bool
		wantKey  string // suffix of Ref when found
	}{
		{"anthropic bare", types.ProviderAnthropic, "claude-sonnet-4-5", true, ":claude-sonnet-4-5"},
		{"openai bare", types.ProviderOpenAI, "gpt-5.4", true, ":gpt-5.4"},
		{"bedrock direct", types.ProviderBedrock, "anthropic.claude-sonnet-4-5-20250929-v1:0", true, ":anthropic.claude-sonnet-4-5-20250929-v1:0"},
		{"bedrock geo key present", types.ProviderBedrock, "eu.anthropic.claude-haiku-4-5-20251001-v1:0", true, ":eu.anthropic.claude-haiku-4-5-20251001-v1:0"},
		{"bedrock geo stripped fallback", types.ProviderBedrock, "us.anthropic.claude-sonnet-4-5-20250929-v1:0", true, ":anthropic.claude-sonnet-4-5-20250929-v1:0"},
		{"azure prefixed", types.ProviderAzure, "gpt-5.4", true, ":azure/gpt-5.4"},
		{"unknown model", types.ProviderBedrock, "example.unpriced-model-v9", false, ""},
		{"cross-family bare key refused", types.ProviderOpenAI, "qwen-3-coder", false, ""},
		{"priceless entry refused", types.ProviderAnthropic, "claude-instant-legacy", false, ""},
	}
	tab := table()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			price, ok := tab.Lookup(tt.provider, tt.model)
			if ok != tt.wantOK {
				t.Fatalf("Lookup(%s, %q) ok = %v, want %v", tt.provider, tt.model, ok, tt.wantOK)
			}
			if ok && !strings.HasSuffix(price.Ref, tt.wantKey) {
				t.Errorf("Ref = %q, want suffix %q", price.Ref, tt.wantKey)
			}
		})
	}
}

func TestEstimate(t *testing.T) {
	price := Price{
		InputPerToken:      3e-6,
		OutputPerToken:     1.5e-5,
		CacheReadPerToken:  3e-7,
		CacheWritePerToken: 3.75e-6,
	}
	tokens := map[types.TokenClass]int64{
		types.TokenInput:        1_000_000, // 3.00
		types.TokenOutput:       100_000,   // 1.50
		types.TokenReasoning:    100_000,   // 1.50 (billed as output)
		types.TokenCacheRead:    1_000_000, // 0.30
		types.TokenCacheWrite5m: 100_000,   // 0.375
		types.TokenCacheWrite1h: 100_000,   // 0.375
		// Unknown classes must not be priced.
		types.TokenClass("x_test_mystery"): 1_000_000_000,
	}
	if got, want := price.Estimate(tokens), 7.05; got != want {
		t.Errorf("Estimate = %v, want %v", got, want)
	}
}

func TestEstimateRounding(t *testing.T) {
	price := Price{InputPerToken: 3e-6}
	got := price.Estimate(map[types.TokenClass]int64{types.TokenInput: 1})
	if got != 0.000003 {
		t.Errorf("Estimate = %v, want 0.000003", got)
	}
	// A sub-precision amount rounds rather than sprawling.
	price = Price{InputPerToken: 1.23456789e-7}
	got = price.Estimate(map[types.TokenClass]int64{types.TokenInput: 1})
	if got != 0 {
		t.Errorf("Estimate = %v, want 0 after 6dp rounding", got)
	}
}

func TestStaleness(t *testing.T) {
	tab := table()
	if w := tab.Staleness(time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)); w != "" {
		t.Errorf("fresh table warned: %q", w)
	}
	w := tab.Staleness(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(w, "refresh-pricing") {
		t.Errorf("stale table did not warn usefully: %q", w)
	}
	// Override tables have no provenance and never warn.
	tab.fetchedAt = time.Time{}
	if w := tab.Staleness(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); w != "" {
		t.Errorf("provenance-free table warned: %q", w)
	}
}

// TestEmbeddedTableLoads proves the vendored file parses and resolves
// current models for each provider family stint estimates for.
func TestEmbeddedTableLoads(t *testing.T) {
	tab, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if tab.fetchedAt.IsZero() {
		t.Error("embedded metadata missing fetched_at")
	}
	if _, ok := tab.Lookup(types.ProviderBedrock, "anthropic.claude-sonnet-4-5-20250929-v1:0"); !ok {
		t.Error("vendored table cannot price a current Bedrock Claude model")
	}
	if _, ok := tab.Lookup(types.ProviderAzure, "gpt-5.4"); !ok {
		t.Error("vendored table cannot price a current Azure GPT model")
	}
}
