//go:build smoke

package azure

// Live shape test against real Azure Monitor and Cost Management. Run
// via `just smoke` after `az login`; requires STINT_AZURE_SUBSCRIPTION_ID
// and STINT_AZURE_RESOURCE_IDS in the environment. Asserts shape only.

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
	subscription := os.Getenv("STINT_AZURE_SUBSCRIPTION_ID")
	resources := os.Getenv("STINT_AZURE_RESOURCE_IDS")
	if subscription == "" || resources == "" {
		t.Skip("STINT_AZURE_SUBSCRIPTION_ID / STINT_AZURE_RESOURCE_IDS not set")
	}

	table, err := pricing.Load("")
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewFromDefaultCredential(subscription, strings.Split(resources, ","), nil, table)
	if err != nil {
		t.Fatal(err)
	}

	day := types.DayOf(time.Now().UTC().AddDate(0, 0, -1))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	result, err := c.Collect(ctx, day)
	if err != nil {
		t.Fatalf("collect %s: %v", day, err)
	}

	for _, r := range result.Records {
		if r.Date != day || r.Provider != types.ProviderAzure {
			t.Errorf("record identity wrong: %+v", r)
		}
		if r.Tokens != nil {
			t.Logf("usage: deployment=%s model=%s tokens=%v cost=%+v",
				r.Dimensions[types.DimDeployment], r.Model, r.Tokens, r.Cost)
		} else if r.Cost != nil {
			t.Logf("native cost: %s %.6f %s", r.Dimensions[types.DimResourceID], r.Cost.Amount, r.Cost.Currency)
		}
	}
	if result.Reconciliation != nil {
		t.Logf("reconciliation: estimated=%.6f native=%.6f delta=%.2f%%",
			result.Reconciliation.EstimatedTotal, result.Reconciliation.NativeTotal, result.Reconciliation.DeltaPct)
	}
	t.Logf("warnings: %v", result.Warnings)
}
