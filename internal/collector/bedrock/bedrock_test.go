package bedrock

// Metric names follow the Bedrock monitoring documentation
// (https://docs.aws.amazon.com/bedrock/latest/userguide/monitoring.html);
// the cost query follows the GetCostAndUsage API reference
// (https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetCostAndUsage.html).
// Both retrieved 2026-07-12.

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

const day = types.Day("2026-07-11")

const (
	sonnetGeo = "eu.anthropic.claude-sonnet-4-5-20250929-v1:0"
	mystery   = "example.unpriced-model-v9:0"
)

// fakeCloudWatch serves canned metric series: series maps ModelId to
// metric-name→daily-sum.
type fakeCloudWatch struct {
	series map[string]map[string]float64
	err    error
	// listPages > 1 exercises ListMetrics pagination.
	listPages int

	gotQueries []cwtypes.MetricDataQuery
}

func (f *fakeCloudWatch) ListMetrics(_ context.Context, in *cloudwatch.ListMetricsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.ListMetricsOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	if aws.ToString(in.Namespace) != "AWS/Bedrock" {
		return nil, errors.New("wrong namespace")
	}

	var metrics []cwtypes.Metric
	for model, byMetric := range f.series {
		for name := range byMetric {
			metrics = append(metrics, cwtypes.Metric{
				Namespace:  aws.String("AWS/Bedrock"),
				MetricName: aws.String(name),
				Dimensions: []cwtypes.Dimension{{Name: aws.String("ModelId"), Value: aws.String(model)}},
			})
		}
	}
	// f.series is a map, so the loop above yields metrics in a random
	// order that varies between paginated calls. Sort into a stable
	// order so the page boundaries below are consistent across the two
	// ListMetrics calls a paginated fetch makes — otherwise the union of
	// the pages could drop or duplicate a series.
	sort.Slice(metrics, func(i, j int) bool {
		mi, mj := aws.ToString(metrics[i].Dimensions[0].Value), aws.ToString(metrics[j].Dimensions[0].Value)
		if mi != mj {
			return mi < mj
		}
		return aws.ToString(metrics[i].MetricName) < aws.ToString(metrics[j].MetricName)
	})

	pages := f.listPages
	if pages < 1 {
		pages = 1
	}
	// Split the metric list across pages to prove NextToken handling.
	per := (len(metrics) + pages - 1) / pages
	page := 0
	if in.NextToken != nil {
		page = int((*in.NextToken)[0] - '0')
	}
	start := page * per
	end := min(start+per, len(metrics))
	out := &cloudwatch.ListMetricsOutput{Metrics: metrics[start:end]}
	if end < len(metrics) {
		token := string(rune('0' + page + 1))
		out.NextToken = &token
	}
	return out, nil
}

func (f *fakeCloudWatch) GetMetricData(_ context.Context, in *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.gotQueries = in.MetricDataQueries
	out := &cloudwatch.GetMetricDataOutput{}
	for _, q := range in.MetricDataQueries {
		model := ""
		for _, d := range q.MetricStat.Metric.Dimensions {
			if aws.ToString(d.Name) == "ModelId" {
				model = aws.ToString(d.Value)
			}
		}
		value := f.series[model][aws.ToString(q.MetricStat.Metric.MetricName)]
		out.MetricDataResults = append(out.MetricDataResults, cwtypes.MetricDataResult{
			Id:     q.Id,
			Values: []float64{value},
		})
	}
	return out, nil
}

type fakeCostExplorer struct {
	amount        string
	err           error
	paginate      bool
	calls         int
	gotFilterKey  cetypes.Dimension
	gotFilterVals []string
}

func (f *fakeCostExplorer) GetCostAndUsage(_ context.Context, in *costexplorer.GetCostAndUsageInput, _ ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if in.Filter != nil && in.Filter.Dimensions != nil {
		f.gotFilterKey = in.Filter.Dimensions.Key
		f.gotFilterVals = in.Filter.Dimensions.Values
	}
	out := &costexplorer.GetCostAndUsageOutput{
		ResultsByTime: []cetypes.ResultByTime{{
			Total: map[string]cetypes.MetricValue{
				"UnblendedCost": {Amount: aws.String(f.amount), Unit: aws.String("USD")},
			},
		}},
	}
	if f.paginate {
		out.NextPageToken = aws.String("page-2")
	}
	return out, nil
}

func testTable(t *testing.T) *pricing.Table {
	t.Helper()
	table, err := pricing.Load("")
	if err != nil {
		t.Fatal(err)
	}
	return table
}

func TestCollectHappyPath(t *testing.T) {
	cwWest := &fakeCloudWatch{series: map[string]map[string]float64{
		sonnetGeo: {
			"InputTokenCount":           100000,
			"OutputTokenCount":          20000,
			"CacheReadInputTokenCount":  50000,
			"CacheWriteInputTokenCount": 10000,
			"Invocations":               42,
		},
	}}
	cwEast := &fakeCloudWatch{series: map[string]map[string]float64{
		sonnetGeo: {
			"InputTokenCount":  500,
			"OutputTokenCount": 100,
			"Invocations":      2,
		},
	}}
	ce := &fakeCostExplorer{amount: "1.98"}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cwWest, "us-east-1": cwEast}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}

	// Two usage records (one per region, deterministic order) + one
	// provider-level native cost record.
	if len(result.Records) != 3 {
		t.Fatalf("records = %d, want 3: %+v", len(result.Records), result.Records)
	}

	west := result.Records[0]
	if west.Dimensions[types.DimRegion] != "eu-west-2" || west.Model != sonnetGeo {
		t.Errorf("identity wrong: %+v", west)
	}
	if west.Tokens[types.TokenInput] != 100000 || west.Tokens[types.TokenCacheRead] != 50000 ||
		west.Tokens[types.TokenCacheWrite5m] != 10000 || west.Tokens[types.TokenOutput] != 20000 {
		t.Errorf("tokens wrong: %+v", west.Tokens)
	}
	if west.Requests != 42 {
		t.Errorf("requests = %d", west.Requests)
	}
	if west.Cost == nil || west.Cost.Source != types.CostEstimated || !strings.Contains(west.Cost.PricingRef, "anthropic.claude-sonnet-4-5") {
		t.Errorf("estimated cost wrong: %+v", west.Cost)
	}

	east := result.Records[1]
	if east.Dimensions[types.DimRegion] != "us-east-1" {
		t.Errorf("region order not deterministic: %+v", east)
	}

	native := result.Records[2]
	if native.Model != "" || native.Tokens != nil || native.Cost == nil ||
		native.Cost.Source != types.CostNative || native.Cost.Amount != 1.98 {
		t.Errorf("native cost record wrong: %+v", native)
	}

	if ce.gotFilterKey != cetypes.DimensionService || len(ce.gotFilterVals) != 1 || ce.gotFilterVals[0] != "Amazon Bedrock" {
		t.Errorf("cost explorer filter wrong: %v %v", ce.gotFilterKey, ce.gotFilterVals)
	}

	if result.Reconciliation == nil {
		t.Fatal("reconciliation missing")
	}
	if result.Reconciliation.NativeTotal != 1.98 || result.Reconciliation.EstimatedTotal <= 0 {
		t.Errorf("reconciliation = %+v", result.Reconciliation)
	}
}

func TestCollectUnpricedModel(t *testing.T) {
	cw := &fakeCloudWatch{series: map[string]map[string]float64{
		mystery: {"InputTokenCount": 100, "OutputTokenCount": 10, "Invocations": 1},
	}}
	ce := &fakeCostExplorer{amount: "0.05"}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cw}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}

	usage := result.Records[0]
	if usage.Cost != nil {
		t.Errorf("unpriced model got a cost: %+v", usage.Cost)
	}
	var warned bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "no price for model "+mystery) {
			warned = true
		}
	}
	if !warned {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

// TestCostExplorerCalledExactlyOnce is the money-safety regression
// test: a pagination token must produce a warning, never a second
// billable call.
func TestCostExplorerCalledExactlyOnce(t *testing.T) {
	cw := &fakeCloudWatch{series: map[string]map[string]float64{}}
	ce := &fakeCostExplorer{amount: "0.10", paginate: true}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cw}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if ce.calls != 1 {
		t.Fatalf("cost explorer calls = %d, want exactly 1", ce.calls)
	}
	var warned bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "not following") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("pagination token did not warn: %v", result.Warnings)
	}
}

func TestCostExplorerFailurePartial(t *testing.T) {
	cw := &fakeCloudWatch{series: map[string]map[string]float64{
		sonnetGeo: {"InputTokenCount": 100, "OutputTokenCount": 10},
	}}
	ce := &fakeCostExplorer{err: errors.New("ExpiredTokenException: SSO session expired")}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cw}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed cost explorer")
	}
	if len(result.Records) != 1 {
		t.Errorf("token records must survive: %+v", result.Records)
	}
	if result.Reconciliation != nil {
		t.Error("reconciliation must be absent when native cost is unknown")
	}
}

func TestRegionFailurePartial(t *testing.T) {
	good := &fakeCloudWatch{series: map[string]map[string]float64{
		sonnetGeo: {"InputTokenCount": 100, "OutputTokenCount": 10},
	}}
	bad := &fakeCloudWatch{err: errors.New("AccessDenied")}
	ce := &fakeCostExplorer{amount: "0.10"}

	c := New(map[string]cloudWatchAPI{"eu-west-2": good, "us-east-1": bad}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed region")
	}
	// Good region's usage + native cost record both present.
	if len(result.Records) != 2 {
		t.Errorf("records = %d, want 2: %+v", len(result.Records), result.Records)
	}
}

func TestListMetricsPagination(t *testing.T) {
	cw := &fakeCloudWatch{
		listPages: 2,
		series: map[string]map[string]float64{
			sonnetGeo: {"InputTokenCount": 100, "OutputTokenCount": 10, "Invocations": 1},
			mystery:   {"InputTokenCount": 5},
		},
	}
	ce := &fakeCostExplorer{amount: "0"}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cw}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	var models []string
	for _, r := range result.Records {
		if r.Model != "" {
			models = append(models, r.Model)
		}
	}
	if len(models) != 2 {
		t.Errorf("paginated ListMetrics lost series: %v", models)
	}
}

func TestEmptyDayStillQueriesCost(t *testing.T) {
	cw := &fakeCloudWatch{series: map[string]map[string]float64{}}
	ce := &fakeCostExplorer{amount: "0"}

	c := New(map[string]cloudWatchAPI{"eu-west-2": cw}, ce, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if ce.calls != 1 {
		t.Errorf("cost explorer not consulted on an empty day")
	}
	// Zero-usage day: one native cost record (zero) and a zeroed
	// reconciliation.
	if result.Reconciliation == nil || result.Reconciliation.DeltaPct != 0 {
		t.Errorf("reconciliation = %+v", result.Reconciliation)
	}
}

func TestAvailable(t *testing.T) {
	c := New(nil, nil, nil)
	ok, reason := c.Available()
	if ok {
		t.Error("regionless collector reports available")
	}
	if !strings.Contains(reason, "STINT_BEDROCK_REGIONS") || !strings.Contains(reason, "aws sso login") {
		t.Errorf("reason = %q", reason)
	}
}
