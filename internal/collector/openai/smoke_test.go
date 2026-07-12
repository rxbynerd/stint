//go:build smoke

package openai

// Live shape test against the real OpenAI Admin API. Run via
// `just smoke` with STINT_OPENAI_ADMIN_KEY resolved by op run. Asserts
// response shape only, never values: real spend varies. Also our
// measurement of the (undocumented) admin-data latency — compare the
// logged totals against the platform dashboard.

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

func TestSmoke(t *testing.T) {
	key := os.Getenv("STINT_OPENAI_ADMIN_KEY")
	if key == "" {
		t.Skip("STINT_OPENAI_ADMIN_KEY not set")
	}

	day := types.DayOf(time.Now().UTC().AddDate(0, 0, -1))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	result, err := New(key).Collect(ctx, day)
	if err != nil {
		t.Fatalf("collect %s: %v", day, err)
	}

	var usage, cost int
	var totalUSD float64
	for _, r := range result.Records {
		if r.Date != day || r.Provider != types.ProviderOpenAI {
			t.Errorf("record identity wrong: %+v", r)
		}
		for class, n := range r.Tokens {
			if n < 0 {
				t.Errorf("negative %s tokens: %+v", class, r)
			}
		}
		if r.Cost != nil {
			cost++
			if r.Cost.Currency != "USD" || r.Cost.Source != types.CostNative {
				t.Errorf("cost shape wrong: %+v", r.Cost)
			}
			totalUSD += r.Cost.Amount
		} else {
			usage++
		}
	}
	t.Logf("day %s: %d usage records, %d cost records, $%.4f native, warnings: %v",
		day, usage, cost, totalUSD, result.Warnings)
}
