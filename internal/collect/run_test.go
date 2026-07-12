package collect

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/types"
)

// fake is a scriptable collector.
type fake struct {
	provider    types.Provider
	available   bool
	reason      string
	unsupported bool
	collect     func(ctx context.Context, day types.Day) (collector.Result, error)
	// start, when set, is waited on before collect runs — the barrier
	// start-gate pattern for race tests.
	start *sync.WaitGroup
}

func (f *fake) Provider() types.Provider  { return f.provider }
func (f *fake) Available() (bool, string) { return f.available, f.reason }
func (f *fake) Unsupported() bool         { return f.unsupported }
func (f *fake) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	if f.start != nil {
		f.start.Wait()
	}
	return f.collect(ctx, day)
}

var fixedNow = func() time.Time { return time.Date(2026, 7, 12, 9, 0, 0, 0, time.UTC) }

func record(p types.Provider) types.UsageRecord {
	return types.UsageRecord{
		Date:     "2026-07-11",
		Provider: p,
		Model:    "some-model",
		Tokens:   map[types.TokenClass]int64{types.TokenInput: 1},
	}
}

func TestRunOutcomes(t *testing.T) {
	sentinel := errors.New("boom")
	cs := []collector.Collector{
		&fake{
			provider: "anthropic", available: true,
			collect: func(context.Context, types.Day) (collector.Result, error) {
				return collector.Result{Records: []types.UsageRecord{record("anthropic")}}, nil
			},
		},
		&fake{
			provider: "openai", available: false,
			reason: "credential STINT_OPENAI_ADMIN_KEY not set",
		},
		&fake{
			provider: "openrouter", available: true,
			collect: func(context.Context, types.Day) (collector.Result, error) {
				return collector.Result{Records: []types.UsageRecord{record("openrouter")}}, sentinel
			},
		},
		&fake{
			provider: "bedrock", available: true,
			collect: func(context.Context, types.Day) (collector.Result, error) {
				return collector.Result{}, sentinel
			},
		},
		&fake{
			provider: "cerebras", available: false,
			reason: "no usage or billing API", unsupported: true,
		},
	}

	outcomes := Run(context.Background(), cs, "2026-07-11", time.Minute, fixedNow)

	want := []struct {
		provider types.Provider
		status   string
	}{
		{"anthropic", types.StatusOK},
		{"openai", types.StatusSkipped},
		{"openrouter", types.StatusPartial},
		{"bedrock", types.StatusError},
		{"cerebras", types.StatusUnsupported},
	}
	if len(outcomes) != len(want) {
		t.Fatalf("got %d outcomes, want %d", len(outcomes), len(want))
	}
	for i, w := range want {
		if outcomes[i].Provider != w.provider || outcomes[i].Status != w.status {
			t.Errorf("outcome[%d] = %s/%s, want %s/%s",
				i, outcomes[i].Provider, outcomes[i].Status, w.provider, w.status)
		}
	}

	// Partial outcomes keep their records and their error.
	if or := outcomes[2]; len(or.Result.Records) != 1 || !errors.Is(or.Err, sentinel) {
		t.Errorf("partial outcome lost records or error: %+v", or)
	}

	// Skips never get a CollectedAt; runs always do.
	if !outcomes[1].CollectedAt.IsZero() || !outcomes[4].CollectedAt.IsZero() {
		t.Error("skipped collectors must not report CollectedAt")
	}
	if outcomes[0].CollectedAt.IsZero() {
		t.Error("collected outcome missing CollectedAt")
	}

	records := Records(outcomes)
	if len(records) != 2 {
		t.Errorf("Records() = %d records, want 2", len(records))
	}

	results := ProviderResults(outcomes)
	if results[1].Reason != "credential STINT_OPENAI_ADMIN_KEY not set" {
		t.Errorf("skip reason lost: %+v", results[1])
	}
	if results[2].Status != types.StatusPartial || results[2].Records != 1 {
		t.Errorf("partial result mapped wrongly: %+v", results[2])
	}
}

// TestRunConcurrent drives many collectors through a simultaneous start
// gate under -race: the outcomes slice is written from every goroutine,
// and this test proves those writes never alias.
func TestRunConcurrent(t *testing.T) {
	const n = 32
	var gate sync.WaitGroup
	gate.Add(1)
	cs := make([]collector.Collector, n)
	for i := range cs {
		p := types.Provider(string(rune('a' + i%26)))
		cs[i] = &fake{
			provider: p, available: true, start: &gate,
			collect: func(context.Context, types.Day) (collector.Result, error) {
				return collector.Result{Records: []types.UsageRecord{record(p)}}, nil
			},
		}
	}

	done := make(chan []Outcome)
	go func() { done <- Run(context.Background(), cs, "2026-07-11", time.Minute, time.Now) }()
	gate.Done() // release every collector at once

	select {
	case outcomes := <-done:
		for i, o := range outcomes {
			if o.Status != types.StatusOK || len(o.Result.Records) != 1 {
				t.Errorf("outcome[%d] = %s with %d records", i, o.Status, len(o.Result.Records))
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

// TestRunTimeout proves a stalled collector is bounded by the
// per-collector deadline and cannot stall the run.
func TestRunTimeout(t *testing.T) {
	cs := []collector.Collector{
		&fake{
			provider: "anthropic", available: true,
			collect: func(ctx context.Context, _ types.Day) (collector.Result, error) {
				<-ctx.Done()
				return collector.Result{}, ctx.Err()
			},
		},
		&fake{
			provider: "openrouter", available: true,
			collect: func(context.Context, types.Day) (collector.Result, error) {
				return collector.Result{Records: []types.UsageRecord{record("openrouter")}}, nil
			},
		},
	}

	start := time.Now()
	outcomes := Run(context.Background(), cs, "2026-07-11", 50*time.Millisecond, time.Now)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Run took %v, want bounded by per-collector timeout", elapsed)
	}

	if outcomes[0].Status != types.StatusError || !errors.Is(outcomes[0].Err, context.DeadlineExceeded) {
		t.Errorf("stalled collector outcome = %s (%v), want error/deadline", outcomes[0].Status, outcomes[0].Err)
	}
	if outcomes[1].Status != types.StatusOK {
		t.Errorf("healthy collector outcome = %s, want ok — a stalled sibling must not affect it", outcomes[1].Status)
	}
}
