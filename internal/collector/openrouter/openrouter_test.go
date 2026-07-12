package openrouter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rxbynerd/stint/internal/types"
)

// Wire shapes and field names throughout this file follow
// https://openrouter.ai/docs/api-reference/analytics/get-user-activity
// and the neighbouring /credits and /key pages (retrieved 2026-07-12);
// OpenRouter flags the activity response schema provisional, hence
// Collect parses it leniently and this suite pins only the fields the
// collector actually reads.

// fixedNow is the injected clock for every test: 2026-07-12, so
// "yesterday" is 2026-07-11 and the 30-day retention cutoff is
// 2026-06-12.
func fixedNow() time.Time { return time.Date(2026, 7, 12, 15, 0, 0, 0, time.UTC) }

// countingServer serves handlers keyed by path and counts every
// request it receives, regardless of path, so tests can assert a
// collector made (or did not make) network calls.
type countingServer struct {
	*httptest.Server
	count atomic.Int32
}

func newCountingServer(t *testing.T, handlers map[string]http.HandlerFunc) *countingServer {
	t.Helper()
	mux := http.NewServeMux()
	for path, h := range handlers {
		mux.HandleFunc(path, h)
	}
	cs := &countingServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.count.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(cs.Close)
	return cs
}

// fixtureHandler serves the raw bytes of testdata/name as a JSON
// response.
func fixtureHandler(t *testing.T, name string) http.HandlerFunc {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}
}

// statusHandler serves status with body as its response.
func statusHandler(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(body))
	}
}

func TestCollect_HappyPath(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": fixtureHandler(t, "activity_happy.json"),
		"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
	})

	c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Records) != 2 {
		t.Fatalf("got %d records, want 2 (usage row + BYOK row): %+v", len(result.Records), result.Records)
	}

	usage := result.Records[0]
	if usage.Model != "anthropic/claude-sonnet-4.5" {
		t.Errorf("usage record model = %q", usage.Model)
	}
	if usage.Date != "2026-07-05" {
		t.Errorf("usage record date = %q", usage.Date)
	}
	if usage.Provider != types.ProviderOpenRouter {
		t.Errorf("usage record provider = %q", usage.Provider)
	}
	wantTokens := map[types.TokenClass]int64{
		types.TokenInput:     100000,
		types.TokenOutput:    25000,
		types.TokenReasoning: 5000,
	}
	if len(usage.Tokens) != len(wantTokens) {
		t.Fatalf("usage record tokens = %+v, want %+v", usage.Tokens, wantTokens)
	}
	for class, want := range wantTokens {
		if got := usage.Tokens[class]; got != want {
			t.Errorf("usage record tokens[%s] = %d, want %d", class, got, want)
		}
	}
	if usage.Requests != 42 {
		t.Errorf("usage record requests = %d, want 42", usage.Requests)
	}
	if usage.Dimensions["upstream_provider"] != "Anthropic" {
		t.Errorf("usage record upstream_provider = %q, want Anthropic", usage.Dimensions["upstream_provider"])
	}
	if usage.Cost == nil {
		t.Fatal("usage record cost is nil")
	}
	if usage.Cost.Amount != 12.345678 {
		t.Errorf("usage record cost amount = %v, want 12.345678", usage.Cost.Amount)
	}
	if usage.Cost.Currency != "USD" {
		t.Errorf("usage record cost currency = %q, want USD", usage.Cost.Currency)
	}
	if usage.Cost.Source != types.CostNative {
		t.Errorf("usage record cost source = %q, want native", usage.Cost.Source)
	}

	byok := result.Records[1]
	if byok.Model != "anthropic/claude-sonnet-4.5" {
		t.Errorf("byok record model = %q", byok.Model)
	}
	if byok.Dimensions["upstream_provider"] != "Anthropic" || byok.Dimensions["byok"] != "true" {
		t.Errorf("byok record dimensions = %+v, want upstream_provider=Anthropic byok=true", byok.Dimensions)
	}
	if len(byok.Tokens) != 0 {
		t.Errorf("byok record tokens = %+v, want none (cost-only row)", byok.Tokens)
	}
	if byok.Cost == nil || byok.Cost.Amount != 3.5 {
		t.Errorf("byok record cost = %+v, want amount 3.5", byok.Cost)
	}

	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "total usage $42.75 of $100.50 purchased") {
		t.Errorf("warnings = %v, want one credits summary warning", result.Warnings)
	}
}

func TestCollect_ZeroTokenClassesOmitted(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": fixtureHandler(t, "activity_zero_tokens.json"),
		"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
	})

	c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("got %d records, want 1 (no BYOK split, byok_usage_inference is 0)", len(result.Records))
	}
	rec := result.Records[0]
	if len(rec.Tokens) != 1 {
		t.Fatalf("tokens = %+v, want only input (completion and reasoning are zero)", rec.Tokens)
	}
	if got := rec.Tokens[types.TokenInput]; got != 1500 {
		t.Errorf("tokens[input] = %d, want 1500", got)
	}
	if _, ok := rec.Tokens[types.TokenOutput]; ok {
		t.Error("tokens[output] present, want omitted (zero)")
	}
	if _, ok := rec.Tokens[types.TokenReasoning]; ok {
		t.Error("tokens[reasoning] present, want omitted (zero)")
	}
}

func TestCollect_RetentionGuardBlocksBeforeAnyRequest(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": func(w http.ResponseWriter, r *http.Request) {
			t.Error("activity endpoint called; retention guard should have blocked before any network call")
		},
		"/api/v1/credits": func(w http.ResponseWriter, r *http.Request) {
			t.Error("credits endpoint called; retention guard should have blocked before any network call")
		},
	})

	c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
	_, err := c.Collect(context.Background(), types.Day("2026-06-01"))
	if err == nil {
		t.Fatal("Collect: want error for a day outside the 30-day retention window, got nil")
	}
	wantMsg := "openrouter: 2026-06-01 is outside the 30-day activity retention window — collect daily to avoid unrecoverable gaps"
	if err.Error() != wantMsg {
		t.Errorf("error = %q, want %q", err.Error(), wantMsg)
	}
	if n := srv.count.Load(); n != 0 {
		t.Errorf("server received %d requests, want 0", n)
	}
}

func TestCollect_MismatchedDateRowSkippedWithWarning(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": fixtureHandler(t, "activity_mismatched_date.json"),
		"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
	})

	c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("got %d records, want 1 (the matching row only)", len(result.Records))
	}

	var skipWarning string
	for _, w := range result.Warnings {
		if strings.Contains(w, "2026-07-04") {
			skipWarning = w
		}
	}
	if skipWarning == "" {
		t.Errorf("warnings = %v, want one naming the mismatched date 2026-07-04", result.Warnings)
	}
}

func TestCollect_CreditsSuccessAndForbiddenBothWarn(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		srv := newCountingServer(t, map[string]http.HandlerFunc{
			"/api/v1/activity": fixtureHandler(t, "activity_empty.json"),
			"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
		})
		c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
		result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
		if err != nil {
			t.Fatalf("Collect: %v", err)
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "credits:") {
			t.Errorf("warnings = %v, want one credits summary", result.Warnings)
		}
	})

	t.Run("forbidden", func(t *testing.T) {
		srv := newCountingServer(t, map[string]http.HandlerFunc{
			"/api/v1/activity": fixtureHandler(t, "activity_empty.json"),
			"/api/v1/credits":  statusHandler(http.StatusForbidden, `{"error":"forbidden"}`),
		})
		c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
		result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
		if err != nil {
			t.Fatalf("Collect: %v, want no error — credits failures are non-fatal", err)
		}
		if len(result.Warnings) != 1 {
			t.Fatalf("warnings = %v, want exactly one", result.Warnings)
		}
		if !strings.Contains(result.Warnings[0], "403") {
			t.Errorf("warning = %q, want it to name the HTTP status 403", result.Warnings[0])
		}
	})
}

func TestCollect_KeyMismatchWarning(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": fixtureHandler(t, "activity_recent.json"), // date 2026-07-11, usage 10.0
		"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
		"/api/v1/key":      fixtureHandler(t, "key_mismatch.json"), // usage_daily 20.0
	})

	c := New("sk-or-mgmt-test", "sk-or-api-test", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-11")) // yesterday relative to fixedNow
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var keyWarning string
	for _, w := range result.Warnings {
		if strings.HasPrefix(w, "key:") {
			keyWarning = w
		}
	}
	if keyWarning == "" {
		t.Fatalf("warnings = %v, want one key: mismatch warning (20.0 vs 10.0 is a 50%% difference)", result.Warnings)
	}
	if !strings.Contains(keyWarning, "20.0000") || !strings.Contains(keyWarning, "10.0000") {
		t.Errorf("key warning = %q, want it to cite both figures", keyWarning)
	}
}

func TestCollect_ActivityUnauthorizedFailsFast(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": statusHandler(http.StatusUnauthorized, `{"error":"invalid key"}`),
	})

	c := New("sk-or-mgmt-bad", "", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
	if err == nil {
		t.Fatal("Collect: want error on 401, got nil")
	}
	if len(result.Records) != 0 {
		t.Errorf("records = %+v, want none", result.Records)
	}
	if n := srv.count.Load(); n != 1 {
		t.Errorf("server received %d requests, want 1 (activity only; credits/key must not run after activity fails)", n)
	}
}

func TestCollect_EmptyDataYieldsEmptyResult(t *testing.T) {
	srv := newCountingServer(t, map[string]http.HandlerFunc{
		"/api/v1/activity": fixtureHandler(t, "activity_empty.json"),
		"/api/v1/credits":  fixtureHandler(t, "credits_success.json"),
	})

	c := New("sk-or-mgmt-test", "", fixedNow, WithBaseURL(srv.URL))
	result, err := c.Collect(context.Background(), types.Day("2026-07-05"))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(result.Records) != 0 {
		t.Errorf("records = %+v, want none", result.Records)
	}
}

func TestAvailable(t *testing.T) {
	c := New("", "", fixedNow)
	if ok, reason := c.Available(); ok || !strings.Contains(reason, "STINT_OPENROUTER_MANAGEMENT_KEY") {
		t.Errorf("Available() = (%v, %q), want (false, mentioning STINT_OPENROUTER_MANAGEMENT_KEY)", ok, reason)
	}

	c = New("sk-or-mgmt-test", "", fixedNow)
	if ok, reason := c.Available(); !ok {
		t.Errorf("Available() = (false, %q), want true", reason)
	}
}

func TestProvider(t *testing.T) {
	c := New("sk-or-mgmt-test", "", fixedNow)
	if got := c.Provider(); got != types.ProviderOpenRouter {
		t.Errorf("Provider() = %q, want %q", got, types.ProviderOpenRouter)
	}
}
