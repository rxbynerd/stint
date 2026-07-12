package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/config"
	"github.com/rxbynerd/stint/internal/store"
	"github.com/rxbynerd/stint/internal/types"
)

type fake struct {
	provider    types.Provider
	available   bool
	reason      string
	unsupported bool
	result      collector.Result
	err         error
}

func (f *fake) Provider() types.Provider  { return f.provider }
func (f *fake) Available() (bool, string) { return f.available, f.reason }
func (f *fake) Unsupported() bool         { return f.unsupported }
func (f *fake) Collect(context.Context, types.Day) (collector.Result, error) {
	return f.result, f.err
}

// newApp wires an App against fakes. The registry ignores config —
// these tests exercise the CLI contract, not credential resolution.
func newApp(t *testing.T, fakes ...*fake) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	app := &App{
		Stdout:  stdout,
		Stderr:  stderr,
		Environ: nil,
		Now:     func() time.Time { return time.Date(2026, 7, 12, 9, 0, 0, 0, time.UTC) },
		Registry: func(*config.Config) []Entry {
			entries := make([]Entry, len(fakes))
			for i, f := range fakes {
				entries[i] = Entry{Collector: f, EnvVars: []string{"STINT_FAKE_KEY"}}
			}
			return entries
		},
	}
	return app, stdout, stderr
}

func okRecord(p types.Provider) types.UsageRecord {
	return types.UsageRecord{
		Date:     "2026-07-11",
		Provider: p,
		Model:    "m",
		Tokens:   map[types.TokenClass]int64{types.TokenInput: 10},
		Cost:     &types.Cost{Amount: 1.25, Currency: "USD", Source: types.CostNative},
	}
}

func TestCollectAllOK(t *testing.T) {
	dir := t.TempDir()
	app, _, stderr := newApp(t,
		&fake{provider: "anthropic", available: true, result: collector.Result{Records: []types.UsageRecord{okRecord("anthropic")}}},
		&fake{provider: "openai", available: false, reason: "credential STINT_OPENAI_ADMIN_KEY not set"},
	)

	code := app.Run([]string{"collect", "--output", dir})
	if code != ExitOK {
		t.Fatalf("exit = %d, want %d; stderr:\n%s", code, ExitOK, stderr)
	}

	// Default day is yesterday UTC relative to the fixed clock.
	report, err := store.Load(store.Path(dir, "2026-07-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Providers) != 2 || len(report.Records) != 1 {
		t.Errorf("day file: %d providers, %d records", len(report.Providers), len(report.Records))
	}
	if !strings.Contains(stderr.String(), "skipped") {
		t.Errorf("summary missing skip line:\n%s", stderr)
	}
}

func TestCollectPartialExitCode(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := newApp(t,
		&fake{provider: "anthropic", available: true, result: collector.Result{Records: []types.UsageRecord{okRecord("anthropic")}}},
		&fake{provider: "openrouter", available: true, err: errors.New("activity: 500")},
	)

	if code := app.Run([]string{"collect", "--output", dir}); code != ExitPartial {
		t.Fatalf("exit = %d, want %d", code, ExitPartial)
	}

	// The day file is still written, with the failure recorded.
	report, err := store.Load(store.Path(dir, "2026-07-11"))
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, pr := range report.Providers {
		if pr.Provider == "openrouter" && pr.Status == types.StatusError {
			found = true
		}
	}
	if !found {
		t.Errorf("openrouter error not recorded: %+v", report.Providers)
	}
}

func TestCollectNoDataExitCode(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := newApp(t,
		&fake{provider: "anthropic", available: true, err: errors.New("usage_report: 500")},
		&fake{provider: "openrouter", available: true, err: errors.New("activity: 500")},
	)
	if code := app.Run([]string{"collect", "--output", dir}); code != ExitNoData {
		t.Fatalf("exit = %d, want %d", code, ExitNoData)
	}
	// Status-only day file still written.
	if _, err := store.Load(store.Path(dir, "2026-07-11")); err != nil {
		t.Fatalf("status-only day file missing: %v", err)
	}
}

func TestCollectExplicitSelectionBlocksPreFlight(t *testing.T) {
	dir := t.TempDir()
	app, _, stderr := newApp(t,
		&fake{provider: "anthropic", available: true},
		&fake{provider: "openai", available: false, reason: "credential STINT_OPENAI_ADMIN_KEY not set"},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--providers", "openai"}); code != ExitBlocked {
		t.Fatalf("exit = %d, want %d; stderr:\n%s", code, ExitBlocked, stderr)
	}
	// Pre-flight means no day file.
	if _, err := store.Load(store.Path(dir, "2026-07-11")); err == nil {
		t.Error("day file written despite pre-flight block")
	}
}

func TestCollectStrictBlocksPreFlight(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := newApp(t,
		&fake{provider: "anthropic", available: true},
		&fake{provider: "openai", available: false, reason: "credential STINT_OPENAI_ADMIN_KEY not set"},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--strict"}); code != ExitBlocked {
		t.Fatalf("exit = %d, want %d", code, ExitBlocked)
	}
}

func TestCollectUnknownProvider(t *testing.T) {
	app, _, stderr := newApp(t, &fake{provider: "anthropic", available: true})
	if code := app.Run([]string{"collect", "--providers", "closedai"}); code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown provider") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestCollectUnknownEnvVarFailsLoud(t *testing.T) {
	app, _, stderr := newApp(t, &fake{provider: "anthropic", available: true})
	app.Environ = []string{"STINT_TYPO_VAR=x"}
	if code := app.Run([]string{"collect"}); code != ExitUsage {
		t.Fatalf("exit = %d, want %d", code, ExitUsage)
	}
	if !strings.Contains(stderr.String(), "STINT_TYPO_VAR") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestCollectDateRange(t *testing.T) {
	dir := t.TempDir()
	app, _, _ := newApp(t,
		&fake{provider: "anthropic", available: true, result: collector.Result{Records: []types.UsageRecord{okRecord("anthropic")}}},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--since", "2026-07-09", "--until", "2026-07-10"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	for _, day := range []types.Day{"2026-07-09", "2026-07-10"} {
		if _, err := store.Load(store.Path(dir, day)); err != nil {
			t.Errorf("day file for %s missing: %v", day, err)
		}
	}
	if _, err := store.Load(store.Path(dir, "2026-07-11")); err == nil {
		t.Error("range collected a day outside --until")
	}
}

func TestCollectTodayWarns(t *testing.T) {
	dir := t.TempDir()
	app, _, stderr := newApp(t,
		&fake{provider: "anthropic", available: true},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--date", "2026-07-12"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(stderr.String(), "not a complete UTC day") {
		t.Errorf("missing incompleteness warning:\n%s", stderr)
	}
}

func TestCollectJSONFormat(t *testing.T) {
	dir := t.TempDir()
	app, stdout, _ := newApp(t,
		&fake{provider: "anthropic", available: true, result: collector.Result{Records: []types.UsageRecord{okRecord("anthropic")}}},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--format", "json"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	out := stdout.String()
	if !strings.Contains(out, `"schema_version":"1"`) || !strings.Contains(out, `"provider":"anthropic"`) {
		t.Errorf("stdout is not the day report JSON:\n%s", out)
	}
}

func TestCollectFlagValidation(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"date with since", []string{"collect", "--date", "2026-07-11", "--since", "2026-07-01"}, "--date cannot be combined"},
		{"until without since", []string{"collect", "--until", "2026-07-11"}, "--until requires --since"},
		{"reversed range", []string{"collect", "--since", "2026-07-11", "--until", "2026-07-01"}, "is before"},
		{"bad date", []string{"collect", "--date", "yesterday"}, "--date"},
		{"bad format", []string{"collect", "--format", "yaml"}, "unknown --format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, _, stderr := newApp(t, &fake{provider: "anthropic", available: true})
			if code := app.Run(tt.args); code != ExitUsage {
				t.Fatalf("exit = %d, want %d", code, ExitUsage)
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want to contain %q", stderr, tt.want)
			}
		})
	}
}

func TestProvidersTable(t *testing.T) {
	app, stdout, _ := newApp(t,
		&fake{provider: "anthropic", available: true},
		&fake{provider: "openai", available: false, reason: "credential STINT_OPENAI_ADMIN_KEY not set"},
		&fake{provider: "cerebras", available: false, reason: "no usage or billing API", unsupported: true},
	)
	if code := app.Run([]string{"providers"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	out := stdout.String()
	for _, want := range []string{"ready", "missing", "unsupported", "STINT_OPENAI_ADMIN_KEY"} {
		if !strings.Contains(out, want) {
			t.Errorf("providers table missing %q:\n%s", want, out)
		}
	}
}

func TestVersion(t *testing.T) {
	app, stdout, _ := newApp(t, &fake{provider: "anthropic", available: true})
	if code := app.Run([]string{"version"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(stdout.String(), "stint dev") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestDayFilePathConvention(t *testing.T) {
	// Guard the store path convention end to end from the CLI.
	dir := t.TempDir()
	app, _, _ := newApp(t,
		&fake{provider: "anthropic", available: true},
	)
	if code := app.Run([]string{"collect", "--output", dir, "--date", "2026-01-05"}); code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	want := filepath.Join(dir, "2026", "2026-01-05.json")
	if _, err := store.Load(want); err != nil {
		t.Errorf("expected day file at %s: %v", want, err)
	}
}
