package anthropic

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"time"

	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

// usageResponse is the wire shape of GET /v1/organizations/usage_report/messages.
type usageResponse struct {
	Data     []usageBucket `json:"data"`
	HasMore  bool          `json:"has_more"`
	NextPage string        `json:"next_page"`
}

// usageBucket is one bucket_width=1d window of results.
type usageBucket struct {
	StartingAt string        `json:"starting_at"`
	EndingAt   string        `json:"ending_at"`
	Results    []usageResult `json:"results"`
}

// usageResult is one grouped row within a bucket. WorkspaceID and
// APIKeyID decode to "" when the API reports them null — a requested
// group_by dimension that does not apply to a given row (for example
// console usage with no API key).
type usageResult struct {
	Model                string        `json:"model"`
	WorkspaceID          string        `json:"workspace_id"`
	APIKeyID             string        `json:"api_key_id"`
	UncachedInputTokens  int64         `json:"uncached_input_tokens"`
	CacheCreation        cacheCreation `json:"cache_creation"`
	CacheReadInputTokens int64         `json:"cache_read_input_tokens"`
	OutputTokens         int64         `json:"output_tokens"`
	ServerToolUse        serverToolUse `json:"server_tool_use"`
}

type cacheCreation struct {
	Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
	Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
}

type serverToolUse struct {
	WebSearchRequests int64 `json:"web_search_requests"`
}

// fetchUsage walks every page of the usage report for day, mapping
// each result row to one or two UsageRecords (a token-class row, and a
// separate requests-only row when server tools were used). Buckets
// dated outside day are skipped with a warning rather than mis-dated.
func fetchUsage(ctx context.Context, client *httpx.Client, day types.Day) ([]types.UsageRecord, []string, error) {
	query := url.Values{
		"starting_at":  {day.Start().Format(time.RFC3339)},
		"ending_at":    {day.End().Format(time.RFC3339)},
		"bucket_width": {"1d"},
		"group_by[]":   {"model", "workspace_id", "api_key_id"},
	}

	var records []types.UsageRecord
	var warnings []string
	for page := ""; ; {
		if page != "" {
			query.Set("page", page)
		}
		var resp usageResponse
		if err := client.GetJSON(ctx, usageReportPath, query, &resp); err != nil {
			return records, warnings, err
		}
		for _, bucket := range resp.Data {
			bucketDay, err := bucketDate(bucket.StartingAt)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("bucket starting_at %q: %v; skipped", bucket.StartingAt, err))
				continue
			}
			if bucketDay != day {
				warnings = append(warnings, fmt.Sprintf("bucket dated %s does not match requested day %s; skipped", bucketDay, day))
				continue
			}
			for _, res := range bucket.Results {
				records = append(records, usageRecordsFor(day, res)...)
			}
		}
		if !resp.HasMore || resp.NextPage == "" {
			break
		}
		page = resp.NextPage
	}
	return records, warnings, nil
}

// usageRecordsFor maps one result row to its UsageRecord and, when the
// row reports server tool use, a second requests-only record — the
// signal is preserved without inventing a token class for it.
func usageRecordsFor(day types.Day, res usageResult) []types.UsageRecord {
	dims := map[string]string{}
	setNonEmpty(dims, types.DimWorkspaceID, res.WorkspaceID)
	setNonEmpty(dims, types.DimAPIKeyID, res.APIKeyID)
	if len(dims) == 0 {
		dims = nil
	}

	tokens := map[types.TokenClass]int64{}
	setNonZero(tokens, types.TokenInput, res.UncachedInputTokens)
	setNonZero(tokens, types.TokenOutput, res.OutputTokens)
	setNonZero(tokens, types.TokenCacheRead, res.CacheReadInputTokens)
	setNonZero(tokens, types.TokenCacheWrite5m, res.CacheCreation.Ephemeral5mInputTokens)
	setNonZero(tokens, types.TokenCacheWrite1h, res.CacheCreation.Ephemeral1hInputTokens)
	if len(tokens) == 0 {
		tokens = nil
	}

	records := []types.UsageRecord{{
		Date:       day,
		Provider:   types.ProviderAnthropic,
		Model:      res.Model,
		Dimensions: dims,
		Tokens:     tokens,
	}}

	if res.ServerToolUse.WebSearchRequests > 0 {
		toolDims := map[string]string{types.DimDescription: "server_tool_use.web_search_requests"}
		maps.Copy(toolDims, dims)
		records = append(records, types.UsageRecord{
			Date:       day,
			Provider:   types.ProviderAnthropic,
			Model:      res.Model,
			Dimensions: toolDims,
			Requests:   res.ServerToolUse.WebSearchRequests,
		})
	}
	return records
}

// setNonZero records class in tokens only when count is positive,
// keeping records free of zero-valued classes the row did not report.
func setNonZero(tokens map[types.TokenClass]int64, class types.TokenClass, count int64) {
	if count > 0 {
		tokens[class] = count
	}
}

// setNonEmpty records key in dims only when v is non-empty, omitting
// group-by dimensions the API reported null.
func setNonEmpty(dims map[string]string, key, v string) {
	if v != "" {
		dims[key] = v
	}
}

// bucketDate parses a bucket's starting_at into stint's Day form.
func bucketDate(s string) (types.Day, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", err
	}
	return types.DayOf(t), nil
}
