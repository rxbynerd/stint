package azure

// Metric names follow the Azure OpenAI monitoring reference
// (https://learn.microsoft.com/en-us/azure/foundry/openai/monitor-openai-reference);
// the cost query shape follows the Cost Management Query API
// (https://learn.microsoft.com/en-us/rest/api/cost-management/query/usage).
// Both retrieved 2026-07-12.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/monitor/azquery"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

const day = types.Day("2026-07-11")

const (
	resourceA = "/subscriptions/38668cac-1ce2-4d2b-9b8a-430b2e8388e4/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts/acct-a"
	resourceB = "/subscriptions/38668cac-1ce2-4d2b-9b8a-430b2e8388e4/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts/acct-b"
)

type fakeMetrics struct {
	responses map[string]azquery.MetricsClientQueryResourceResponse
	errs      map[string]error
	calls     []string
}

func (f *fakeMetrics) QueryResource(_ context.Context, resourceURI string, _ *azquery.MetricsClientQueryResourceOptions) (azquery.MetricsClientQueryResourceResponse, error) {
	f.calls = append(f.calls, resourceURI)
	if err := f.errs[resourceURI]; err != nil {
		return azquery.MetricsClientQueryResourceResponse{}, err
	}
	return f.responses[resourceURI], nil
}

type fakeCosts struct {
	response armcostmanagement.QueryClientUsageResponse
	err      error
	calls    int
}

func (f *fakeCosts) Usage(context.Context, string, armcostmanagement.QueryDefinition, *armcostmanagement.QueryClientUsageOptions) (armcostmanagement.QueryClientUsageResponse, error) {
	f.calls++
	if f.err != nil {
		return armcostmanagement.QueryClientUsageResponse{}, f.err
	}
	return f.response, nil
}

// metricsResponse builds a Monitor response with one deployment's
// prompt/generated token series.
func metricsResponse(deployment string, prompt, generated float64) azquery.MetricsClientQueryResourceResponse {
	point := func(total float64) []*azquery.MetricValue {
		ts := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
		return []*azquery.MetricValue{{TimeStamp: &ts, Total: &total}}
	}
	series := func(total float64) []*azquery.TimeSeriesElement {
		return []*azquery.TimeSeriesElement{{
			MetadataValues: []*azquery.MetadataValue{{
				Name:  &azquery.LocalizableString{Value: to.Ptr("ModelDeploymentName")},
				Value: to.Ptr(deployment),
			}},
			Data: point(total),
		}}
	}
	metric := func(name string, total float64) *azquery.Metric {
		return &azquery.Metric{
			Name:       &azquery.LocalizableString{Value: to.Ptr(name)},
			TimeSeries: series(total),
		}
	}
	return azquery.MetricsClientQueryResourceResponse{
		Response: azquery.Response{
			Value: []*azquery.Metric{
				metric("ProcessedPromptTokens", prompt),
				metric("GeneratedTokens", generated),
			},
		},
	}
}

// costsResponse builds a Cost Management response with the given
// column order — tests shuffle it to prove index resolution by name.
func costsResponse(columns []string, rows [][]any) armcostmanagement.QueryClientUsageResponse {
	cols := make([]*armcostmanagement.QueryColumn, len(columns))
	for i, name := range columns {
		cols[i] = &armcostmanagement.QueryColumn{Name: to.Ptr(name), Type: to.Ptr("String")}
	}
	return armcostmanagement.QueryClientUsageResponse{
		QueryResult: armcostmanagement.QueryResult{
			Properties: &armcostmanagement.QueryProperties{
				Columns: cols,
				Rows:    rows,
			},
		},
	}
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
	metrics := &fakeMetrics{
		responses: map[string]azquery.MetricsClientQueryResourceResponse{
			resourceA: metricsResponse("gpt-5.4", 100000, 20000),
			resourceB: metricsResponse("prod-deploy", 50000, 10000),
		},
	}
	costs := &fakeCosts{
		response: costsResponse(
			[]string{"Cost", "UsageDate", "ResourceId", "Currency"},
			[][]any{
				{1.23, float64(20260711), strings.ToLower(resourceA), "USD"},
				{0.45, float64(20260711), strings.ToLower(resourceB), "USD"},
			},
		),
	}

	c := New(metrics, costs, "38668cac-1ce2-4d2b-9b8a-430b2e8388e4",
		[]string{resourceA, resourceB},
		map[string]string{"prod-deploy": "gpt-5.4-mini"}, // resourceB's deployment maps explicitly
		testTable(t))

	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 4 {
		t.Fatalf("records = %d, want 4 (2 usage + 2 cost): %+v", len(result.Records), result.Records)
	}

	// Identity-fallback deployment: named after its model.
	usageA := result.Records[0]
	if usageA.Model != "gpt-5.4" || usageA.Dimensions[types.DimDeployment] != "gpt-5.4" {
		t.Errorf("identity fallback wrong: %+v", usageA)
	}
	if usageA.Tokens[types.TokenInput] != 100000 || usageA.Tokens[types.TokenOutput] != 20000 {
		t.Errorf("tokens wrong: %+v", usageA.Tokens)
	}
	if usageA.Cost == nil || usageA.Cost.Source != types.CostEstimated || !strings.Contains(usageA.Cost.PricingRef, "azure/gpt-5.4") {
		t.Errorf("estimated cost wrong: %+v", usageA.Cost)
	}

	// Explicitly mapped deployment.
	usageB := result.Records[1]
	if usageB.Model != "gpt-5.4-mini" || usageB.Dimensions[types.DimDeployment] != "prod-deploy" {
		t.Errorf("mapped deployment wrong: %+v", usageB)
	}

	// Native cost rows.
	var native int
	for _, rec := range result.Records[2:] {
		if rec.Cost == nil || rec.Cost.Source != types.CostNative || rec.Model != "" {
			t.Errorf("cost grain wrong: %+v", rec)
			continue
		}
		native++
	}
	if native != 2 {
		t.Errorf("native cost rows = %d", native)
	}

	// Reconciliation present with the native sum.
	if result.Reconciliation == nil {
		t.Fatal("reconciliation missing")
	}
	if result.Reconciliation.NativeTotal != 1.68 {
		t.Errorf("native total = %v", result.Reconciliation.NativeTotal)
	}
	if result.Reconciliation.EstimatedTotal <= 0 {
		t.Errorf("estimated total = %v", result.Reconciliation.EstimatedTotal)
	}
}

func TestCollectUnpricedModel(t *testing.T) {
	metrics := &fakeMetrics{
		responses: map[string]azquery.MetricsClientQueryResourceResponse{
			resourceA: metricsResponse("mystery-deploy", 1000, 100),
		},
	}
	costs := &fakeCosts{response: costsResponse([]string{"Cost"}, [][]any{{0.10}})}

	c := New(metrics, costs, "sub", []string{resourceA}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}

	var usage *types.UsageRecord
	for i := range result.Records {
		if result.Records[i].Tokens != nil {
			usage = &result.Records[i]
		}
	}
	if usage == nil {
		t.Fatal("usage record missing")
	}
	if usage.Cost != nil {
		t.Errorf("unpriced model got a cost: %+v", usage.Cost)
	}
	var warned bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "no price for model mystery-deploy") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestCollectColumnOrderIndependence(t *testing.T) {
	metrics := &fakeMetrics{responses: map[string]azquery.MetricsClientQueryResourceResponse{
		resourceA: {},
	}}
	// Shuffled column order relative to the happy path.
	costs := &fakeCosts{
		response: costsResponse(
			[]string{"Currency", "ResourceId", "Cost"},
			[][]any{{"gbp", strings.ToLower(resourceA), 2.5}},
		),
	}

	c := New(metrics, costs, "sub", []string{resourceA}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 1 {
		t.Fatalf("records = %d", len(result.Records))
	}
	rec := result.Records[0]
	if rec.Cost.Amount != 2.5 || rec.Cost.Currency != "GBP" {
		t.Errorf("column resolution failed: %+v", rec.Cost)
	}
	if rec.Dimensions[types.DimResourceID] != strings.ToLower(resourceA) {
		t.Errorf("resource id lost: %+v", rec.Dimensions)
	}
	// Non-USD billing (this subscription bills in GBP) must flag the
	// cross-currency reconciliation.
	var warned bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "billed in GBP") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("missing cross-currency warning: %v", result.Warnings)
	}
}

func TestCollectZeroCostRowsWarns(t *testing.T) {
	metrics := &fakeMetrics{responses: map[string]azquery.MetricsClientQueryResourceResponse{resourceA: {}}}
	costs := &fakeCosts{response: costsResponse([]string{"Cost"}, nil)}

	c := New(metrics, costs, "sub", []string{resourceA}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	var warned bool
	for _, w := range result.Warnings {
		if strings.Contains(w, "different service name") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("warnings = %v", result.Warnings)
	}
}

func TestCollectMetricsFailurePartial(t *testing.T) {
	metrics := &fakeMetrics{
		responses: map[string]azquery.MetricsClientQueryResourceResponse{
			resourceB: metricsResponse("gpt-5.4", 500, 50),
		},
		errs: map[string]error{resourceA: errors.New("403 forbidden")},
	}
	costs := &fakeCosts{response: costsResponse([]string{"Cost"}, [][]any{{0.5}})}

	c := New(metrics, costs, "sub", []string{resourceA, resourceB}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed resource")
	}
	// resourceB's usage and the cost record both survive.
	if len(result.Records) != 2 {
		t.Errorf("records = %d, want 2: %+v", len(result.Records), result.Records)
	}
	if len(metrics.calls) != 2 {
		t.Errorf("one resource failing must not skip the other: calls = %v", metrics.calls)
	}
}

func TestCollectCostFailurePartial(t *testing.T) {
	metrics := &fakeMetrics{
		responses: map[string]azquery.MetricsClientQueryResourceResponse{
			resourceA: metricsResponse("gpt-5.4", 500, 50),
		},
	}
	costs := &fakeCosts{err: errors.New("429 too many requests")}

	c := New(metrics, costs, "sub", []string{resourceA}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err == nil {
		t.Fatal("want error from failed cost query")
	}
	if len(result.Records) != 1 {
		t.Errorf("usage records must survive cost failure: %+v", result.Records)
	}
	if result.Reconciliation != nil {
		t.Error("reconciliation must be absent when native cost is unknown")
	}
}

func TestCollectMissingDeploymentMetadata(t *testing.T) {
	// A series with no metadata values: deployment is unknown, the
	// record still carries the tokens under the resource dimension.
	total := 700.0
	ts := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
	resp := azquery.MetricsClientQueryResourceResponse{
		Response: azquery.Response{Value: []*azquery.Metric{{
			Name: &azquery.LocalizableString{Value: to.Ptr("ProcessedPromptTokens")},
			TimeSeries: []*azquery.TimeSeriesElement{{
				Data: []*azquery.MetricValue{{TimeStamp: &ts, Total: &total}},
			}},
		}}},
	}
	metrics := &fakeMetrics{responses: map[string]azquery.MetricsClientQueryResourceResponse{resourceA: resp}}
	costs := &fakeCosts{response: costsResponse([]string{"Cost"}, [][]any{{0.1}})}

	c := New(metrics, costs, "sub", []string{resourceA}, nil, testTable(t))
	result, err := c.Collect(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	var usage *types.UsageRecord
	for i := range result.Records {
		if result.Records[i].Tokens != nil {
			usage = &result.Records[i]
		}
	}
	if usage == nil {
		t.Fatal("tokens lost when deployment metadata missing")
	}
	if _, present := usage.Dimensions[types.DimDeployment]; present {
		t.Errorf("empty deployment dimension should be omitted: %+v", usage.Dimensions)
	}
	if usage.Tokens[types.TokenInput] != 700 {
		t.Errorf("tokens = %+v", usage.Tokens)
	}
}

func TestAvailable(t *testing.T) {
	c := New(nil, nil, "", nil, nil, nil)
	ok, reason := c.Available()
	if ok {
		t.Error("unconfigured collector reports available")
	}
	for _, want := range []string{"STINT_AZURE_SUBSCRIPTION_ID", "STINT_AZURE_RESOURCE_IDS", "az login"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q missing %q", reason, want)
		}
	}
	if ok, _ := New(nil, nil, "sub", []string{resourceA}, nil, nil).Available(); !ok {
		t.Error("configured collector reports unavailable")
	}
}
