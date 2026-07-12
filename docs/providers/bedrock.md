# AWS Bedrock

Shape B: telemetry tokens × pricing table, reconciled against Cost
Explorer.

## Credential

The ambient AWS credential chain — locally, an SSO profile:

```sh
aws sso login --profile sandbox
AWS_PROFILE=sandbox STINT_BEDROCK_REGIONS=eu-west-2 stint collect
```

`STINT_BEDROCK_REGIONS` is the enable switch; without it the collector
reports itself skipped and never touches the credential chain. Needs
`cloudwatch:ListMetrics`, `cloudwatch:GetMetricData`, and
`ce:GetCostAndUsage`.

## Surfaces

- **CloudWatch** (free): namespace `AWS/Bedrock`, metrics
  `InputTokenCount`, `OutputTokenCount`, `Invocations`, and — on
  accounts using prompt caching — `CacheReadInputTokenCount` /
  `CacheWriteInputTokenCount`, all dimensioned by `ModelId`. One
  batched `GetMetricData` per region per day (period 86400, Sum).
  Metrics disappear from `ListMetrics` after ~2 weeks without traffic,
  so an idle account legitimately yields no usage records.
- **Cost Explorer** (**$0.01 per request**): one `GetCostAndUsage`
  per run — DAILY granularity, `UnblendedCost`, filtered
  `SERVICE = "Amazon Bedrock"` — for the native total. Its data lags
  roughly 24–48 hours; re-running the day refreshes the figure through
  the store's merge.

## Money safety

Exactly one Cost Explorer call per collect run. Pagination is never
followed (a token produces a warning), retries are disabled on the
client, and no application-level retry exists. This is a hard rule
recorded in AGENTS.md.

## Mapping notes

- `ModelId` values are recorded verbatim, including cross-region
  inference-profile geo prefixes (`eu.anthropic.…`); the pricing table
  resolves geo-prefixed keys directly and falls back to the stripped
  form.
- Bedrock does not expose the cache TTL split; cache writes record
  under `cache_write_5m` by assumption.
- Cost Explorer has no model dimension, so per-model cost is always
  `estimated` here; the provider-level native record and the
  reconciliation delta are the ground truth.
