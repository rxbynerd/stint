// Package cerebras documents the one provider stint cannot collect
// from. As of 2026-07, Cerebras Cloud exposes usage and billing in its
// web console only — there is no usage, billing, or metrics API, so
// there is nothing for a collector to call. The stub keeps the
// provider visible in `stint providers` and day files as
// "unsupported" rather than silently absent.
//
// Fallback paths, in preference order, are recorded in
// docs/providers/cerebras.md: client-side token accounting (Cerebras
// responses are OpenAI-compatible and carry a usage object) priced via
// the table, or ingestion of harness telemetry once the OTLP service
// mode lands. Re-check inference-docs.cerebras.ai periodically; if a
// usage API ships, this package becomes a real collector.
package cerebras

import (
	"context"
	"errors"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/types"
)

const reason = "cerebras exposes no usage or billing API (console only); spend is estimable only client-side — see docs/providers/cerebras.md"

// Collector is the unsupported stub.
type Collector struct{}

// New builds the stub; it takes no configuration because nothing could
// use it.
func New() *Collector { return &Collector{} }

// Provider implements collector.Collector.
func (*Collector) Provider() types.Provider { return types.ProviderCerebras }

// Available implements collector.Collector; always false.
func (*Collector) Available() (bool, string) { return false, reason }

// Unsupported marks the unavailability as permanent rather than a
// missing credential.
func (*Collector) Unsupported() bool { return true }

// Collect implements collector.Collector; it cannot succeed.
func (*Collector) Collect(context.Context, types.Day) (collector.Result, error) {
	return collector.Result{}, errors.New(reason)
}
