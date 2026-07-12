// Package azure collects Azure OpenAI usage and cost. Azure splits the
// two across systems that share no key: Azure Monitor metrics give
// per-deployment token counts, and Cost Management gives per-resource
// billed spend, so per-model cost is estimated from tokens via the
// pricing table and reconciled against the native per-resource total.
// The Azure SDK is a justified dependency here (the dressage
// precedent); its clients already honour Retry-After internally, so no
// application-level retry is added.
package azure

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/monitor/azquery"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/costmanagement/armcostmanagement/v2"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

// metricsAPI is the narrow slice of azquery.MetricsClient the collector
// uses; tests substitute a hand-written fake.
type metricsAPI interface {
	QueryResource(ctx context.Context, resourceURI string, options *azquery.MetricsClientQueryResourceOptions) (azquery.MetricsClientQueryResourceResponse, error)
}

// costAPI is the narrow slice of armcostmanagement.QueryClient.
type costAPI interface {
	Usage(ctx context.Context, scope string, parameters armcostmanagement.QueryDefinition, options *armcostmanagement.QueryClientUsageOptions) (armcostmanagement.QueryClientUsageResponse, error)
}

// Collector implements the collector seam for Azure OpenAI.
type Collector struct {
	metrics          metricsAPI
	costs            costAPI
	subscriptionID   string
	resourceIDs      []string
	deploymentModels map[string]string
	prices           *pricing.Table
}

// New builds the collector from explicit dependencies (tests).
func New(metrics metricsAPI, costs costAPI, subscriptionID string, resourceIDs []string, deploymentModels map[string]string, prices *pricing.Table) *Collector {
	return &Collector{
		metrics:          metrics,
		costs:            costs,
		subscriptionID:   subscriptionID,
		resourceIDs:      resourceIDs,
		deploymentModels: deploymentModels,
		prices:           prices,
	}
}

// NewFromDefaultCredential builds the production collector on the
// DefaultAzureCredential chain (environment, managed identity, az CLI).
func NewFromDefaultCredential(subscriptionID string, resourceIDs []string, deploymentModels map[string]string, prices *pricing.Table) (*Collector, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, fmt.Errorf("azure credential: %w", err)
	}
	metrics, err := azquery.NewMetricsClient(cred, nil)
	if err != nil {
		return nil, fmt.Errorf("azure metrics client: %w", err)
	}
	costs, err := armcostmanagement.NewQueryClient(cred, nil)
	if err != nil {
		return nil, fmt.Errorf("azure cost client: %w", err)
	}
	return New(metrics, costs, subscriptionID, resourceIDs, deploymentModels, prices), nil
}

// Provider implements collector.Collector.
func (c *Collector) Provider() types.Provider { return types.ProviderAzure }

// Available implements collector.Collector.
func (c *Collector) Available() (bool, string) {
	if c.subscriptionID == "" || len(c.resourceIDs) == 0 {
		return false, "set STINT_AZURE_SUBSCRIPTION_ID and STINT_AZURE_RESOURCE_IDS to enable (and authenticate with az login)"
	}
	return true, ""
}

// Collect implements collector.Collector: per-resource Monitor metrics
// for tokens, one Cost Management query for native spend, and a
// reconciliation of the two. Either side failing still returns the
// other side's records.
func (c *Collector) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	var result collector.Result
	var firstErr error
	var estimatedTotal float64

	if warning := c.prices.Staleness(day.End()); warning != "" {
		result.Warnings = append(result.Warnings, warning)
	}

	for _, resourceID := range c.resourceIDs {
		records, err := c.collectMetrics(ctx, resourceID, day)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("metrics %s: %w", resourceID, err)
			}
			continue
		}
		for _, rec := range records {
			if rec.Cost == nil {
				model := rec.Model
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"no price for model %s (%s)", model, c.prices.Source()))
			} else {
				estimatedTotal += rec.Cost.Amount
			}
			result.Records = append(result.Records, rec)
		}
	}

	costRecords, warnings, nativeTotal, err := c.collectCosts(ctx, day)
	result.Records = append(result.Records, costRecords...)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil {
		if firstErr == nil {
			firstErr = fmt.Errorf("cost management: %w", err)
		}
	} else {
		deltaPct := 0.0
		if nativeTotal != 0 {
			deltaPct = round6((estimatedTotal - nativeTotal) / nativeTotal * 100)
		}
		result.Reconciliation = &types.Reconciliation{
			EstimatedTotal: round6(estimatedTotal),
			NativeTotal:    round6(nativeTotal),
			DeltaPct:       deltaPct,
		}
	}

	return result, firstErr
}

// tokenMetrics maps Azure Monitor metric names onto stint token
// classes, per the Azure OpenAI monitoring reference.
var tokenMetrics = map[string]types.TokenClass{
	"ProcessedPromptTokens": types.TokenInput,
	"GeneratedTokens":       types.TokenOutput,
}

func (c *Collector) collectMetrics(ctx context.Context, resourceID string, day types.Day) ([]types.UsageRecord, error) {
	timespan := azquery.TimeInterval(fmt.Sprintf("%s/%s",
		day.Start().Format("2006-01-02T15:04:05Z"),
		day.End().Format("2006-01-02T15:04:05Z")))
	resp, err := c.metrics.QueryResource(ctx, resourceID, &azquery.MetricsClientQueryResourceOptions{
		MetricNames: to.Ptr("ProcessedPromptTokens,GeneratedTokens"),
		Timespan:    to.Ptr(timespan),
		Interval:    to.Ptr("P1D"),
		Aggregation: []*azquery.AggregationType{to.Ptr(azquery.AggregationTypeTotal)},
		// Splitting by deployment requires filtering on the dimension.
		Filter: to.Ptr("ModelDeploymentName eq '*'"),
	})
	if err != nil {
		return nil, err
	}

	// tokens[deployment][class] accumulated across the day's points.
	tokens := map[string]map[types.TokenClass]int64{}
	for _, metric := range resp.Value {
		if metric == nil || metric.Name == nil || metric.Name.Value == nil {
			continue
		}
		class, wanted := tokenMetrics[*metric.Name.Value]
		if !wanted {
			continue
		}
		for _, series := range metric.TimeSeries {
			if series == nil {
				continue
			}
			deployment := metadataValue(series.MetadataValues, "modeldeploymentname")
			var sum int64
			for _, point := range series.Data {
				if point != nil && point.Total != nil {
					sum += int64(*point.Total)
				}
			}
			if sum == 0 {
				continue
			}
			if tokens[deployment] == nil {
				tokens[deployment] = map[types.TokenClass]int64{}
			}
			tokens[deployment][class] += sum
		}
	}

	var records []types.UsageRecord
	for deployment, classes := range tokens {
		// Deployments are conventionally named after their model, so an
		// unmapped deployment falls back to its own name; the explicit
		// STINT_AZURE_DEPLOYMENT_MODELS mapping wins where names differ.
		model := deployment
		if mapped, ok := c.deploymentModels[deployment]; ok {
			model = mapped
		}

		dims := map[string]string{types.DimResourceID: resourceID}
		if deployment != "" {
			dims[types.DimDeployment] = deployment
		}

		rec := types.UsageRecord{
			Date:       day,
			Provider:   types.ProviderAzure,
			Model:      model,
			Dimensions: dims,
			Tokens:     classes,
		}
		if price, ok := c.prices.Lookup(types.ProviderAzure, model); ok {
			rec.Cost = &types.Cost{
				Amount:     price.Estimate(classes),
				Currency:   "USD",
				Source:     types.CostEstimated,
				PricingRef: price.Ref,
			}
		}
		records = append(records, rec)
	}
	return records, nil
}

func (c *Collector) collectCosts(ctx context.Context, day types.Day) ([]types.UsageRecord, []string, float64, error) {
	scope := "/subscriptions/" + c.subscriptionID
	definition := armcostmanagement.QueryDefinition{
		Type:      to.Ptr(armcostmanagement.ExportTypeActualCost),
		Timeframe: to.Ptr(armcostmanagement.TimeframeTypeCustom),
		TimePeriod: &armcostmanagement.QueryTimePeriod{
			From: to.Ptr(day.Start()),
			To:   to.Ptr(day.End()),
		},
		Dataset: &armcostmanagement.QueryDataset{
			Granularity: to.Ptr(armcostmanagement.GranularityTypeDaily),
			Aggregation: map[string]*armcostmanagement.QueryAggregation{
				"totalCost": {
					Name:     to.Ptr("Cost"),
					Function: to.Ptr(armcostmanagement.FunctionTypeSum),
				},
			},
			Filter: &armcostmanagement.QueryFilter{
				Dimensions: &armcostmanagement.QueryComparisonExpression{
					Name:     to.Ptr("ServiceName"),
					Operator: to.Ptr(armcostmanagement.QueryOperatorTypeIn),
					Values:   []*string{to.Ptr("Cognitive Services")},
				},
			},
			Grouping: []*armcostmanagement.QueryGrouping{
				{Type: to.Ptr(armcostmanagement.QueryColumnTypeDimension), Name: to.Ptr("ResourceId")},
			},
		},
	}

	resp, err := c.costs.Usage(ctx, scope, definition, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	if resp.Properties == nil || len(resp.Properties.Rows) == 0 {
		return nil, []string{
			"cost management returned no rows for ServiceName 'Cognitive Services' — some subscriptions bill Azure OpenAI under a different service name; verify against the portal",
		}, 0, nil
	}

	// Columns are positional and their order is not contractual;
	// resolve indexes by name.
	costIdx, resourceIdx, currencyIdx := -1, -1, -1
	for i, col := range resp.Properties.Columns {
		if col == nil || col.Name == nil {
			continue
		}
		switch strings.ToLower(*col.Name) {
		case "cost", "totalcost":
			costIdx = i
		case "resourceid":
			resourceIdx = i
		case "currency":
			currencyIdx = i
		}
	}
	if costIdx < 0 {
		return nil, nil, 0, fmt.Errorf("cost management response has no Cost column (columns: %v)", columnNames(resp.Properties.Columns))
	}

	var records []types.UsageRecord
	var warnings []string
	var total float64
	foreignCurrency := ""
	for _, row := range resp.Properties.Rows {
		if costIdx >= len(row) {
			continue
		}
		amount, ok := row[costIdx].(float64)
		if !ok {
			continue
		}
		currency := "USD"
		if currencyIdx >= 0 && currencyIdx < len(row) {
			if cur, ok := row[currencyIdx].(string); ok && cur != "" {
				currency = strings.ToUpper(cur)
				if currency != "USD" {
					foreignCurrency = currency
				}
			}
		}
		dims := map[string]string{}
		if resourceIdx >= 0 && resourceIdx < len(row) {
			if id, ok := row[resourceIdx].(string); ok && id != "" {
				dims[types.DimResourceID] = id
			}
		}
		if len(dims) == 0 {
			dims = nil
		}
		records = append(records, types.UsageRecord{
			Date:       day,
			Provider:   types.ProviderAzure,
			Dimensions: dims,
			Cost: &types.Cost{
				Amount:   round6(amount),
				Currency: currency,
				Source:   types.CostNative,
			},
		})
		total += amount
	}
	if foreignCurrency != "" {
		// Some subscriptions bill in local currency (this one bills in
		// GBP); the reconciliation delta then compares USD estimates
		// against a non-USD native total and should be read as
		// indicative only.
		warnings = append(warnings, fmt.Sprintf(
			"native cost is billed in %s; the reconciliation delta compares USD estimates against %s and is indicative only",
			foreignCurrency, foreignCurrency))
	}
	return records, warnings, total, nil
}

func metadataValue(values []*azquery.MetadataValue, name string) string {
	for _, v := range values {
		if v == nil || v.Name == nil || v.Name.Value == nil || v.Value == nil {
			continue
		}
		if strings.EqualFold(*v.Name.Value, name) {
			return *v.Value
		}
	}
	return ""
}

func columnNames(cols []*armcostmanagement.QueryColumn) []string {
	names := make([]string, 0, len(cols))
	for _, c := range cols {
		if c != nil && c.Name != nil {
			names = append(names, *c.Name)
		}
	}
	return names
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
