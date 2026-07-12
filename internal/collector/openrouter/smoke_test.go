//go:build smoke

package openrouter

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

// TestSmoke hits the live OpenRouter API. It is excluded from the
// default test run (build tag "smoke") and must be invoked explicitly:
//
//	go test -tags smoke ./internal/collector/openrouter/...
//
// It reads credentials from the environment and never runs otherwise.
func TestSmoke(t *testing.T) {
	managementKey := os.Getenv("STINT_OPENROUTER_MANAGEMENT_KEY")
	if managementKey == "" {
		t.Skip("STINT_OPENROUTER_MANAGEMENT_KEY not set")
	}
	apiKey := os.Getenv("STINT_OPENROUTER_KEY") // optional

	c := New(managementKey, apiKey, time.Now)
	yesterday := types.DayOf(time.Now().AddDate(0, 0, -1))

	result, err := c.Collect(context.Background(), yesterday)
	if err != nil {
		t.Fatalf("Collect(%s): %v", yesterday, err)
	}

	for i, rec := range result.Records {
		if rec.Date != yesterday {
			t.Errorf("record %d date = %q, want %q", i, rec.Date, yesterday)
		}
		if rec.Provider != types.ProviderOpenRouter {
			t.Errorf("record %d provider = %q, want %q", i, rec.Provider, types.ProviderOpenRouter)
		}
		if rec.Cost != nil && rec.Cost.Source != types.CostNative {
			t.Errorf("record %d cost source = %q, want native", i, rec.Cost.Source)
		}
	}

	t.Logf("collected %d records for %s", len(result.Records), yesterday)

	creditsWorked := false
	for _, w := range result.Warnings {
		t.Logf("warning: %s", w)
		if !creditsWorked {
			// checkCredits' success message starts "credits: total
			// usage"; any other "credits:"-prefixed warning names an
			// HTTP failure and its status — this is the open research
			// question about which key scope /credits accepts.
			creditsWorked = len(w) > len("credits: total usage") && w[:len("credits: total usage")] == "credits: total usage"
		}
	}
	t.Logf("/credits worked with the management key: %v", creditsWorked)
}
