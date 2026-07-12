// Package bedrock collects AWS Bedrock usage and cost. Bedrock has no
// per-model cost API: CloudWatch's AWS/Bedrock namespace gives free,
// near-real-time per-model token counts, which are priced through the
// vendored table, and Cost Explorer gives the day's total Bedrock spend
// as the native reconciliation figure. The AWS SDK is a justified
// dependency here (the dressage/stirrup precedent).
//
// Money safety: unlike every other API stint calls, Cost Explorer
// bills $0.01 per request. Collect makes exactly one GetCostAndUsage
// call, never follows its pagination, and the production client is
// built with retries disabled.
package bedrock

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/costexplorer"
	cetypes "github.com/aws/aws-sdk-go-v2/service/costexplorer/types"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

// cloudWatchAPI is the narrow slice of the CloudWatch client the
// collector uses; tests substitute hand-written fakes.
type cloudWatchAPI interface {
	ListMetrics(ctx context.Context, in *cloudwatch.ListMetricsInput, opts ...func(*cloudwatch.Options)) (*cloudwatch.ListMetricsOutput, error)
	GetMetricData(ctx context.Context, in *cloudwatch.GetMetricDataInput, opts ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

// costExplorerAPI is the narrow slice of the Cost Explorer client.
type costExplorerAPI interface {
	GetCostAndUsage(ctx context.Context, in *costexplorer.GetCostAndUsageInput, opts ...func(*costexplorer.Options)) (*costexplorer.GetCostAndUsageOutput, error)
}

// Collector implements the collector seam for Bedrock.
type Collector struct {
	cw     map[string]cloudWatchAPI // keyed by region
	ce     costExplorerAPI
	prices *pricing.Table
}

// New builds the collector from explicit dependencies (tests).
func New(cw map[string]cloudWatchAPI, ce costExplorerAPI, prices *pricing.Table) *Collector {
	return &Collector{cw: cw, ce: ce, prices: prices}
}

// NewFromConfig builds the production collector on the ambient AWS
// credential chain (env, profile, SSO). One CloudWatch client per
// region; one Cost Explorer client pinned to us-east-1 (the global
// endpoint) with retries disabled — a retried billable call is money
// spent twice for the same answer.
func NewFromConfig(ctx context.Context, regions []string, prices *pricing.Table) (*Collector, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("aws config: %w", err)
	}
	cw := make(map[string]cloudWatchAPI, len(regions))
	for _, region := range regions {
		cw[region] = cloudwatch.NewFromConfig(cfg, func(o *cloudwatch.Options) {
			o.Region = region
		})
	}
	ce := costexplorer.NewFromConfig(cfg, func(o *costexplorer.Options) {
		o.Region = "us-east-1"
		o.RetryMaxAttempts = 1
	})
	return New(cw, ce, prices), nil
}

// Provider implements collector.Collector.
func (c *Collector) Provider() types.Provider { return types.ProviderBedrock }

// Available implements collector.Collector.
func (c *Collector) Available() (bool, string) {
	if len(c.cw) == 0 {
		return false, "set STINT_BEDROCK_REGIONS to enable (and authenticate with aws sso login)"
	}
	return true, ""
}

// tokenMetrics maps CloudWatch metric names onto stint token classes.
// The cache pair only exists on accounts using prompt caching; Bedrock
// does not expose the cache TTL split, so writes are recorded under the
// 5-minute class by assumption.
var tokenMetrics = map[string]types.TokenClass{
	"InputTokenCount":           types.TokenInput,
	"OutputTokenCount":          types.TokenOutput,
	"CacheReadInputTokenCount":  types.TokenCacheRead,
	"CacheWriteInputTokenCount": types.TokenCacheWrite5m,
}

const invocationsMetric = "Invocations"

// Collect implements collector.Collector: per-region CloudWatch token
// sums, priced via the table, plus one Cost Explorer call for the
// native total and reconciliation. Either side failing still returns
// the other side's records.
func (c *Collector) Collect(ctx context.Context, day types.Day) (collector.Result, error) {
	var result collector.Result
	var firstErr error
	var estimatedTotal float64

	if warning := c.prices.Staleness(day.End()); warning != "" {
		result.Warnings = append(result.Warnings, warning)
	}

	// Deterministic region order keeps day files diffable.
	regions := make([]string, 0, len(c.cw))
	for region := range c.cw {
		regions = append(regions, region)
	}
	sort.Strings(regions)

	for _, region := range regions {
		records, err := c.collectRegion(ctx, region, day)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("cloudwatch %s: %w", region, err)
			}
			continue
		}
		for _, rec := range records {
			if rec.Cost == nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf(
					"no price for model %s (%s)", rec.Model, c.prices.Source()))
			} else {
				estimatedTotal += rec.Cost.Amount
			}
			result.Records = append(result.Records, rec)
		}
	}

	costRecord, warnings, nativeTotal, err := c.collectCost(ctx, day)
	result.Warnings = append(result.Warnings, warnings...)
	if err != nil {
		if firstErr == nil {
			firstErr = fmt.Errorf("cost explorer: %w", err)
		}
	} else {
		if costRecord != nil {
			result.Records = append(result.Records, *costRecord)
		}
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

// metricSeries identifies one (metric, model) pair queried from a
// region.
type metricSeries struct {
	metric string
	model  string
}

func (c *Collector) collectRegion(ctx context.Context, region string, day types.Day) ([]types.UsageRecord, error) {
	client := c.cw[region]

	// Enumerate which (metric, ModelId) series exist. ListMetrics is
	// paginated and free.
	series := map[metricSeries]cwtypes.Metric{}
	var nextToken *string
	for {
		out, err := client.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
			Namespace: aws.String("AWS/Bedrock"),
			NextToken: nextToken,
		})
		if err != nil {
			return nil, fmt.Errorf("list metrics: %w", err)
		}
		for _, metric := range out.Metrics {
			name := aws.ToString(metric.MetricName)
			if _, wanted := tokenMetrics[name]; !wanted && name != invocationsMetric {
				continue
			}
			model := dimensionValue(metric.Dimensions, "ModelId")
			if model == "" {
				continue
			}
			series[metricSeries{metric: name, model: model}] = metric
		}
		if out.NextToken == nil {
			break
		}
		nextToken = out.NextToken
	}
	if len(series) == 0 {
		return nil, nil // no Bedrock usage in this region's metric retention window
	}

	// One batched GetMetricData for every series. Query ids must match
	// ^[a-z][a-zA-Z0-9_]*$, so sequential ids map back to their series.
	keys := make([]metricSeries, 0, len(series))
	for key := range series {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].model != keys[j].model {
			return keys[i].model < keys[j].model
		}
		return keys[i].metric < keys[j].metric
	})

	queries := make([]cwtypes.MetricDataQuery, len(keys))
	idToSeries := make(map[string]metricSeries, len(keys))
	for i, key := range keys {
		id := fmt.Sprintf("q%d", i)
		idToSeries[id] = key
		metric := series[key]
		queries[i] = cwtypes.MetricDataQuery{
			Id: aws.String(id),
			MetricStat: &cwtypes.MetricStat{
				Metric: &metric,
				Period: aws.Int32(86400),
				Stat:   aws.String("Sum"),
			},
		}
	}

	// sums[model][metric] accumulated across data points and pages.
	sums := map[string]map[string]int64{}
	nextToken = nil
	for {
		out, err := client.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			StartTime:         aws.Time(day.Start()),
			EndTime:           aws.Time(day.End()),
			MetricDataQueries: queries,
			NextToken:         nextToken,
		})
		if err != nil {
			return nil, fmt.Errorf("get metric data: %w", err)
		}
		for _, resultData := range out.MetricDataResults {
			key, ok := idToSeries[aws.ToString(resultData.Id)]
			if !ok {
				continue
			}
			var sum int64
			for _, v := range resultData.Values {
				sum += int64(v)
			}
			if sum == 0 {
				continue
			}
			if sums[key.model] == nil {
				sums[key.model] = map[string]int64{}
			}
			sums[key.model][key.metric] += sum
		}
		if out.NextToken == nil {
			break
		}
		nextToken = out.NextToken
	}

	models := make([]string, 0, len(sums))
	for model := range sums {
		models = append(models, model)
	}
	sort.Strings(models)

	var records []types.UsageRecord
	for _, model := range models {
		metrics := sums[model]
		tokens := map[types.TokenClass]int64{}
		for name, class := range tokenMetrics {
			if v := metrics[name]; v > 0 {
				tokens[class] = v
			}
		}
		if len(tokens) == 0 && metrics[invocationsMetric] == 0 {
			continue
		}
		rec := types.UsageRecord{
			Date:       day,
			Provider:   types.ProviderBedrock,
			Model:      model,
			Dimensions: map[string]string{types.DimRegion: region},
			Tokens:     tokens,
			Requests:   metrics[invocationsMetric],
		}
		if len(tokens) == 0 {
			rec.Tokens = nil
		}
		if price, ok := c.prices.Lookup(types.ProviderBedrock, model); ok {
			rec.Cost = &types.Cost{
				Amount:     price.Estimate(tokens),
				Currency:   "USD",
				Source:     types.CostEstimated,
				PricingRef: price.Ref,
			}
		}
		records = append(records, rec)
	}
	return records, nil
}

// collectCost makes the single billable Cost Explorer call. Its
// pagination is deliberately not followed: a one-day, one-metric,
// ungrouped query returns one result, and a second page would cost
// another $0.01 for nothing.
func (c *Collector) collectCost(ctx context.Context, day types.Day) (*types.UsageRecord, []string, float64, error) {
	out, err := c.ce.GetCostAndUsage(ctx, &costexplorer.GetCostAndUsageInput{
		TimePeriod: &cetypes.DateInterval{
			Start: aws.String(string(day)),
			End:   aws.String(string(day.Next())),
		},
		Granularity: cetypes.GranularityDaily,
		Metrics:     []string{"UnblendedCost"},
		Filter: &cetypes.Expression{
			Dimensions: &cetypes.DimensionValues{
				Key:    cetypes.DimensionService,
				Values: []string{"Amazon Bedrock"},
			},
		},
	})
	if err != nil {
		return nil, nil, 0, err
	}

	var warnings []string
	if out.NextPageToken != nil {
		warnings = append(warnings, "cost explorer returned a pagination token for a single-day query; not following it (each request costs $0.01)")
	}
	if len(out.ResultsByTime) == 0 {
		return nil, warnings, 0, nil
	}
	metric, ok := out.ResultsByTime[0].Total["UnblendedCost"]
	if !ok || metric.Amount == nil {
		return nil, warnings, 0, nil
	}
	amount, err := strconv.ParseFloat(aws.ToString(metric.Amount), 64)
	if err != nil {
		return nil, warnings, 0, fmt.Errorf("parse UnblendedCost %q: %w", aws.ToString(metric.Amount), err)
	}

	record := &types.UsageRecord{
		Date:     day,
		Provider: types.ProviderBedrock,
		Cost: &types.Cost{
			Amount:   round6(amount),
			Currency: "USD",
			Source:   types.CostNative,
		},
	}
	return record, warnings, amount, nil
}

func dimensionValue(dims []cwtypes.Dimension, name string) string {
	for _, d := range dims {
		if aws.ToString(d.Name) == name {
			return aws.ToString(d.Value)
		}
	}
	return ""
}

func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }
