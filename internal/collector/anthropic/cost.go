package anthropic

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rxbynerd/stint/internal/httpx"
	"github.com/rxbynerd/stint/internal/types"
)

// costResponse is the wire shape of GET /v1/organizations/cost_report.
type costResponse struct {
	Data     []costBucket `json:"data"`
	HasMore  bool         `json:"has_more"`
	NextPage string       `json:"next_page"`
}

// costBucket is one bucket_width=1d window of cost rows.
type costBucket struct {
	StartingAt string    `json:"starting_at"`
	EndingAt   string    `json:"ending_at"`
	Results    []costRow `json:"results"`
}

// costRow is one grouped cost row. Amount is a decimal string, not a
// float, so it round-trips through JSON without binary-float drift.
// WorkspaceID and Description decode to "" when the API reports them
// null.
type costRow struct {
	Currency    string `json:"currency"`
	Amount      string `json:"amount"`
	WorkspaceID string `json:"workspace_id"`
	Description string `json:"description"`
	CostType    string `json:"cost_type"`
}

// fetchCost walks every page of the cost report for day, mapping each
// row to a cost-grain UsageRecord: no model or tokens, since cost_report
// groups by workspace/description rather than model. Buckets dated
// outside day are skipped with a warning rather than mis-dated.
func fetchCost(ctx context.Context, client *httpx.Client, day types.Day) ([]types.UsageRecord, []string, error) {
	query := url.Values{
		"starting_at": {day.Start().Format(time.RFC3339)},
		"ending_at":   {day.End().Format(time.RFC3339)},
		"group_by[]":  {"workspace_id", "description"},
	}

	var records []types.UsageRecord
	var warnings []string
	for page := ""; ; {
		if page != "" {
			query.Set("page", page)
		}
		var resp costResponse
		if err := client.GetJSON(ctx, costReportPath, query, &resp); err != nil {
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
			for _, row := range bucket.Results {
				rec, warning, err := costRecordFor(day, row)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("cost row: %v; skipped", err))
					continue
				}
				if warning != "" {
					warnings = append(warnings, warning)
				}
				records = append(records, rec)
			}
		}
		if !resp.HasMore || resp.NextPage == "" {
			break
		}
		page = resp.NextPage
	}
	return records, warnings, nil
}

// costRecordFor maps one cost row to a UsageRecord. The description is
// kept as a dimension rather than parsed for a model name — that
// parsing is deliberately out of scope for v1 (see the collector
// brief).
func costRecordFor(day types.Day, row costRow) (rec types.UsageRecord, warning string, err error) {
	amount, err := strconv.ParseFloat(row.Amount, 64)
	if err != nil {
		return types.UsageRecord{}, "", fmt.Errorf("amount %q: %w", row.Amount, err)
	}
	amount = round6(amount)

	if row.Currency != "" && !strings.EqualFold(row.Currency, "usd") {
		warning = fmt.Sprintf("cost row reported currency %q; recorded as USD regardless", row.Currency)
	}

	dims := map[string]string{}
	setNonEmpty(dims, types.DimDescription, row.Description)
	setNonEmpty(dims, types.DimWorkspaceID, row.WorkspaceID)
	if len(dims) == 0 {
		dims = nil
	}

	rec = types.UsageRecord{
		Date:       day,
		Provider:   types.ProviderAnthropic,
		Dimensions: dims,
		Cost: &types.Cost{
			Amount:   amount,
			Currency: "USD",
			Source:   types.CostNative,
		},
	}
	return rec, warning, nil
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
