package anthropic

// Wire shapes exercised here follow Anthropic's Admin API reference
// (https://platform.claude.com/docs/en/api/admin-api/usage-cost/get-messages-usage-report
// and https://platform.claude.com/docs/en/api/admin-api/usage-cost/get-cost-report),
// retrieved 2026-07-12. The shapes were cross-checked from
// documentation; the build-tagged smoke test is the live verifier.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

var update = flag.Bool("update", false, "rewrite golden files")

const day = types.Day("2026-07-11") // Start() 2026-07-11T00:00:00Z, End() 2026-07-12T00:00:00Z

// serve starts an httptest.Server running handler and returns a
// Collector pointed at it with a well-formed test admin key.
func serve(t *testing.T, handler http.HandlerFunc) *Collector {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New("sk-ant-admin-test", WithBaseURL(srv.URL))
}

// fixture reads a testdata JSON file. Read upfront in the test
// goroutine so handlers only ever write pre-loaded bytes — t.Fatal
// from a request goroutine does not fail the test correctly.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestAvailable(t *testing.T) {
	if ok, _ := New("sk-ant-admin-x").Available(); !ok {
		t.Error("keyed collector unavailable")
	}
	ok, reason := New("").Available()
	if ok {
		t.Error("keyless collector available")
	}
	if !strings.Contains(reason, "STINT_ANTHROPIC_ADMIN_KEY") {
		t.Errorf("reason = %q", reason)
	}
}

func TestCollectHappyPath(t *testing.T) {
	usage := fixture(t, "usage_happy.json")
	cost := fixture(t, "cost_happy.json")

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-api-key"); got != "sk-ant-admin-test" {
			t.Errorf("x-api-key = %q", got)
		}
		if got := r.Header.Get("anthropic-version"); got != "2023-06-01" {
			t.Errorf("anthropic-version = %q", got)
		}
		if got := r.URL.Query().Get("starting_at"); got != "2026-07-11T00:00:00Z" {
			t.Errorf("starting_at = %q", got)
		}
		if got := r.URL.Query().Get("ending_at"); got != "2026-07-12T00:00:00Z" {
			t.Errorf("ending_at = %q", got)
		}

		switch r.URL.Path {
		case usageReportPath:
			if got := r.URL.Query().Get("bucket_width"); got != "1d" {
				t.Errorf("bucket_width = %q", got)
			}
			if got := r.URL.Query()["group_by[]"]; len(got) != 3 {
				t.Errorf("group_by[] = %v, want 3 values", got)
			}
			w.Write(usage)
		case costReportPath:
			if got := r.URL.Query()["group_by[]"]; len(got) != 2 {
				t.Errorf("group_by[] = %v, want 2 values", got)
			}
			w.Write(cost)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 5 {
		t.Fatalf("records = %d, want 5", len(result.Records))
	}

	sonnet := result.Records[0]
	wantTokens := map[types.TokenClass]int64{
		types.TokenInput:        120000,
		types.TokenOutput:       45000,
		types.TokenCacheRead:    900000,
		types.TokenCacheWrite5m: 30000,
		types.TokenCacheWrite1h: 5000,
	}
	for class, want := range wantTokens {
		if got := sonnet.Tokens[class]; got != want {
			t.Errorf("sonnet tokens[%s] = %d, want %d", class, got, want)
		}
	}
	if sonnet.Model != "claude-sonnet-4-5" {
		t.Errorf("sonnet model = %q", sonnet.Model)
	}
	if sonnet.Dimensions[types.DimWorkspaceID] != "wrkspc_01abc" || sonnet.Dimensions[types.DimAPIKeyID] != "apikey_01xyz" {
		t.Errorf("sonnet dims = %+v", sonnet.Dimensions)
	}

	opus := result.Records[1]
	if opus.Tokens[types.TokenInput] != 1000 || opus.Tokens[types.TokenOutput] != 500 {
		t.Errorf("opus tokens = %+v", opus.Tokens)
	}
	if opus.Dimensions != nil {
		t.Errorf("opus dims = %+v, want nil (both group-by fields null)", opus.Dimensions)
	}
	if _, present := opus.Tokens[types.TokenCacheRead]; present {
		t.Error("zero cache_read not omitted")
	}

	webSearch := result.Records[2]
	if webSearch.Requests != 7 {
		t.Errorf("web search requests = %d, want 7", webSearch.Requests)
	}
	if webSearch.Tokens != nil {
		t.Errorf("web search record carries tokens: %+v", webSearch.Tokens)
	}
	if webSearch.Dimensions[types.DimDescription] != "server_tool_use.web_search_requests" {
		t.Errorf("web search dims = %+v", webSearch.Dimensions)
	}
	if webSearch.Model != "claude-opus-4-1" {
		t.Errorf("web search model = %q", webSearch.Model)
	}

	costSonnet := result.Records[3]
	if costSonnet.Cost == nil {
		t.Fatal("cost record missing Cost")
	}
	if costSonnet.Cost.Amount != 123.789123 { // rounded to 6dp
		t.Errorf("amount = %v", costSonnet.Cost.Amount)
	}
	if costSonnet.Cost.Currency != "USD" || costSonnet.Cost.Source != types.CostNative {
		t.Errorf("cost = %+v", costSonnet.Cost)
	}
	if costSonnet.Model != "" {
		t.Errorf("cost row model = %q, want empty", costSonnet.Model)
	}
	if costSonnet.Dimensions[types.DimDescription] != "Claude Sonnet 4.5 Usage - Input Tokens" || costSonnet.Dimensions[types.DimWorkspaceID] != "wrkspc_01abc" {
		t.Errorf("cost dims = %+v", costSonnet.Dimensions)
	}
}

func TestCollectPagination(t *testing.T) {
	page1 := fixture(t, "usage_page1.json")
	page2 := fixture(t, "usage_page2.json")
	empty := fixture(t, "cost_empty.json")

	var pagesSeen []string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == costReportPath {
			w.Write(empty)
			return
		}
		page := r.URL.Query().Get("page")
		pagesSeen = append(pagesSeen, page)
		if page == "" {
			w.Write(page1)
			return
		}
		if page != "page_cursor_abc123" {
			t.Errorf("page = %q", page)
		}
		w.Write(page2)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(pagesSeen) != 2 || pagesSeen[1] != "page_cursor_abc123" {
		t.Errorf("pages seen = %v, want [\"\" \"page_cursor_abc123\"]", pagesSeen)
	}
	if len(result.Records) != 2 {
		t.Fatalf("records = %d, want 2 (one per page)", len(result.Records))
	}
	if result.Records[0].Model != "claude-sonnet-4-5" || result.Records[1].Model != "claude-haiku-4-5" {
		t.Errorf("records out of order: %+v", result.Records)
	}
}

func TestCollectPartialSuccess(t *testing.T) {
	usage := fixture(t, "usage_happy.json")

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == costReportPath {
			http.Error(w, `{"error":"internal"}`, http.StatusInternalServerError)
			return
		}
		w.Write(usage)
	})

	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed cost report")
	}
	if !strings.Contains(err.Error(), "cost report") {
		t.Errorf("err = %v", err)
	}
	if len(result.Records) != 3 {
		t.Errorf("partial records = %d, want 3 (usage must survive)", len(result.Records))
	}
}

func TestCollectAuthErrorFailsFast(t *testing.T) {
	var attempts int
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, `{"error":{"message":"invalid admin key"}}`, http.StatusUnauthorized)
	})

	_, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error")
	}
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Errorf("err = %v", err)
	}
	// Two endpoints, one attempt each — no retries on 401.
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
}

func TestCollectSkipsForeignBuckets(t *testing.T) {
	wrongDay := fixture(t, "usage_wrong_day.json")
	empty := fixture(t, "cost_empty.json")

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == usageReportPath {
			w.Write(wrongDay)
			return
		}
		w.Write(empty)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("records = %d, want 1 (foreign-day bucket skipped)", len(result.Records))
	}
	if result.Records[0].Tokens[types.TokenInput] != 100 {
		t.Errorf("surviving record wrong: %+v", result.Records[0])
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "2026-07-10") {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestCollectEmptyDay(t *testing.T) {
	usage := fixture(t, "usage_empty.json")
	cost := fixture(t, "cost_empty.json")

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == usageReportPath {
			w.Write(usage)
			return
		}
		w.Write(cost)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 0 || len(result.Warnings) != 0 {
		t.Errorf("empty day produced %d records, %d warnings", len(result.Records), len(result.Warnings))
	}
}

func TestCollectDecimalCostParsing(t *testing.T) {
	empty := fixture(t, "usage_empty.json")
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == usageReportPath {
			w.Write(empty)
			return
		}
		fmt.Fprint(w, `{"data":[{"starting_at":"2026-07-11T00:00:00Z","ending_at":"2026-07-12T00:00:00Z","results":[
			{"currency":"usd","amount":"0.1000005","workspace_id":null,"description":"rounds up","cost_type":"tokens"},
			{"currency":"usd","amount":"0.1000004","workspace_id":null,"description":"rounds down","cost_type":"tokens"}
		]}],"has_more":false,"next_page":null}`)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(result.Records))
	}
	if got := result.Records[0].Cost.Amount; got != 0.100001 {
		t.Errorf("rounds-up amount = %v, want 0.100001", got)
	}
	if got := result.Records[1].Cost.Amount; got != 0.1 {
		t.Errorf("rounds-down amount = %v, want 0.1", got)
	}
}

// TestGolden locks the JSON wire form of the records produced by a
// rich fixture (multiple token classes, dimensions, a server-tool-use
// row, and decimal-string cost amounts). A diff here is a mapping
// change — review it deliberately before running with -update.
func TestGolden(t *testing.T) {
	usage := fixture(t, "usage_happy.json")
	cost := fixture(t, "cost_happy.json")

	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == usageReportPath {
			w.Write(usage)
			return
		}
		w.Write(cost)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}

	got, err := json.MarshalIndent(result.Records, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got = append(got, '\n')

	golden := filepath.Join("testdata", "golden", "records.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("records JSON drifted from golden.\nGot:\n%s\nWant:\n%s", got, want)
	}
}
