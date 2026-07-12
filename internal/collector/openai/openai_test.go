package openai

// Wire shapes exercised here follow OpenAI's Admin API reference
// (https://developers.openai.com/api/reference, organization usage and
// costs endpoints), retrieved 2026-07-12. The shapes were cross-checked
// from documentation; the build-tagged smoke test is the live verifier.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

const day = types.Day("2026-07-11") // start 1783728000, end 1783814400 (unix UTC)

func serve(t *testing.T, handler http.HandlerFunc) *Collector {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New("sk-admin-test", WithBaseURL(srv.URL))
}

func emptyUsage() string {
	return `{"object":"page","data":[],"has_more":false,"next_page":""}`
}

func TestCollectHappyPath(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/organization/usage/completions":
			if got := r.URL.Query()["group_by"]; len(got) != 3 {
				t.Errorf("group_by = %v, want 3 values", got)
			}
			if got := r.URL.Query().Get("start_time"); got != "1783728000" {
				t.Errorf("start_time = %s", got)
			}
			fmt.Fprint(w, `{
  "object": "page",
  "data": [{
    "object": "bucket",
    "start_time": 1783728000,
    "end_time": 1783814400,
    "results": [
      {
        "object": "organization.usage.completions.result",
        "input_tokens": 1000,
        "output_tokens": 250,
        "input_cached_tokens": 400,
        "input_audio_tokens": 0,
        "output_audio_tokens": 0,
        "num_model_requests": 7,
        "project_id": "proj_abc",
        "model": "gpt-5.4",
        "api_key_id": "key_xyz",
        "batch": false
      },
      {
        "object": "organization.usage.completions.result",
        "input_tokens": 500,
        "output_tokens": 100,
        "input_cached_tokens": 0,
        "input_audio_tokens": 20,
        "output_audio_tokens": 10,
        "num_model_requests": 2,
        "project_id": "proj_abc",
        "model": "gpt-5.4-mini",
        "api_key_id": "key_xyz",
        "batch": true
      }
    ]
  }],
  "has_more": false,
  "next_page": ""
}`)
		case "/v1/organization/usage/embeddings":
			fmt.Fprint(w, `{
  "object": "page",
  "data": [{
    "object": "bucket",
    "start_time": 1783728000,
    "end_time": 1783814400,
    "results": [{
      "object": "organization.usage.embeddings.result",
      "input_tokens": 9000,
      "num_model_requests": 40,
      "project_id": "proj_abc",
      "model": "text-embedding-3-large",
      "api_key_id": "key_xyz"
    }]
  }],
  "has_more": false,
  "next_page": ""
}`)
		case "/v1/organization/costs":
			fmt.Fprint(w, `{
  "object": "page",
  "data": [{
    "object": "bucket",
    "start_time": 1783728000,
    "end_time": 1783814400,
    "results": [{
      "object": "organization.costs.result",
      "amount": {"value": 12.345678944, "currency": "usd"},
      "line_item": "gpt-5.4, input",
      "project_id": "proj_abc"
    }]
  }],
  "has_more": false,
  "next_page": ""
}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 4 {
		t.Fatalf("records = %d, want 4", len(result.Records))
	}

	// The load-bearing subtraction: input includes cached upstream, but
	// stint's classes are disjoint.
	first := result.Records[0]
	if first.Tokens[types.TokenInput] != 600 || first.Tokens[types.TokenCacheRead] != 400 {
		t.Errorf("input/cache_read = %d/%d, want 600/400", first.Tokens[types.TokenInput], first.Tokens[types.TokenCacheRead])
	}
	if first.Tokens[types.TokenOutput] != 250 || first.Requests != 7 {
		t.Errorf("output/requests = %d/%d", first.Tokens[types.TokenOutput], first.Requests)
	}
	if first.Model != "gpt-5.4" || first.Dimensions[types.DimProjectID] != "proj_abc" || first.Dimensions[types.DimAPIKeyID] != "key_xyz" {
		t.Errorf("identity fields wrong: %+v", first)
	}
	if _, present := first.Dimensions[types.DimServiceTier]; present {
		t.Error("non-batch row carries batch dimension")
	}
	if _, present := first.Tokens[types.TokenInputAudio]; present {
		t.Error("zero audio class not omitted")
	}

	second := result.Records[1]
	if second.Dimensions[types.DimServiceTier] != "batch" {
		t.Errorf("batch row missing service_tier dimension: %+v", second.Dimensions)
	}
	if second.Tokens[types.TokenInput] != 500 || second.Tokens[types.TokenInputAudio] != 20 || second.Tokens[types.TokenOutputAudio] != 10 {
		t.Errorf("audio mapping wrong: %+v", second.Tokens)
	}

	embeddings := result.Records[2]
	if embeddings.Model != "text-embedding-3-large" || embeddings.Tokens[types.TokenInput] != 9000 || embeddings.Requests != 40 {
		t.Errorf("embeddings record wrong: %+v", embeddings)
	}

	cost := result.Records[3]
	if cost.Cost == nil {
		t.Fatal("cost record missing Cost")
	}
	if cost.Cost.Amount != 12.345679 { // rounded to 6dp
		t.Errorf("amount = %v", cost.Cost.Amount)
	}
	if cost.Cost.Currency != "USD" || cost.Cost.Source != types.CostNative {
		t.Errorf("cost = %+v", cost.Cost)
	}
	if cost.Model != "" || cost.Dimensions[types.DimLineItem] != "gpt-5.4, input" {
		t.Errorf("cost grain wrong: %+v", cost)
	}
}

func TestCollectPagination(t *testing.T) {
	pagesSeen := []string{}
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/organization/usage/completions" {
			fmt.Fprint(w, emptyUsage())
			return
		}
		page := r.URL.Query().Get("page")
		pagesSeen = append(pagesSeen, page)
		if page == "" {
			fmt.Fprint(w, `{"object":"page","data":[{"object":"bucket","start_time":1783728000,"end_time":1783814400,"results":[{"input_tokens":10,"num_model_requests":1,"model":"gpt-5.4"}]}],"has_more":true,"next_page":"cursor_2"}`)
			return
		}
		if page != "cursor_2" {
			t.Errorf("page = %q", page)
		}
		fmt.Fprint(w, `{"object":"page","data":[{"object":"bucket","start_time":1783728000,"end_time":1783814400,"results":[{"input_tokens":20,"num_model_requests":1,"model":"gpt-5.4"}]}],"has_more":false,"next_page":""}`)
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(pagesSeen) != 2 || pagesSeen[1] != "cursor_2" {
		t.Errorf("pages = %v", pagesSeen)
	}
	var completionsRecords int
	for _, r := range result.Records {
		if r.Tokens[types.TokenInput] > 0 {
			completionsRecords++
		}
	}
	if completionsRecords != 2 {
		t.Errorf("paginated records = %d, want 2", completionsRecords)
	}
}

func TestCollectPartialSuccess(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/organization/costs" {
			http.Error(w, `{"error": "internal"}`, http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/v1/organization/usage/completions" {
			fmt.Fprint(w, `{"object":"page","data":[{"object":"bucket","start_time":1783728000,"end_time":1783814400,"results":[{"input_tokens":10,"num_model_requests":1,"model":"gpt-5.4"}]}],"has_more":false,"next_page":""}`)
			return
		}
		fmt.Fprint(w, emptyUsage())
	})

	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed costs endpoint")
	}
	if !strings.Contains(err.Error(), "costs") {
		t.Errorf("err = %v", err)
	}
	if len(result.Records) != 1 {
		t.Errorf("partial records = %d, want 1 (usage must survive)", len(result.Records))
	}
}

func TestCollectAuthErrorFailsFast(t *testing.T) {
	attempts := 0
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, `{"error": {"message": "invalid admin key"}}`, http.StatusUnauthorized)
	})

	_, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error")
	}
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Errorf("err = %v", err)
	}
	// Three endpoint families, one attempt each — no retries on 401.
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}

func TestCollectSkipsForeignBuckets(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/organization/usage/completions" {
			// 1783641600 = 2026-07-10, the day before the one requested.
			fmt.Fprint(w, `{"object":"page","data":[{"object":"bucket","start_time":1783641600,"end_time":1783814400,"results":[{"input_tokens":10,"num_model_requests":1,"model":"gpt-5.4"}]}],"has_more":false,"next_page":""}`)
			return
		}
		fmt.Fprint(w, emptyUsage())
	})

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 0 {
		t.Errorf("foreign-day records not skipped: %+v", result.Records)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "2026-07-10") {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestCollectEmptyDay(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, emptyUsage())
	})
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 0 || len(result.Warnings) != 0 {
		t.Errorf("empty day produced %d records, %d warnings", len(result.Records), len(result.Warnings))
	}
}

func TestAvailable(t *testing.T) {
	if ok, _ := New("sk-admin-x").Available(); !ok {
		t.Error("keyed collector unavailable")
	}
	ok, reason := New("").Available()
	if ok {
		t.Error("keyless collector available")
	}
	if !strings.Contains(reason, "STINT_OPENAI_ADMIN_KEY") {
		t.Errorf("reason = %q", reason)
	}
}
