// Package collector defines the seam every provider adapter implements.
// It deliberately contains no implementations: each provider package
// (anthropic, openai, openrouter, bedrock, azure, cerebras) satisfies
// the interface, and the collect orchestrator drives any set of them
// without knowing which providers exist.
package collector

import (
	"context"

	"github.com/rxbynerd/stint/internal/types"
)

// Collector is one provider's collection adapter.
type Collector interface {
	// Provider identifies the adapter.
	Provider() types.Provider

	// Available reports whether the collector can run: credentials
	// present, required configuration set. The reason explains a false
	// result — it is surfaced by `stint providers` and as the skip
	// reason in day files, so it names environment variables and never
	// echoes values. Available must not touch the network.
	Available() (ok bool, reason string)

	// Collect returns normalised records for one UTC day. Collect must
	// honour ctx cancellation; the orchestrator applies a per-collector
	// deadline. Partial success is legal and encouraged: return the
	// records gathered so far alongside the error that stopped
	// collection.
	Collect(ctx context.Context, day types.Day) (Result, error)
}

// Unsupported optionally marks a collector whose provider exposes no
// usable usage or billing API (Cerebras in v1). Such collectors are
// reported with status "unsupported" rather than "skipped": no
// credential or configuration change can make them collect.
type Unsupported interface {
	Unsupported() bool
}

// Result is one collector's output for one day.
type Result struct {
	Records  []types.UsageRecord
	Warnings []string
	// Reconciliation compares estimated against native cost; only the
	// telemetry-shaped collectors (bedrock, azure) set it.
	Reconciliation *types.Reconciliation
}
