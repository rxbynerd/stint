package types

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestParseDay(t *testing.T) {
	tests := []struct {
		in      string
		wantErr bool
	}{
		{"2026-07-11", false},
		{"2026-01-01", false},
		{"2024-02-29", false}, // leap day
		{"2026-02-29", true},  // not a leap year
		{"2026-13-01", true},
		{"2026-00-10", true},
		{"2026-06-31", true},
		{"2026-7-1", true}, // not zero-padded
		{"20260711", true},
		{"2026-07-11T00:00:00Z", true},
		{"yesterday", true},
		{"", true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			d, err := ParseDay(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseDay(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
			if err == nil && string(d) != tt.in {
				t.Fatalf("ParseDay(%q) = %q, want identity", tt.in, d)
			}
		})
	}
}

func TestDayBounds(t *testing.T) {
	d := Day("2026-07-11")
	if got, want := d.Start(), time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("Start() = %v, want %v", got, want)
	}
	if got, want := d.End(), time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("End() = %v, want %v", got, want)
	}
	if got, want := d.Next(), Day("2026-07-12"); got != want {
		t.Errorf("Next() = %v, want %v", got, want)
	}
	// Month and year rollovers.
	if got, want := Day("2026-12-31").Next(), Day("2027-01-01"); got != want {
		t.Errorf("Next() across year = %v, want %v", got, want)
	}
}

func TestDayOf(t *testing.T) {
	loc := time.FixedZone("BST", 3600)
	// 00:30 BST on 12 July is still 11 July in UTC.
	local := time.Date(2026, 7, 12, 0, 30, 0, 0, loc)
	if got, want := DayOf(local), Day("2026-07-11"); got != want {
		t.Errorf("DayOf(%v) = %v, want %v", local, got, want)
	}
}

// TestDayReportGolden locks the JSON wire form of a fully populated
// DayReport. A diff here is a schema change: additive is fine (update
// the golden), anything else needs a SchemaVersion bump and a
// DECISIONS.md entry.
func TestDayReportGolden(t *testing.T) {
	report := DayReport{
		SchemaVersion: SchemaVersion,
		Date:          Day("2026-07-11"),
		GeneratedAt:   time.Date(2026, 7, 12, 9, 0, 0, 0, time.UTC),
		Stint:         ToolInfo{Name: "stint", Version: "dev"},
		Providers: []ProviderResult{
			{
				Provider:    ProviderAnthropic,
				Status:      StatusOK,
				Records:     2,
				CollectedAt: time.Date(2026, 7, 12, 9, 0, 1, 0, time.UTC),
			},
			{
				Provider: ProviderOpenAI,
				Status:   StatusSkipped,
				Reason:   "credential STINT_OPENAI_ADMIN_KEY not set",
			},
			{
				Provider:    ProviderBedrock,
				Status:      StatusOK,
				Records:     2,
				Warnings:    []string{"no price for model example.unpriced-model-v9 (pricing table 2026-07-01)"},
				CollectedAt: time.Date(2026, 7, 12, 9, 0, 2, 0, time.UTC),
				Reconciliation: &Reconciliation{
					EstimatedTotal: 12.34,
					NativeTotal:    12.90,
					DeltaPct:       -4.341085,
				},
			},
		},
		Records: []UsageRecord{
			{
				Date:     Day("2026-07-11"),
				Provider: ProviderAnthropic,
				Model:    "claude-sonnet-4-5",
				Dimensions: map[string]string{
					DimWorkspaceID: "wrkspc_01abc",
					DimAPIKeyID:    "apikey_01xyz",
				},
				Tokens: map[TokenClass]int64{
					TokenInput:        120000,
					TokenOutput:       45000,
					TokenCacheRead:    900000,
					TokenCacheWrite5m: 30000,
				},
				Requests: 42,
			},
			{
				Date:       Day("2026-07-11"),
				Provider:   ProviderAnthropic,
				Dimensions: map[string]string{DimDescription: "Claude Sonnet 4.5 Usage - Input Tokens"},
				Cost:       &Cost{Amount: 3.60, Currency: "USD", Source: CostNative},
			},
			{
				Date:       Day("2026-07-11"),
				Provider:   ProviderBedrock,
				Model:      "anthropic.claude-sonnet-4-5",
				Dimensions: map[string]string{DimRegion: "eu-west-2"},
				Tokens:     map[TokenClass]int64{TokenInput: 5000, TokenOutput: 2000},
				Requests:   3,
				Cost: &Cost{
					Amount:     0.045,
					Currency:   "USD",
					Source:     CostEstimated,
					PricingRef: "litellm@2026-07-01:bedrock/anthropic.claude-sonnet-4-5",
				},
			},
			{
				Date:     Day("2026-07-11"),
				Provider: ProviderBedrock,
				Model:    "example.unpriced-model-v9",
				Tokens:   map[TokenClass]int64{TokenInput: 100, TokenOutput: 50},
				// Cost deliberately nil: tokens-only row for an
				// unpriced model.
			},
		},
	}

	got, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got = append(got, '\n')

	golden := filepath.Join("testdata", "golden", "dayreport.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("DayReport JSON drifted from golden.\nGot:\n%s\nWant:\n%s", got, want)
	}

	// And the round trip: the wire form must decode back to an equal value.
	var back DayReport
	if err := json.Unmarshal(got, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	back2, err := json.MarshalIndent(back, "", "  ")
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	back2 = append(back2, '\n')
	if string(back2) != string(got) {
		t.Errorf("round trip not stable.\nFirst:\n%s\nSecond:\n%s", got, back2)
	}
}

// TestUnknownTokenClassPreserved guards the open-vocabulary contract:
// a token class this build has no constant for must survive a decode/
// encode cycle untouched.
func TestUnknownTokenClassPreserved(t *testing.T) {
	in := []byte(`{"date":"2026-07-11","provider":"openrouter","tokens":{"x_openrouter_novel_class":7}}`)
	var rec UsageRecord
	if err := json.Unmarshal(in, &rec); err != nil {
		t.Fatal(err)
	}
	if got := rec.Tokens[TokenClass("x_openrouter_novel_class")]; got != 7 {
		t.Fatalf("unknown class = %d, want 7", got)
	}
}
