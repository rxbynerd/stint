// Package collect orchestrates a set of collectors for one UTC day. It
// is a pure function over the collector seam: no environment reads, no
// file writes, no knowledge of specific providers.
package collect

import (
	"context"
	"sync"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/types"
)

// Outcome is one collector's fate for the run: its result (possibly
// partial) and how the run should describe it.
type Outcome struct {
	Provider types.Provider
	Status   string // types.Status*
	Reason   string // for skipped/unsupported/error outcomes
	Result   collector.Result
	Err      error
	// CollectedAt is when collection finished; zero when it never ran.
	CollectedAt time.Time
}

// Run collects day from every collector concurrently. Unavailable
// collectors are reported as skipped without a network call. Each
// available collector gets its own timeout-bounded context; one
// collector failing or stalling never cancels the others. The returned
// outcomes preserve the input order.
func Run(ctx context.Context, cs []collector.Collector, day types.Day, timeout time.Duration, now func() time.Time) []Outcome {
	outcomes := make([]Outcome, len(cs))
	var wg sync.WaitGroup
	for i, c := range cs {
		outcomes[i].Provider = c.Provider()
		if ok, reason := c.Available(); !ok {
			outcomes[i].Status = types.StatusSkipped
			if u, isU := c.(collector.Unsupported); isU && u.Unsupported() {
				outcomes[i].Status = types.StatusUnsupported
			}
			outcomes[i].Reason = reason
			continue
		}
		wg.Add(1)
		go func(i int, c collector.Collector) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			result, err := c.Collect(cctx, day)
			outcomes[i].Result = result
			outcomes[i].Err = err
			outcomes[i].CollectedAt = now().UTC()
			switch {
			case err == nil:
				outcomes[i].Status = types.StatusOK
			case len(result.Records) > 0:
				outcomes[i].Status = types.StatusPartial
				outcomes[i].Reason = err.Error()
			default:
				outcomes[i].Status = types.StatusError
				outcomes[i].Reason = err.Error()
			}
		}(i, c)
	}
	wg.Wait()
	return outcomes
}

// ProviderResults converts outcomes to the day-file form.
func ProviderResults(outcomes []Outcome) []types.ProviderResult {
	results := make([]types.ProviderResult, len(outcomes))
	for i, o := range outcomes {
		results[i] = types.ProviderResult{
			Provider:       o.Provider,
			Status:         o.Status,
			Reason:         o.Reason,
			Records:        len(o.Result.Records),
			Warnings:       o.Result.Warnings,
			CollectedAt:    o.CollectedAt,
			Reconciliation: o.Result.Reconciliation,
		}
	}
	return results
}

// Records flattens every outcome's records, preserving collector order.
func Records(outcomes []Outcome) []types.UsageRecord {
	var records []types.UsageRecord
	for _, o := range outcomes {
		records = append(records, o.Result.Records...)
	}
	return records
}
