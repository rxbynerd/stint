//go:build smoke

package bedrock

// Live shape test against real CloudWatch and Cost Explorer. Run via
// `just smoke` after `aws sso login`; requires STINT_SMOKE_BEDROCK_REGIONS
// (comma-separated) in the environment. Asserts shape only.
//
// Note: each run makes one Cost Explorer request, which AWS bills at
// $0.01.

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

func TestSmoke(t *testing.T) {
	regions := os.Getenv("STINT_SMOKE_BEDROCK_REGIONS")
	if regions == "" {
		t.Skip("STINT_SMOKE_BEDROCK_REGIONS not set")
	}

	table, err := pricing.Load("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	c, err := NewFromConfig(ctx, strings.Split(regions, ","), table)
	if err != nil {
		t.Fatal(err)
	}

	day := types.DayOf(time.Now().UTC().AddDate(0, 0, -1))
	result, err := c.Collect(ctx, day)
	if err != nil {
		t.Fatalf("collect %s: %v", day, err)
	}

	for _, r := range result.Records {
		if r.Date != day || r.Provider != types.ProviderBedrock {
			t.Errorf("record identity wrong: %+v", r)
		}
		if r.Model != "" {
			t.Logf("usage: region=%s model=%s tokens=%v requests=%d cost=%+v",
				r.Dimensions[types.DimRegion], r.Model, r.Tokens, r.Requests, r.Cost)
		} else if r.Cost != nil {
			t.Logf("native cost: %.6f %s", r.Cost.Amount, r.Cost.Currency)
		}
	}
	if result.Reconciliation != nil {
		t.Logf("reconciliation: estimated=%.6f native=%.6f delta=%.2f%%",
			result.Reconciliation.EstimatedTotal, result.Reconciliation.NativeTotal, result.Reconciliation.DeltaPct)
	}
	t.Logf("warnings: %v", result.Warnings)
}
