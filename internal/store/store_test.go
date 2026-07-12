package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

func report(date types.Day, providers []types.ProviderResult, records []types.UsageRecord) types.DayReport {
	return types.DayReport{
		SchemaVersion: types.SchemaVersion,
		Date:          date,
		GeneratedAt:   time.Date(2026, 7, 12, 9, 0, 0, 0, time.UTC),
		Stint:         types.ToolInfo{Name: "stint", Version: "dev"},
		Providers:     providers,
		Records:       records,
	}
}

func usage(p types.Provider, model string, input int64) types.UsageRecord {
	return types.UsageRecord{
		Date:     "2026-07-11",
		Provider: p,
		Model:    model,
		Tokens:   map[types.TokenClass]int64{types.TokenInput: input},
	}
}

func TestPath(t *testing.T) {
	got := Path("data", "2026-07-11")
	want := filepath.Join("data", "2026", "2026-07-11.json")
	if got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
}

func TestWriteThenLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	r := report("2026-07-11",
		[]types.ProviderResult{{Provider: "anthropic", Status: types.StatusOK, Records: 1}},
		[]types.UsageRecord{usage("anthropic", "claude-sonnet-4-5", 100)},
	)
	path, err := Write(dir, r, false)
	if err != nil {
		t.Fatal(err)
	}
	if path != Path(dir, "2026-07-11") {
		t.Errorf("Write returned %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Errorf("file mode = %o, want 644", perm)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Date != r.Date || len(back.Records) != 1 || back.Records[0].Model != "claude-sonnet-4-5" {
		t.Errorf("round trip mismatch: %+v", back)
	}
}

// TestMergeBackfill is the case merge-by-provider exists for: OpenAI's
// admin key arrives after the first collection, and a second run for
// the same day must add OpenAI's data without disturbing Anthropic's.
func TestMergeBackfill(t *testing.T) {
	dir := t.TempDir()

	first := report("2026-07-11",
		[]types.ProviderResult{
			{Provider: "anthropic", Status: types.StatusOK, Records: 1},
			{Provider: "openai", Status: types.StatusSkipped, Reason: "credential STINT_OPENAI_ADMIN_KEY not set"},
		},
		[]types.UsageRecord{usage("anthropic", "claude-sonnet-4-5", 100)},
	)
	if _, err := Write(dir, first, false); err != nil {
		t.Fatal(err)
	}

	// Second run: only OpenAI collected this time.
	second := report("2026-07-11",
		[]types.ProviderResult{{Provider: "openai", Status: types.StatusOK, Records: 1}},
		[]types.UsageRecord{usage("openai", "gpt-5.4", 200)},
	)
	if _, err := Write(dir, second, false); err != nil {
		t.Fatal(err)
	}

	got, err := Load(Path(dir, "2026-07-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Providers) != 2 {
		t.Fatalf("providers = %+v, want anthropic retained + openai updated", got.Providers)
	}
	// normalise sorts by provider: anthropic first.
	if got.Providers[0].Provider != "anthropic" || got.Providers[0].Status != types.StatusOK {
		t.Errorf("anthropic entry lost: %+v", got.Providers[0])
	}
	if got.Providers[1].Provider != "openai" || got.Providers[1].Status != types.StatusOK {
		t.Errorf("openai entry not updated: %+v", got.Providers[1])
	}
	if len(got.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(got.Records))
	}
	if got.Records[0].Provider != "anthropic" || got.Records[1].Provider != "openai" {
		t.Errorf("records not sorted by provider: %+v", got.Records)
	}
}

// TestMergeReplacesProvider proves a re-collected provider's old
// records do not survive alongside its new ones.
func TestMergeReplacesProvider(t *testing.T) {
	dir := t.TempDir()

	first := report("2026-07-11",
		[]types.ProviderResult{{Provider: "bedrock", Status: types.StatusOK, Records: 2}},
		[]types.UsageRecord{
			usage("bedrock", "anthropic.claude-sonnet-4-5", 100),
			usage("bedrock", "anthropic.claude-haiku-4-5", 50),
		},
	)
	if _, err := Write(dir, first, false); err != nil {
		t.Fatal(err)
	}

	// Re-collection after Cost Explorer settled: one refreshed record.
	second := report("2026-07-11",
		[]types.ProviderResult{{Provider: "bedrock", Status: types.StatusOK, Records: 1}},
		[]types.UsageRecord{usage("bedrock", "anthropic.claude-sonnet-4-5", 120)},
	)
	if _, err := Write(dir, second, false); err != nil {
		t.Fatal(err)
	}

	got, err := Load(Path(dir, "2026-07-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != 1 || got.Records[0].Tokens[types.TokenInput] != 120 {
		t.Errorf("stale bedrock records survived the merge: %+v", got.Records)
	}
}

func TestReplaceRewritesWholeFile(t *testing.T) {
	dir := t.TempDir()

	first := report("2026-07-11",
		[]types.ProviderResult{{Provider: "anthropic", Status: types.StatusOK, Records: 1}},
		[]types.UsageRecord{usage("anthropic", "claude-sonnet-4-5", 100)},
	)
	if _, err := Write(dir, first, false); err != nil {
		t.Fatal(err)
	}

	second := report("2026-07-11",
		[]types.ProviderResult{{Provider: "openai", Status: types.StatusOK, Records: 1}},
		[]types.UsageRecord{usage("openai", "gpt-5.4", 200)},
	)
	if _, err := Write(dir, second, true); err != nil {
		t.Fatal(err)
	}

	got, err := Load(Path(dir, "2026-07-11"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Providers) != 1 || got.Providers[0].Provider != "openai" {
		t.Errorf("replace retained old providers: %+v", got.Providers)
	}
}

func TestMergeRefusesSchemaMismatch(t *testing.T) {
	dir := t.TempDir()

	first := report("2026-07-11",
		[]types.ProviderResult{{Provider: "anthropic", Status: types.StatusOK}},
		nil,
	)
	first.SchemaVersion = "0-experimental"
	if _, err := Write(dir, first, false); err != nil {
		t.Fatal(err)
	}

	second := report("2026-07-11",
		[]types.ProviderResult{{Provider: "anthropic", Status: types.StatusOK}},
		nil,
	)
	_, err := Write(dir, second, false)
	if err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("Write() error = %v, want schema mismatch pointing at --replace", err)
	}

	// And --replace does rewrite it.
	if _, err := Write(dir, second, true); err != nil {
		t.Fatal(err)
	}
}

func TestWriteIsDeterministic(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	r := report("2026-07-11",
		[]types.ProviderResult{
			{Provider: "openrouter", Status: types.StatusOK, Records: 1},
			{Provider: "anthropic", Status: types.StatusOK, Records: 1},
		},
		[]types.UsageRecord{
			usage("openrouter", "some/model", 10),
			usage("anthropic", "claude-sonnet-4-5", 20),
		},
	)
	p1, err := Write(dir1, r, false)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Write(dir2, r, false)
	if err != nil {
		t.Fatal(err)
	}
	b1, _ := os.ReadFile(p1)
	b2, _ := os.ReadFile(p2)
	if string(b1) != string(b2) {
		t.Error("identical reports produced different files")
	}
	if !strings.Contains(string(b1), `"anthropic"`) {
		t.Error("expected content missing")
	}
}
